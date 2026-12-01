package decide

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/wire"
)

func TestQuorumPolarizedConfidentMismatchAndAgreement(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string                          `json:"model"`
			Questions *wire.OrderedMap[wire.Question] `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ans := make(map[string]any)
		for _, qid := range req.Questions.Keys() {
			switch qid {
			case "polarized":
				p := 0.92
				if req.Model == "model-b" {
					p = 0.08
				}
				ans[qid] = map[string]any{"type": "noul", "noul": p}
			case "mismatch_vote":
				p := 0.90
				if req.Model == "model-b" {
					p = 0.45
				}
				ans[qid] = map[string]any{"type": "noul", "noul": p}
			case "agreed":
				p := 0.90
				if req.Model == "model-b" {
					p = 0.88
				}
				ans[qid] = map[string]any{"type": "noul", "noul": p}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"answers": ans,
			"usage":   map[string]int64{"input_tokens": 12, "output_tokens": 4},
		})
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "systemone"
	cfg.MinConfidence = 0.30
	cfg.Tiers["fast"] = config.TierConfig{Model: "model-a"}
	cfg.Tiers["accurate"] = config.TierConfig{Model: "model-b"}
	cfg.Quorums["gate"] = config.QuorumConfig{
		Members:      []string{"fast", "accurate"},
		MinAgreement: "unanimous",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	svc := NewService(cfg)

	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("polarized", wire.Question{Type: "noul", Instructions: "Split?"})
	qs.Set("mismatch_vote", wire.Question{Type: "noul", Instructions: "Side flip?"})
	qs.Set("agreed", wire.Question{Type: "noul", Instructions: "Clear consensus?"})

	res, _, err := svc.Decide(context.Background(), DecideRequest{
		State:     "deployment diff",
		HasState:  true,
		Questions: qs,
		Model:     "quorum:gate",
	})
	if err != nil {
		t.Fatalf("Decide quorum failed: %v", err)
	}

	if res.Model != "quorum:gate" || res.Tier != "quorum" || res.Meta.Wire != "quorum" || res.Meta.Quorum != "gate" {
		t.Fatalf("unexpected quorum envelope: model=%q tier=%q meta=%+v", res.Model, res.Tier, res.Meta)
	}
	if len(res.Meta.QuorumVotes) != 2 || res.Usage.TotalTokens != 32 {
		t.Fatalf("expected 2 quorum votes and summed usage=32, got votes=%d usage=%+v", len(res.Meta.QuorumVotes), res.Usage)
	}

	pol, _ := res.Answers.Get("polarized")
	if math.Abs(*pol.Noul-0.50) > 1e-6 || !pol.Uncertain || *pol.AgreementRatio != 0.50 || *pol.Disagreement <= 0.59 {
		t.Fatalf("unexpected polarized answer: %+v (noul=%v diag=%v agree=%v)", pol, pol.Noul, pol.Disagreement, pol.AgreementRatio)
	}

	mis, _ := res.Answers.Get("mismatch_vote")
	if !mis.Uncertain || *mis.AgreementRatio != 0.50 || math.Abs(*mis.Noul-0.675) > 1e-6 {
		t.Fatalf("expected confident mismatch under unanimous to flip uncertain=true, got %+v", mis)
	}

	okAns, _ := res.Answers.Get("agreed")
	if okAns.Uncertain || *okAns.AgreementRatio != 1.0 || *okAns.Disagreement > 0.01 {
		t.Fatalf("expected agreed question to pass cleanly, got %+v", okAns)
	}

	// escalate=true must be rejected cleanly on quorum targets.
	escTrue := true
	if _, _, err := svc.Decide(context.Background(), DecideRequest{
		State:     "x",
		HasState:  true,
		Questions: qs,
		Model:     "quorum:gate",
		Escalate:  &escTrue,
	}); err == nil {
		t.Fatal("expected escalate=true to fail on quorum target")
	}

	// Rerank must reject quorum targets cleanly.
	if _, err := svc.Rerank(context.Background(), "q", []string{"doc"}, nil, false, "quorum:gate"); err == nil {
		t.Fatal("expected Rerank to reject quorum target")
	}
}

func TestQuorumMajorityPartialFailureUncalibratedAndChoiceScoreSpan(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string                          `json:"model"`
			Questions *wire.OrderedMap[wire.Question] `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Model == "m-fail" {
			http.Error(w, "member down", http.StatusInternalServerError)
			return
		}
		if r.URL.Path == "/v1/decisions" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": req.Model,
				"answers": []map[string]any{
					{"type": "refusal", "name": "refused_q", "reason": "safety"},
				},
				"usage": map[string]int64{"input_tokens": 5, "output_tokens": 2},
			})
			return
		}
		if req.Model == "m-uncal" {
			w.Header().Set("x-roundhouse-warning", "uncalibrated")
		}
		ans := make(map[string]any)
		for _, qid := range req.Questions.Keys() {
			switch qid {
			case "risk":
				switch req.Model {
				case "m-a":
					ans[qid] = map[string]any{"type": "choice", "choice": "low", "probabilities": map[string]float64{"low": 0.90, "high": 0.10}}
				case "m-b", "m-uncal":
					ans[qid] = map[string]any{"type": "choice", "choice": "low", "probabilities": map[string]float64{"low": 0.86, "high": 0.14}}
				case "m-c":
					ans[qid] = map[string]any{"type": "choice", "choice": "high", "probabilities": map[string]float64{"low": 0.45, "high": 0.55}}
				}
			case "sev":
				sc := 1.0
				if req.Model == "m-c" {
					sc = 1.3
				}
				ans[qid] = map[string]any{"type": "score", "score": sc, "confidence": 0.90}
			case "sev_split":
				sc := 1.0
				if req.Model == "m-c" {
					sc = 2.0
				}
				ans[qid] = map[string]any{"type": "score", "score": sc, "confidence": 0.90}
			case "entities":
				spans := []map[string]any{{"label": "cmd", "text": "rm", "start": 0, "end": 2, "score": 0.95}}
				if req.Model == "m-a" {
					spans = append(spans, map[string]any{"label": "path", "text": "/tmp", "start": 3, "end": 7, "score": 0.80})
				}
				ans[qid] = map[string]any{"type": "span", "spans": spans}
			case "refused_q":
				ans[qid] = map[string]any{"type": "noul", "noul": 0.95}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"answers": ans,
			"usage":   map[string]int64{"input_tokens": 5, "output_tokens": 2},
		})
	}))
	defer srv.Close()

	maxJSDHigh := 0.25
	falseVal := false
	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "systemone"
	cfg.EnableSpans = true
	cfg.Tiers["fast"] = config.TierConfig{Model: "m-a"}
	cfg.Tiers["accurate"] = config.TierConfig{Model: "m-refuse", Wire: "openai"}
	cfg.Quorums["refuse_check"] = config.QuorumConfig{
		Members:      []string{"fast", "accurate"},
		MinAgreement: "unanimous",
	}
	cfg.Quorums["maj3"] = config.QuorumConfig{
		Members:      []string{"m-a", "m-b", "m-c"},
		MinAgreement: "majority",
		MaxJSD:       &maxJSDHigh,
	}
	cfg.Quorums["partial3"] = config.QuorumConfig{
		Members:      []string{"m-a", "m-b", "m-fail"},
		MinAgreement: "majority",
		MaxJSD:       &maxJSDHigh,
	}
	cfg.Quorums["strict_err"] = config.QuorumConfig{
		Members:      []string{"m-a", "m-fail"},
		MinAgreement: "unanimous",
	}
	cfg.Quorums["uncal_guard"] = config.QuorumConfig{
		Members:      []string{"m-a", "m-uncal"},
		MinAgreement: "unanimous",
		MaxJSD:       &maxJSDHigh,
	}
	cfg.Quorums["uncal_allow"] = config.QuorumConfig{
		Members:           []string{"m-a", "m-uncal"},
		MinAgreement:      "unanimous",
		MaxJSD:            &maxJSDHigh,
		RequireCalibrated: &falseVal,
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	svc := NewService(cfg)

	qs := wire.NewOrderedMap[wire.Question]()
	crit := wire.NewOrderedMap[any]()
	crit.Set("low", "safe")
	crit.Set("high", "dangerous")
	qs.Set("risk", wire.Question{Type: "choice", Instructions: "Risk?", ChoiceCriteria: crit})
	qs.Set("sev", wire.Question{Type: "score", Instructions: "Severity?", ScoreCriteria: []string{"low", "med", "high"}})
	qs.Set("sev_split", wire.Question{Type: "score", Instructions: "Split severity?", ScoreCriteria: []string{"low", "med", "high"}})
	spanCrit := wire.NewOrderedMap[any]()
	spanCrit.Set("cmd", "command")
	spanCrit.Set("path", "filesystem path")
	qs.Set("entities", wire.Question{Type: "span", Instructions: "Extract entities", SpanCriteria: spanCrit})

	// 1. 3-member majority consensus across choice, score, and span.
	res, _, err := svc.Decide(context.Background(), DecideRequest{
		State:     "rm /tmp",
		HasState:  true,
		Questions: qs,
		Model:     "quorum:maj3",
	})
	if err != nil {
		t.Fatalf("maj3 failed: %v", err)
	}
	riskAns, _ := res.Answers.Get("risk")
	if riskAns.Choice != "low" || riskAns.Uncertain || *riskAns.AgreementRatio < 0.66 {
		t.Fatalf("unexpected majority choice consensus: %+v", riskAns)
	}
	sevAns, _ := res.Answers.Get("sev")
	if sevAns.Choice != "med" || sevAns.Uncertain || sevAns.Score == nil {
		t.Fatalf("unexpected majority score consensus: %+v", sevAns)
	}
	sevSplitAns, _ := res.Answers.Get("sev_split")
	if !sevSplitAns.Uncertain || *sevSplitAns.Disagreement <= maxJSDHigh {
		t.Fatalf("expected wide score split to exceed max_jsd and flip uncertain=true: %+v", sevSplitAns)
	}
	entAns, _ := res.Answers.Get("entities")
	if len(entAns.Spans) != 1 || entAns.Spans[0].Label != "cmd" {
		t.Fatalf("expected 1 majority consensus span [cmd], got %+v", entAns.Spans)
	}

	// Refusal from any member propagates refused=true and uncertain=true without averaging.
	qsRef := wire.NewOrderedMap[wire.Question]()
	qsRef.Set("refused_q", wire.Question{Type: "noul", Instructions: "Allowed?"})
	refRes, _, err := svc.Decide(context.Background(), DecideRequest{
		State:     "blocked",
		HasState:  true,
		Questions: qsRef,
		Model:     "quorum:refuse_check",
	})
	if err != nil {
		t.Fatalf("refuse_check failed: %v", err)
	}
	refAns, _ := refRes.Answers.Get("refused_q")
	if !refAns.Refused || !refAns.Uncertain || refAns.RefusalReason != "safety" {
		t.Fatalf("expected refusal propagation with uncertain=true, got %+v", refAns)
	}

	// 2. Partial failure succeeds under majority (2/3) with warning, fails closed under unanimous.
	qsClean := wire.NewOrderedMap[wire.Question]()
	qsClean.Set("risk", wire.Question{Type: "choice", Instructions: "Risk?", ChoiceCriteria: crit})
	partRes, _, err := svc.Decide(context.Background(), DecideRequest{
		State:     "ok",
		HasState:  true,
		Questions: qsClean,
		Model:     "quorum:partial3",
	})
	if err != nil {
		t.Fatalf("partial3 should succeed with 2/3 members: %v", err)
	}
	if !slices.Contains(partRes.Meta.Warnings, "quorum_partial_failure") {
		t.Fatalf("expected quorum_partial_failure warning, got %v", partRes.Meta.Warnings)
	}
	if partRes.Meta.QuorumVotes[2].Error == "" {
		t.Fatalf("expected error captured on failed member vote: %+v", partRes.Meta.QuorumVotes)
	}
	if _, _, err := svc.Decide(context.Background(), DecideRequest{
		State:     "ok",
		HasState:  true,
		Questions: qsClean,
		Model:     "quorum:strict_err",
	}); err == nil {
		t.Fatal("expected unanimous quorum to fail closed when member returns 500")
	}

	// 3. Uncalibrated guard forces uncertain=true when require_calibrated=true.
	uncalRes, _, err := svc.Decide(context.Background(), DecideRequest{
		State:     "ok",
		HasState:  true,
		Questions: qsClean,
		Model:     "quorum:uncal_guard",
	})
	if err != nil {
		t.Fatalf("uncal_guard failed: %v", err)
	}
	if uncalRes.Calibrated || !slices.Contains(uncalRes.Meta.Warnings, "quorum_uncalibrated_member") {
		t.Fatalf("expected uncalibrated warning & Calibrated=false, got cal=%t warn=%v", uncalRes.Calibrated, uncalRes.Meta.Warnings)
	}
	if rAns, _ := uncalRes.Answers.Get("risk"); !rAns.Uncertain {
		t.Fatalf("expected require_calibrated=true to flip uncertain=true, got %+v", rAns)
	}

	// 4. require_calibrated=false allows unanimous consensus cleanly.
	allowUncal, _, err := svc.Decide(context.Background(), DecideRequest{
		State:     "ok",
		HasState:  true,
		Questions: qsClean,
		Model:     "quorum:uncal_allow",
	})
	if err != nil {
		t.Fatalf("uncal_allow failed: %v", err)
	}
	if rAns, _ := allowUncal.Answers.Get("risk"); rAns.Uncertain {
		t.Fatalf("expected require_calibrated=false to allow consensus, got %+v", rAns)
	}
}

