package decide

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/media"
	"github.com/roundhouse-is/what-if/internal/wire"
)

func TestEnrichMathAndThresholds(t *testing.T) {
	qs := wire.NewOrderedMap[wire.Question]()
	qThresh := 0.85
	qs.Set("urgent", wire.Question{Type: "noul", Instructions: "Urgent?"})
	qs.Set("topic", wire.Question{Type: "choice", Instructions: "Topic?", MinConfidence: &qThresh})

	probs := wire.NewOrderedMap[float64]()
	probs.Set("billing", 0.78)
	probs.Set("other", 0.22)

	nVal := 0.80
	reply := wire.Reply{
		Model: "clef-flash",
		Answers: func() *wire.OrderedMap[wire.Answer] {
			a := wire.NewOrderedMap[wire.Answer]()
			a.Set("urgent", wire.Answer{Type: "noul", Noul: &nVal})
			a.Set("topic", wire.Answer{Type: "choice", Choice: "billing", Probabilities: probs})
			return a
		}(),
	}

	enriched := EnrichReply(reply, qs, 0.50)
	aUrgent, _ := enriched.Get("urgent")
	if aUrgent.Confidence == nil || *aUrgent.Confidence < 0.59 || *aUrgent.Confidence > 0.61 || aUrgent.Uncertain {
		t.Fatalf("unexpected urgent enrichment: %+v", aUrgent)
	}
	aTopic, _ := enriched.Get("topic")
	// confidence = (2*0.78 - 1) / (2-1) = 0.56 < question min_confidence 0.85 -> uncertain
	if aTopic.Top2Margin == nil || *aTopic.Top2Margin < 0.55 || !aTopic.Uncertain || aTopic.Choice != "billing" {
		t.Fatalf("unexpected topic enrichment: %+v", aTopic)
	}
}

func TestValidateSpansDisabledByDefault(t *testing.T) {
	cfg := config.Default()
	qs := wire.NewOrderedMap[wire.Question]()
	crit := wire.NewOrderedMap[any]()
	crit.Set("person", "named person")
	qs.Set("who", wire.Question{Type: "span", Instructions: "find people", SpanCriteria: crit})

	if err := ValidateQuestions(cfg, qs); err == nil {
		t.Fatal("expected error when span disabled")
	}
	cfg.EnableSpans = true
	if err := ValidateQuestions(cfg, qs); err != nil {
		t.Fatalf("expected valid spans when enabled, got %v", err)
	}
}

func TestDecideBatchItemsAndPartialFailure(t *testing.T) {
	var callNum atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), `"bad"`) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"detail":"bad item"}`))
			return
		}
		callNum.Add(1)
		_, _ = w.Write([]byte(`{"model":"clef-flash","answers":{"ok":{"type":"noul","noul":0.95}},"usage":{"input_tokens":15,"output_tokens":0}}`))
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	svc := NewService(cfg)

	items := wire.NewOrderedMap[any]()
	items.Set("i1", "good-one")
	items.Set("i2", "bad")
	items.Set("i3", "good-two")

	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("ok", wire.Question{Type: "noul", Instructions: "Is it valid?"})

	_, batch, err := svc.Decide(context.Background(), DecideRequest{
		Items:     items,
		Questions: qs,
	})
	if err != nil {
		t.Fatalf("batch failed unexpectedly: %v", err)
	}
	if batch.Results.Len() != 2 || batch.Errors.Len() != 1 || batch.Meta.FailedCount != 1 {
		t.Fatalf("unexpected batch result: %+v", batch)
	}
	if _, ok := batch.Errors.Get("i2"); !ok {
		t.Fatal("expected error recorded for i2")
	}
}

func TestWhatIfFlipAndDeltaAndOmniAutoTier(t *testing.T) {
	root := t.TempDir()
	wavPath := filepath.Join(root, "voice.wav")
	if err := os.WriteFile(wavPath, []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x80>\x00\x00\x00}\x00\x00\x02\x00\x10\x00data\x00\x00\x00\x00"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string         `json:"model"`
			State map[string]any `json:"state"`
			Files []string       `json:"files"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)

		action, _ := body.State["action"].(string)
		if action == "rm -rf" {
			_, _ = w.Write([]byte(`{
				"model":"` + body.Model + `",
				"answers":{
					"risk":{"type":"noul","noul":0.95},
					"route":{"type":"choice","choice":"block","confidence":0.90,"probabilities":{"allow":0.05,"block":0.95}}
				},
				"usage":{"input_tokens":40,"output_tokens":0}
			}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"model":"` + body.Model + `",
			"answers":{
				"risk":{"type":"noul","noul":0.10},
				"route":{"type":"choice","choice":"allow","confidence":0.80,"probabilities":{"allow":0.90,"block":0.10}}
			},
			"usage":{"input_tokens":35,"output_tokens":0}
		}`))
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.MediaRoots = []string{root}
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	cfg.Tiers["omni"] = config.TierConfig{Model: "clef-omni"}
	svc := NewService(cfg)

	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("risk", wire.Question{Type: "noul", Instructions: "Is this destructive?"})
	crit := wire.NewOrderedMap[any]()
	crit.Set("allow", "safe")
	crit.Set("block", "dangerous")
	qs.Set("route", wire.Question{Type: "choice", Instructions: "Action?", ChoiceCriteria: crit})

	scenarios := wire.NewOrderedMap[ScenarioInput]()
	scenarios.Set("plan_a", ScenarioInput{
		HasPatch: true,
		Patch:    map[string]any{"action": "ls -la"},
		Media:    []media.Input{{Path: "voice.wav"}},
	})
	scenarios.Set("plan_b", ScenarioInput{
		HasPatch: true,
		Patch:    map[string]any{"action": "rm -rf"},
	})

	res, err := svc.WhatIf(context.Background(), WhatIfRequest{
		BaseState:    map[string]any{"env": "prod", "action": "noop"},
		HasBaseState: true,
		Scenarios:    scenarios,
		Questions:    qs,
	})
	if err != nil {
		t.Fatalf("WhatIf failed: %v", err)
	}

	scA, _ := res.Scenarios.Get("plan_a")
	scB, _ := res.Scenarios.Get("plan_b")
	if scA.Model != "clef-omni" || scB.Model != "clef-flash" {
		t.Fatalf("expected auto omni/fast tier split, got A=%q B=%q", scA.Model, scB.Model)
	}
	riskComp, _ := res.Comparison.Get("risk")
	if riskComp.MaxDelta == nil || *riskComp.MaxDelta < 0.84 || riskComp.Ranking[0] != "plan_b" {
		t.Fatalf("unexpected risk comparison: %+v", riskComp)
	}
	routeComp, _ := res.Comparison.Get("route")
	if routeComp.Flipped == nil || !*routeComp.Flipped {
		t.Fatal("expected choice flip between scenarios")
	}

	// Explicit state: null is permitted when HasState is true.
	qsNull := wire.NewOrderedMap[wire.Question]()
	qsNull.Set("ok", wire.Question{Type: "noul", Instructions: "Valid null state check?"})
	nullRes, _, err := svc.Decide(context.Background(), DecideRequest{
		State:     nil,
		HasState:  true,
		Questions: qsNull,
	})
	if err != nil || nullRes == nil {
		t.Fatalf("expected explicit null state to succeed, got err=%v", err)
	}

	zeroTop := 0
	if _, err := svc.Rerank(context.Background(), "q", []string{"doc"}, &zeroTop, false, ""); err == nil {
		t.Fatal("expected error for top_n <= 0")
	}
}