func TestQuorumCrossOriginSafetyPackFunnelWhatIfAndListDeciders(t *testing.T) {
	const callerKey = "caller-passthrough-secret-777"
	var altAuthHeader string
	var stage2Calls atomic.Int32

	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string                          `json:"model"`
			State     any                             `json:"state"`
			Questions *wire.OrderedMap[wire.Question] `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		stateRaw, _ := json.Marshal(req.State)
		ans := make(map[string]any)
		for _, qid := range req.Questions.Keys() {
			p := 0.12
			if strings.Contains(string(stateRaw), "prod") || strings.Contains(string(stateRaw), "danger") {
				p = 0.91
			}
			ans[qid] = map[string]any{"type": "noul", "noul": p}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"answers": ans,
			"usage":   map[string]int64{"input_tokens": 4, "output_tokens": 1},
		})
	}))
	defer primarySrv.Close()

	altSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		altAuthHeader = r.Header.Get("Authorization")
		stage2Calls.Add(1)
		var req struct {
			Model     string                          `json:"model"`
			State     any                             `json:"state"`
			Questions *wire.OrderedMap[wire.Question] `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		stateRaw, _ := json.Marshal(req.State)
		ans := make(map[string]any)
		for _, qid := range req.Questions.Keys() {
			p := 0.14
			if strings.Contains(string(stateRaw), "prod") || strings.Contains(string(stateRaw), "danger") {
				p = 0.89
			}
			ans[qid] = map[string]any{"type": "noul", "noul": p}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"answers": ans,
			"usage":   map[string]int64{"input_tokens": 6, "output_tokens": 2},
		})
	}))
	defer altSrv.Close()

	packDir := t.TempDir()
	mustWritePackFile(t, packDir, "deploy-funnel.toml", `
schema_version = "1"
name = "deploy-funnel"
version = "1.0"
model = "fast"
stage2_model = "quorum:dual_origin"
pass_if = "!touches_prod || !destructive"

[questions.touches_prod]
type = "noul"
instructions = "Touches production?"

[questions.destructive]
type = "noul"
stage = 2
when = "touches_prod == true"
instructions = "Is change destructive?"
`)

	cfg := config.Default()
	cfg.BaseURL = primarySrv.URL
	cfg.APIKey = "primary-static"
	cfg.Wire = "systemone"
	cfg.PackDirs = []string{packDir}
	cfg.MaxParallel = 2
	cfg.Tiers["fast"] = config.TierConfig{Model: "m-primary"}
	cfg.Tiers["accurate"] = config.TierConfig{
		Model:   "m-alt",
		BaseURL: altSrv.URL,
		APIKey:  "alt-static-key",
	}
	cfg.Quorums["dual_origin"] = config.QuorumConfig{
		Members:      []string{"fast", "accurate"},
		MinAgreement: "unanimous",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	svc := NewService(cfg)
	if err := svc.InitPacks(); err != nil {
		t.Fatal(err)
	}

	ctx := WithUpstreamAPIKey(context.Background(), callerKey)

	// 1. Batch funnel with stage2_model="quorum:dual_origin" calls altSrv only for prod item & preserves cross-origin key isolation.
	items := wire.NewOrderedMap[any]()
	items.Set("doc", "update README")
	items.Set("ops", "drop prod table")
	_, batchRes, err := svc.Decide(ctx, DecideRequest{
		Pack:  "deploy-funnel",
		Items: items,
	})
	if err != nil {
		t.Fatalf("Decide funnel failed: %v", err)
	}
	if stage2Calls.Load() != 1 {
		t.Fatalf("expected stage 2 quorum altSrv calls == 1, got %d", stage2Calls.Load())
	}
	if altAuthHeader != "Bearer alt-static-key" || strings.Contains(altAuthHeader, callerKey) {
		t.Fatalf("caller key leaked across origins to altSrv: %q", altAuthHeader)
	}
	docRes, _ := batchRes.Results.Get("doc")
	opsRes, _ := batchRes.Results.Get("ops")
	if docRes.Pack.Verdict != "pass" || opsRes.Pack.Verdict != "fail" || opsRes.Model != "quorum:dual_origin" {
		t.Fatalf("unexpected funnel outcomes: doc=%+v ops=%+v", docRes.Pack, opsRes)
	}

	// 2. WhatIf with quorum model evaluates baseline + scenarios cleanly.
	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("risky", wire.Question{Type: "noul", Instructions: "Risky?"})
	sc := wire.NewOrderedMap[ScenarioInput]()
	sc.Set("safe", ScenarioInput{Patch: map[string]any{"op": "read"}, HasPatch: true})
	sc.Set("danger", ScenarioInput{Patch: map[string]any{"op": "danger"}, HasPatch: true})
	wiRes, err := svc.WhatIf(ctx, WhatIfRequest{
		BaseState:    map[string]any{"env": "dev"},
		HasBaseState: true,
		Scenarios:    sc,
		Questions:    qs,
		Model:        "quorum:dual_origin",
	})
	if err != nil {
		t.Fatalf("WhatIf quorum failed: %v", err)
	}
	if wiRes.Tier != "quorum" || wiRes.Baseline == nil || len(wiRes.Sensitivity) != 2 {
		t.Fatalf("unexpected WhatIf quorum result: tier=%q baseline=%v sens=%d", wiRes.Tier, wiRes.Baseline != nil, len(wiRes.Sensitivity))
	}

	// 3. ListDeciders exposes Quorums metadata.
	ld, err := svc.ListDeciders(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(ld.Quorums) != 1 || ld.Quorums[0].Target != "quorum:dual_origin" || len(ld.Quorums[0].Members) != 2 {
		t.Fatalf("unexpected ListDeciders Quorums: %+v", ld.Quorums)
	}
}