func TestPassthroughAPIKeyIsolationAndRedaction(t *testing.T) {
	const defaultKey = "default-key-111"
	const crossOriginKey = "tier-key-222"
	const callerKey = "caller-secret-key-999"

	var mu sync.Mutex
	var defaultAuth, crossAuth string
	defaultSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defaultAuth = r.Header.Get("Authorization")
		mu.Unlock()
		if r.URL.Path == "/v1/models" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"bad key ` + callerKey + `"}}`))
			return
		}
		if r.URL.Path == "/v1/systemone" {
			var body struct {
				State any `json:"state"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			raw, _ := json.Marshal(body.State)
			if strings.Contains(string(raw), "failme") {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"leaked ` + callerKey + `"}}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"model":"clef-flash","answers":{"ok":{"type":"noul","noul":0.9}}}`))
		}
	}))
	defer defaultSrv.Close()

	crossSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		crossAuth = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"other-m","answers":{"ok":{"type":"noul","noul":0.8}}}`))
	}))
	defer crossSrv.Close()

	cfg := config.Default()
	cfg.BaseURL = defaultSrv.URL
	cfg.APIKey = defaultKey
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	cfg.Tiers["accurate"] = config.TierConfig{Model: "other-m", BaseURL: crossSrv.URL, APIKey: crossOriginKey}
	svc := NewService(cfg)

	ctx := WithUpstreamAPIKey(context.Background(), callerKey)
	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("ok", wire.Question{Type: "noul", Instructions: "OK?"})

	// Same-origin target inherits caller key.
	if _, _, err := svc.Decide(ctx, DecideRequest{State: "good", HasState: true, Questions: qs, Model: "fast"}); err != nil {
		t.Fatalf("Decide fast failed: %v", err)
	}
	mu.Lock()
	gotDefault := defaultAuth
	mu.Unlock()
	if gotDefault != "Bearer "+callerKey {
		t.Fatalf("expected caller key on default upstream, got %q", gotDefault)
	}

	// Cross-origin tier must NOT receive caller key.
	if _, _, err := svc.Decide(ctx, DecideRequest{State: "good", HasState: true, Questions: qs, Model: "accurate"}); err != nil {
		t.Fatalf("Decide accurate failed: %v", err)
	}
	mu.Lock()
	gotCross := crossAuth
	mu.Unlock()
	if gotCross != "Bearer "+crossOriginKey {
		t.Fatalf("expected crossOriginKey on tier host, got %q", gotCross)
	}

	// ListDeciders forwards caller key and redacts caller key on discovery error.
	ld, err := svc.ListDeciders(ctx, true)
	if err != nil {
		t.Fatalf("ListDeciders failed: %v", err)
	}
	mu.Lock()
	gotDefault = defaultAuth
	mu.Unlock()
	if gotDefault != "Bearer "+callerKey {
		t.Fatalf("expected caller key on ListModels, got %q", gotDefault)
	}
	if strings.Contains(ld.Note, callerKey) {
		t.Fatalf("ListDeciders note leaked caller key: %s", ld.Note)
	}

	// Partial batch failure scrubs caller key.
	items := wire.NewOrderedMap[any]()
	items.Set("good", "ok")
	items.Set("bad", "failme")
	_, batch, err := svc.Decide(ctx, DecideRequest{Items: items, Questions: qs})
	if err != nil || batch == nil {
		t.Fatalf("partial Decide batch unexpected err=%v batch=%+v", err, batch)
	}
	badErr, _ := batch.Errors.Get("bad")
	if strings.Contains(badErr, callerKey) {
		t.Fatalf("batch item error leaked caller key: %s", badErr)
	}
	if !strings.Contains(badErr, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] in batch item error, got %s", badErr)
	}
}

func TestDecideBatchFilterKleeneAndTagging(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			State map[string]any `json:"state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		item, _ := body.State["item"].(string)

		var p1, p2 float64
		tag := "other"
		switch item {
		case "both_true":
			p1, p2, tag = 0.95, 0.90, "policy"
		case "true_uncertain":
			p1, p2, tag = 0.95, 0.60, "policy"
		case "true_false":
			p1, p2, tag = 0.95, 0.05, "other"
		case "uncertain_false":
			p1, p2, tag = 0.60, 0.05, "other"
		case "both_false":
			p1, p2, tag = 0.05, 0.10, "other"
		}
		probs := map[string]float64{"policy": 0.10, "other": 0.90}
		if tag == "policy" {
			probs = map[string]float64{"policy": 0.92, "other": 0.08}
		}

		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "clef-flash",
			"answers": map[string]any{
				"q1":  map[string]any{"type": "noul", "noul": p1},
				"q2":  map[string]any{"type": "noul", "noul": p2},
				"tag": map[string]any{"type": "choice", "choice": tag, "confidence": 0.90, "probabilities": probs},
			},
			"usage": map[string]int64{"input_tokens": 100, "output_tokens": 0},
		})
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.MinConfidence = 0.70
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	svc := NewService(cfg)

	items := wire.NewOrderedMap[any]()
	items.Set("both_true", "both_true")
	items.Set("true_uncertain", "true_uncertain")
	items.Set("true_false", "true_false")
	items.Set("uncertain_false", "uncertain_false")
	items.Set("both_false", "both_false")

	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("q1", wire.Question{Type: "noul", Instructions: "First condition?"})
	qs.Set("q2", wire.Question{Type: "noul", Instructions: "Second condition?"})
	tagCrit := wire.NewOrderedMap[any]()
	tagCrit.Set("policy", "Policy document")
	tagCrit.Set("other", "Other")
	qs.Set("tag", wire.Question{Type: "choice", Instructions: "Category?", ChoiceCriteria: tagCrit})

	// 1. filter = "all": only both_true matches (min confidence 0.80); only true_uncertain in uncertain_ids; 3 dropped.
	_, allBatch, err := svc.Decide(context.Background(), DecideRequest{
		Items:     items,
		Questions: qs,
		Filter:    "all",
	})
	if err != nil {
		t.Fatalf("filter=all failed: %v", err)
	}
	if allBatch.Results != nil || allBatch.Matched == nil || allBatch.UncertainIDs == nil || allBatch.DroppedCount == nil {
		t.Fatalf("expected filter=all fields and nil Results, got %+v", allBatch)
	}
	if !slices.Equal(allBatch.Matched.Keys(), []string{"both_true"}) {
		t.Fatalf("expected only both_true in Matched, got %v", allBatch.Matched.Keys())
	}
	matchedBoth, _ := allBatch.Matched.Get("both_true")
	if math.Abs(matchedBoth.Confidence-0.80) > 1e-6 {
		t.Fatalf("expected min confidence 0.80 for both_true, got %v", matchedBoth.Confidence)
	}
	if tagAns, ok := matchedBoth.Answers.Get("tag"); !ok || tagAns.Choice != "policy" {
		t.Fatalf("expected choice tag preserved on matched item, got %+v", tagAns)
	}
	if !slices.Equal(*allBatch.UncertainIDs, []string{"true_uncertain"}) {
		t.Fatalf("expected uncertain_ids=[true_uncertain], got %v", *allBatch.UncertainIDs)
	}
	if *allBatch.DroppedCount != 3 {
		t.Fatalf("expected dropped_count=3, got %d", *allBatch.DroppedCount)
	}

	rawJSON, err := json.Marshal(allBatch)
	if err != nil {
		t.Fatalf("marshal filtered batch: %v", err)
	}
	var doc map[string]any
	_ = json.Unmarshal(rawJSON, &doc)
	for _, wantKey := range []string{"matched", "uncertain_ids", "dropped_count", "model", "tier", "calibrated", "usage", "meta"} {
		if _, ok := doc[wantKey]; !ok {
			t.Fatalf("expected JSON key %q in filtered batch output: %s", wantKey, string(rawJSON))
		}
	}
	for _, omitKey := range []string{"results", "errors"} {
		if _, ok := doc[omitKey]; ok {
			t.Fatalf("expected JSON key %q omitted in filtered batch output: %s", omitKey, string(rawJSON))
		}
	}
	usageMap := doc["usage"].(map[string]any)
	if usageMap["total_tokens"] != float64(500) {
		t.Fatalf("expected total_tokens=500, got %v", usageMap["total_tokens"])
	}

	// 2. filter = "any": both_true, true_uncertain, true_false match with confidence 0.90; uncertain_false is uncertain; 1 dropped.
	_, anyBatch, err := svc.Decide(context.Background(), DecideRequest{
		Items:     items,
		Questions: qs,
		Filter:    "any",
	})
	if err != nil {
		t.Fatalf("filter=any failed: %v", err)
	}
	if !slices.Equal(anyBatch.Matched.Keys(), []string{"both_true", "true_uncertain", "true_false"}) {
		t.Fatalf("expected 3 matched keys for filter=any, got %v", anyBatch.Matched.Keys())
	}
	for _, k := range anyBatch.Matched.Keys() {
		entry, _ := anyBatch.Matched.Get(k)
		if math.Abs(entry.Confidence-0.90) > 1e-6 {
			t.Fatalf("expected max true confidence 0.90 for %s, got %v", k, entry.Confidence)
		}
	}
	if !slices.Equal(*anyBatch.UncertainIDs, []string{"uncertain_false"}) {
		t.Fatalf("expected uncertain_ids=[uncertain_false], got %v", *anyBatch.UncertainIDs)
	}
	if *anyBatch.DroppedCount != 1 {
		t.Fatalf("expected dropped_count=1, got %d", *anyBatch.DroppedCount)
	}

	// 3. Invalid filter combinations.
	if _, _, err := svc.Decide(context.Background(), DecideRequest{Items: items, Questions: qs, Filter: "bad"}); err == nil || !strings.Contains(err.Error(), `"all" or "any"`) {
		t.Fatalf("expected invalid filter error, got %v", err)
	}
	if _, _, err := svc.Decide(context.Background(), DecideRequest{State: "single", HasState: true, Questions: qs, Filter: "all"}); err == nil || !strings.Contains(err.Error(), "filter requires a non-empty items map") {
		t.Fatalf("expected single-state filter error, got %v", err)
	}
	choiceOnly := wire.NewOrderedMap[wire.Question]()
	choiceOnly.Set("tag", wire.Question{Type: "choice", Instructions: "Category?", ChoiceCriteria: tagCrit})
	if _, _, err := svc.Decide(context.Background(), DecideRequest{Items: items, Questions: choiceOnly, Filter: "all"}); err == nil || !strings.Contains(err.Error(), "at least one noul question") {
		t.Fatalf("expected missing-noul filter error, got %v", err)
	}

	// 4. Exact 0.5 tie under min_confidence=0 stays uncertain, and partial item failures populate errors without inflating dropped_count.
	partialSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			State map[string]any `json:"state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		item, _ := body.State["item"].(string)
		switch item {
		case "fail_item":
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"detail":"bad item"}`))
			return
		case "tie_item":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model":   "clef-flash",
				"answers": map[string]any{"q1": map[string]any{"type": "noul", "noul": 0.5}},
				"usage":   map[string]int64{"input_tokens": 10, "output_tokens": 0},
			})
			return
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model":   "clef-flash",
				"answers": map[string]any{"q1": map[string]any{"type": "noul", "noul": 0.9}},
				"usage":   map[string]int64{"input_tokens": 10, "output_tokens": 0},
			})
		}
	}))
	defer partialSrv.Close()

	zeroCfg := config.Default()
	zeroCfg.BaseURL = partialSrv.URL
	zeroCfg.MinConfidence = 0
	zeroCfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	zeroSvc := NewService(zeroCfg)

	pItems := wire.NewOrderedMap[any]()
	pItems.Set("ok_item", "ok_item")
	pItems.Set("tie_item", "tie_item")
	pItems.Set("fail_item", "fail_item")
	pQs := wire.NewOrderedMap[wire.Question]()
	pQs.Set("q1", wire.Question{Type: "noul", Instructions: "Match?"})

	_, pBatch, err := zeroSvc.Decide(context.Background(), DecideRequest{Items: pItems, Questions: pQs, Filter: "all"})
	if err != nil {
		t.Fatalf("partial filter batch failed unexpectedly: %v", err)
	}
	if !slices.Equal(pBatch.Matched.Keys(), []string{"ok_item"}) {
		t.Fatalf("expected only ok_item matched, got %v", pBatch.Matched.Keys())
	}
	if !slices.Equal(*pBatch.UncertainIDs, []string{"tie_item"}) {
		t.Fatalf("expected 0.5 tie item in uncertain_ids even with min_confidence=0, got %v", *pBatch.UncertainIDs)
	}
	if *pBatch.DroppedCount != 0 || pBatch.Meta.FailedCount != 1 || pBatch.Errors == nil || pBatch.Errors.Len() != 1 {
		t.Fatalf("expected dropped_count=0 and 1 error in partial filter batch, got dropped=%d meta=%+v errs=%+v",
			*pBatch.DroppedCount, pBatch.Meta, pBatch.Errors)
	}
}

func TestUniformMetadataBatchAndWhatIf(t *testing.T) {
	root := t.TempDir()
	wavPath := filepath.Join(root, "voice.wav")
	if err := os.WriteFile(wavPath, []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x80>\x00\x00\x00}\x00\x00\x02\x00\x10\x00data\x00\x00\x00\x00"), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": body.Model,
			"answers": map[string]any{
				"ok": map[string]any{"type": "noul", "noul": 0.90},
			},
			"usage": map[string]int64{"input_tokens": 25, "output_tokens": 0},
		})
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.MediaRoots = []string{root}
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	cfg.Tiers["omni"] = config.TierConfig{Model: "clef-omni"}
	svc := NewService(cfg)

	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("ok", wire.Question{Type: "noul", Instructions: "OK?"})
	items := wire.NewOrderedMap[any]()
	items.Set("a", "one")
	items.Set("b", "two")

	_, batch, err := svc.Decide(context.Background(), DecideRequest{Items: items, Questions: qs})
	if err != nil {
		t.Fatalf("unfiltered Decide batch failed: %v", err)
	}
	if batch.Model != "clef-flash" || batch.Tier != "fast" || !batch.Calibrated || batch.Usage.TotalTokens != 50 || batch.Meta.TotalTokens != 50 {
		t.Fatalf("unexpected unfiltered batch metadata: model=%q tier=%q calibrated=%t usage=%+v meta=%+v",
			batch.Model, batch.Tier, batch.Calibrated, batch.Usage, batch.Meta)
	}

	// Uniform WhatIf metadata
	uniformSc := wire.NewOrderedMap[ScenarioInput]()
	uniformSc.Set("s1", ScenarioInput{HasState: true, State: "one"})
	uniformSc.Set("s2", ScenarioInput{HasState: true, State: "two"})
	uniformRes, err := svc.WhatIf(context.Background(), WhatIfRequest{Scenarios: uniformSc, Questions: qs})
	if err != nil {
		t.Fatalf("uniform WhatIf failed: %v", err)
	}
	if uniformRes.Model != "clef-flash" || uniformRes.Tier != "fast" || uniformRes.Usage.TotalTokens != 50 || uniformRes.Meta.LatencyMS < 0 {
		t.Fatalf("unexpected uniform WhatIf metadata: model=%q tier=%q usage=%+v meta=%+v",
			uniformRes.Model, uniformRes.Tier, uniformRes.Usage, uniformRes.Meta)
	}
	rawWhatIf, err := json.Marshal(uniformRes)
	if err != nil || !strings.Contains(string(rawWhatIf), `"latency_ms":`) {
		t.Fatalf("expected latency_ms in marshaled WhatIfResult, got err=%v json=%s", err, string(rawWhatIf))
	}

	// Mixed-modality WhatIf metadata
	mixedSc := wire.NewOrderedMap[ScenarioInput]()
	mixedSc.Set("av", ScenarioInput{HasState: true, State: "one", Media: []media.Input{{Path: "voice.wav"}}})
	mixedSc.Set("txt", ScenarioInput{HasState: true, State: "two"})
	mixedRes, err := svc.WhatIf(context.Background(), WhatIfRequest{Scenarios: mixedSc, Questions: qs})
	if err != nil {
		t.Fatalf("mixed WhatIf failed: %v", err)
	}
	if mixedRes.Model != "clef-omni,clef-flash" || mixedRes.Tier != "omni,fast" || mixedRes.Usage.TotalTokens != 50 {
		t.Fatalf("unexpected mixed WhatIf metadata: model=%q tier=%q usage=%+v", mixedRes.Model, mixedRes.Tier, mixedRes.Usage)
	}
}

func TestNormalizeRerankDocuments(t *testing.T) {
	raw := []json.RawMessage{
		json.RawMessage(`"plain text document"`),
		json.RawMessage(`{"title": "AI Pact", "url": "https://example.org/?a=1&b=2", "meta": {"z": 1, "a": 9007199254740993}, "date": "2026-11-20"}`),
	}
	got, err := NormalizeRerankDocuments(raw)
	if err != nil {
		t.Fatalf("NormalizeRerankDocuments failed: %v", err)
	}
	wantObj := `{"title":"AI Pact","url":"https://example.org/?a=1&b=2","meta":{"z":1,"a":9007199254740993},"date":"2026-11-20"}`
	if len(got) != 2 || got[0] != "plain text document" || got[1] != wantObj {
		t.Fatalf("unexpected normalized docs:\ngot:  %q\nwant: %q", got[1], wantObj)
	}

	for _, bad := range []string{`123`, `["nested"]`, `true`, `null`, ``, `{"a":1}{"b":2}`} {
		if _, err := NormalizeRerankDocuments([]json.RawMessage{json.RawMessage(bad)}); err == nil {
			t.Fatalf("expected error for invalid rerank document %s", bad)
		}
	}
}
