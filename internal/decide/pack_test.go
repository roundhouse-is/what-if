package decide

import (
	"context"
	"encoding/json"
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
	"github.com/roundhouse-is/what-if/internal/wire"
)

func mustWritePackFile(t *testing.T, dir, filename, body string) string {
	t.Helper()
	path := filepath.Join(dir, filename)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPackWhenMaskAndEscalationSkip(t *testing.T) {
	var mu sync.Mutex
	var fastReqs, accReqs [][]string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string                          `json:"model"`
			Questions *wire.OrderedMap[wire.Question] `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		keys := req.Questions.Keys()

		mu.Lock()
		if req.Model == "clef-flash" {
			fastReqs = append(fastReqs, keys)
		} else {
			accReqs = append(accReqs, keys)
		}
		mu.Unlock()

		ans := make(map[string]any, len(keys))
		for _, k := range keys {
			switch {
			case k == "is_sql":
				// Confidently false -> downstream when="is_sql == true" must mask followup.
				ans[k] = map[string]any{"type": "noul", "noul": 0.05}
			case k == "followup":
				// Would trigger escalation if not masked!
				ans[k] = map[string]any{"type": "noul", "noul": 0.52}
			case k == "gate_uncertain" && req.Model == "clef-flash":
				// Borderline on fast -> escalates.
				ans[k] = map[string]any{"type": "noul", "noul": 0.53}
			case k == "gate_uncertain" && req.Model == "clef-27b":
				ans[k] = map[string]any{"type": "noul", "noul": 0.96}
			default:
				ans[k] = map[string]any{"type": "noul", "noul": 0.90}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"answers": ans,
			"usage":   map[string]int64{"input_tokens": 10, "output_tokens": 5},
		})
	}))
	defer srv.Close()

	packDir := t.TempDir()
	mustWritePackFile(t, packDir, "sql-guard.toml", `
schema_version = "1"
name = "sql-guard"
version = "1.0"
model = "fast"
pass_if = "gate_uncertain == true && (!is_sql || followup == false)"

[questions.is_sql]
type = "noul"
instructions = "Contains SQL?"

[questions.followup]
type = "noul"
instructions = "Contains destructive DROP TABLE?"
when = "is_sql == true"

[questions.gate_uncertain]
type = "noul"
instructions = "Clean syntax?"
`)

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "systemone"
	cfg.MinConfidence = 0.70
	cfg.PackDirs = []string{packDir}
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash", EscalateTo: "accurate"}
	cfg.Tiers["accurate"] = config.TierConfig{Model: "clef-27b"}

	svc := NewService(cfg)
	if err := svc.InitPacks(); err != nil {
		t.Fatalf("InitPacks failed: %v", err)
	}

	res, _, err := svc.Decide(context.Background(), DecideRequest{
		Pack:     "sql-guard",
		State:    "plain go function",
		HasState: true,
	})
	if err != nil {
		t.Fatalf("Decide failed: %v", err)
	}

	if len(fastReqs) != 1 || !slices.Equal(fastReqs[0], []string{"is_sql", "followup", "gate_uncertain"}) {
		t.Fatalf("expected fast tier to receive all 3 questions once, got %+v", fastReqs)
	}
	if len(accReqs) != 1 || !slices.Equal(accReqs[0], []string{"gate_uncertain"}) {
		t.Fatalf("expected accurate tier to retry ONLY [gate_uncertain] (not masked followup), got %+v", accReqs)
	}
	fAns, ok := res.Answers.Get("followup")
	if !ok {
		t.Fatal("missing followup answer")
	}
	if !fAns.Skipped || fAns.Uncertain || fAns.SkippedReason == "" {
		t.Fatalf("expected skipped=true, uncertain=false, non-empty skipped_reason for followup, got %+v", fAns)
	}
	if res.Pack == nil || res.Pack.Name != "sql-guard" || res.Pack.Verdict != "pass" {
		t.Fatalf("unexpected pack outcome: %+v", res.Pack)
	}
}

func TestPackEscalationPreservesNowApplicableFollowup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string                          `json:"model"`
			Questions *wire.OrderedMap[wire.Question] `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ans := make(map[string]any)
		for _, k := range req.Questions.Keys() {
			switch {
			case k == "gate" && req.Model == "fast-m":
				ans[k] = map[string]any{"type": "noul", "noul": 0.55} // uncertain on fast
			case k == "gate" && req.Model == "acc-m":
				ans[k] = map[string]any{"type": "noul", "noul": 0.95} // true after escalation
			case k == "detail":
				ans[k] = map[string]any{"type": "noul", "noul": 0.90} // confident true on fast!
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"answers": ans,
		})
	}))
	defer srv.Close()

	packDir := t.TempDir()
	mustWritePackFile(t, packDir, "preserve.toml", `
schema_version = "1"
name = "preserve"
version = "1.0"
model = "fast"
pass_if = "gate && detail"

[questions.gate]
type = "noul"
instructions = "Gate passes?"

[questions.detail]
type = "noul"
instructions = "Detail passes?"
when = "gate == true"
`)

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "systemone"
	cfg.MinConfidence = 0.70
	cfg.PackDirs = []string{packDir}
	cfg.Tiers["fast"] = config.TierConfig{Model: "fast-m", EscalateTo: "accurate"}
	cfg.Tiers["accurate"] = config.TierConfig{Model: "acc-m"}

	svc := NewService(cfg)
	if err := svc.InitPacks(); err != nil {
		t.Fatal(err)
	}

	res, _, err := svc.Decide(context.Background(), DecideRequest{
		Pack:     "preserve",
		State:    "check",
		HasState: true,
	})
	if err != nil {
		t.Fatalf("Decide failed: %v", err)
	}
	dAns, ok := res.Answers.Get("detail")
	if !ok || dAns.Skipped || dAns.Noul == nil || *dAns.Noul < 0.85 {
		t.Fatalf("expected detail answer preserved unmasked after gate upgraded on escalation, got %+v", dAns)
	}
	if res.Pack == nil || res.Pack.Verdict != "pass" {
		t.Fatalf("expected verdict=pass, got %+v", res.Pack)
	}
}

func TestPackTwoStageBatchFunnel(t *testing.T) {
	var s1Count atomic.Int64
	var s2Count atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string                          `json:"model"`
			State     map[string]any                  `json:"state"`
			Questions *wire.OrderedMap[wire.Question] `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		itemStr, _ := req.State["item"].(string)
		ans := make(map[string]any)
		if req.Model == "stage2-m" {
			s2Count.Add(1)
			for _, k := range req.Questions.Keys() {
				if k == "deep" {
					if strings.Contains(itemStr, "bad") {
						ans[k] = map[string]any{"type": "noul", "noul": 0.94}
					} else {
						ans[k] = map[string]any{"type": "noul", "noul": 0.08}
					}
				}
			}
		} else {
			s1Count.Add(1)
			for _, k := range req.Questions.Keys() {
				if k == "needs_deep" {
					if strings.HasPrefix(itemStr, "hot") {
						ans[k] = map[string]any{"type": "noul", "noul": 0.92}
					} else {
						ans[k] = map[string]any{"type": "noul", "noul": 0.06}
					}
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"answers": ans,
			"usage":   map[string]int64{"input_tokens": 5, "output_tokens": 5},
		})
	}))
	defer srv.Close()

	packDir := t.TempDir()
	mustWritePackFile(t, packDir, "funnel.toml", `
schema_version = "1"
name = "funnel"
version = "1.0"
model = "fast"
stage2_model = "accurate"
pass_if = "needs_deep == false || deep == false"

[questions.needs_deep]
type = "noul"
stage = 1
instructions = "Requires deep inspection?"

[questions.deep]
type = "noul"
stage = 2
when = "needs_deep == true"
instructions = "Deep violation found?"
`)

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "systemone"
	cfg.MinConfidence = 0.70
	cfg.MaxParallel = 4
	cfg.PackDirs = []string{packDir}
	cfg.Tiers["fast"] = config.TierConfig{Model: "stage1-m"}
	cfg.Tiers["accurate"] = config.TierConfig{Model: "stage2-m"}

	svc := NewService(cfg)
	if err := svc.InitPacks(); err != nil {
		t.Fatal(err)
	}

	items := wire.NewOrderedMap[any]()
	items.Set("i1", "cold-a")
	items.Set("i2", "hot-good")
	items.Set("i3", "cold-b")
	items.Set("i4", "cold-c")
	items.Set("i5", "cold-d")
	items.Set("i6", "hot-bad")
	items.Set("i7", "cold-e")
	items.Set("i8", "cold-f")
	items.Set("i9", "cold-g")
	items.Set("i10", "cold-h")

	_, batch, err := svc.Decide(context.Background(), DecideRequest{
		Pack:  "funnel",
		Items: items,
	})
	if err != nil {
		t.Fatalf("Decide batch funnel failed: %v", err)
	}

	if s1Count.Load() != 10 {
		t.Fatalf("expected 10 stage-1 calls, got %d", s1Count.Load())
	}
	if s2Count.Load() != 2 {
		t.Fatalf("expected 2 stage-2 calls, got %d", s2Count.Load())
	}
	if batch.Results.Len() != 10 {
		t.Fatalf("expected 10 results, got %d", batch.Results.Len())
	}

	coldRes, _ := batch.Results.Get("i1")
	deepCold, _ := coldRes.Answers.Get("deep")
	if !deepCold.Skipped || coldRes.Pack.Verdict != "pass" {
		t.Fatalf("expected i1 deep skipped and verdict=pass, got ans=%+v pack=%+v", deepCold, coldRes.Pack)
	}

	hotGood, _ := batch.Results.Get("i2")
	if hotGood.Pack.Verdict != "pass" {
		t.Fatalf("expected i2 verdict=pass, got %+v", hotGood.Pack)
	}
	hotBad, _ := batch.Results.Get("i6")
	if hotBad.Pack.Verdict != "fail" {
		t.Fatalf("expected i6 verdict=fail, got %+v", hotBad.Pack)
	}
}

func TestPackLockPacksAndMutualExclusion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Questions *wire.OrderedMap[wire.Question] `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ans := make(map[string]any)
		for _, k := range req.Questions.Keys() {
			ans[k] = map[string]any{"type": "noul", "noul": 0.9}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"model": "m", "answers": ans})
	}))
	defer srv.Close()

	packDir := t.TempDir()
	mustWritePackFile(t, packDir, "locked.toml", `
schema_version = "1"
name = "locked"
version = "1.0"
pass_if = "ok == true"

[questions.ok]
type = "noul"
instructions = "Is OK?"
`)

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "systemone"
	cfg.PackDirs = []string{packDir}
	cfg.LockPacks = true

	svc := NewService(cfg)
	if err := svc.InitPacks(); err != nil {
		t.Fatal(err)
	}

	adhoc := wire.NewOrderedMap[wire.Question]()
	adhoc.Set("q", wire.Question{Type: "noul", Instructions: "Ad-hoc?"})

	if _, _, err := svc.Decide(context.Background(), DecideRequest{
		State:     "x",
		HasState:  true,
		Questions: adhoc,
	}); err == nil || !strings.Contains(err.Error(), "lock_packs") {
		t.Fatalf("expected lock_packs rejection on Decide, got %v", err)
	}

	sc := wire.NewOrderedMap[ScenarioInput]()
	sc.Set("s1", ScenarioInput{State: "a", HasState: true})
	sc.Set("s2", ScenarioInput{State: "b", HasState: true})

	if _, err := svc.WhatIf(context.Background(), WhatIfRequest{
		Scenarios: sc,
		Questions: adhoc,
	}); err == nil || !strings.Contains(err.Error(), "lock_packs") {
		t.Fatalf("expected lock_packs rejection on WhatIf, got %v", err)
	}

	if _, _, err := svc.Decide(context.Background(), DecideRequest{
		Pack:      "locked",
		Questions: adhoc,
		State:     "x",
		HasState:  true,
	}); err == nil || !strings.Contains(err.Error(), "cannot combine pack") {
		t.Fatalf("expected mutual exclusion error on Decide, got %v", err)
	}

	if _, err := svc.WhatIf(context.Background(), WhatIfRequest{
		Pack:      "locked",
		Questions: adhoc,
		Scenarios: sc,
	}); err == nil || !strings.Contains(err.Error(), "cannot combine pack") {
		t.Fatalf("expected mutual exclusion error on WhatIf, got %v", err)
	}
}

func TestWhatIfWithPackAndSkippedComparison(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			State     string                          `json:"state"`
			Questions *wire.OrderedMap[wire.Question] `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ans := make(map[string]any)
		for _, k := range req.Questions.Keys() {
			switch k {
			case "enabled":
				if req.State == "on" || req.State == "on-bad" {
					ans[k] = map[string]any{"type": "noul", "noul": 0.95}
				} else {
					ans[k] = map[string]any{"type": "noul", "noul": 0.05}
				}
			case "risky":
				if req.State == "on-bad" {
					ans[k] = map[string]any{"type": "noul", "noul": 0.90}
				} else {
					ans[k] = map[string]any{"type": "noul", "noul": 0.10}
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"model": "m", "answers": ans})
	}))
	defer srv.Close()

	packDir := t.TempDir()
	mustWritePackFile(t, packDir, "gate.toml", `
schema_version = "1"
name = "gate"
version = "2.1"
pass_if = "enabled == false || risky == false"

[questions.enabled]
type = "noul"
instructions = "Feature enabled?"

[questions.risky]
type = "noul"
instructions = "Is risky?"
when = "enabled == true"
`)

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "systemone"
	cfg.MinConfidence = 0.70
	cfg.PackDirs = []string{packDir}
	cfg.Tiers["fast"] = config.TierConfig{Model: "m"}
	svc := NewService(cfg)
	if err := svc.InitPacks(); err != nil {
		t.Fatal(err)
	}

	sc := wire.NewOrderedMap[ScenarioInput]()
	sc.Set("safe_on", ScenarioInput{State: "on", HasState: true})
	sc.Set("bad_on", ScenarioInput{State: "on-bad", HasState: true})

	incBase := true
	res, err := svc.WhatIf(context.Background(), WhatIfRequest{
		Pack:            "gate",
		BaseState:       "off",
		HasBaseState:    true,
		IncludeBaseline: &incBase,
		Scenarios:       sc,
	})
	if err != nil {
		t.Fatalf("WhatIf failed: %v", err)
	}
	if res.Pack == nil || res.Pack.Name != "gate" || res.Pack.Version != "2.1" {
		t.Fatalf("expected top-level Pack header, got %+v", res.Pack)
	}
	if res.Baseline == nil || res.Baseline.Pack == nil || res.Baseline.Pack.Verdict != "pass" {
		t.Fatalf("expected baseline verdict=pass, got %+v", res.Baseline)
	}
	baseRisky, _ := res.Baseline.Answers.Get("risky")
	if !baseRisky.Skipped {
		t.Fatalf("expected baseline risky answer skipped, got %+v", baseRisky)
	}
	badSc, _ := res.Scenarios.Get("bad_on")
	if badSc.Pack == nil || badSc.Pack.Verdict != "fail" {
		t.Fatalf("expected bad_on verdict=fail, got %+v", badSc.Pack)
	}
	riskyComp, _ := res.Comparison.Get("risky")
	if riskyComp.BaselineValue != nil {
		t.Fatalf("expected skipped baseline risky answer omitted from Comparison.BaselineValue, got %v", *riskyComp.BaselineValue)
	}
}

func TestEvaluateFilterItemSkipsAndListDecidersPacks(t *testing.T) {
	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("q1", wire.Question{Type: "noul", Instructions: "Primary?"})
	qs.Set("q2", wire.Question{Type: "noul", Instructions: "Conditional?"})

	p1 := 0.90
	c1 := 0.80
	answers := wire.NewOrderedMap[EnrichedAnswer]()
	answers.Set("q1", EnrichedAnswer{Type: "noul", Noul: &p1, Confidence: &c1})
	answers.Set("q2", EnrichedAnswer{Type: "noul", Skipped: true, SkippedReason: "when false"})

	outcome, conf := EvaluateFilterItem(qs, answers, "all")
	if outcome != FilterMatch || conf != 0.80 {
		t.Fatalf("expected FilterMatch (0.80) when conditional noul skipped, got %v (%v)", outcome, conf)
	}

	allSkipped := wire.NewOrderedMap[EnrichedAnswer]()
	allSkipped.Set("q1", EnrichedAnswer{Type: "noul", Skipped: true, SkippedReason: "skipped"})
	allSkipped.Set("q2", EnrichedAnswer{Type: "noul", Skipped: true, SkippedReason: "skipped"})
	outcome2, _ := EvaluateFilterItem(qs, allSkipped, "all")
	if outcome2 != FilterDrop {
		t.Fatalf("expected FilterDrop when all noul questions are skipped, got %v", outcome2)
	}

	packDir := t.TempDir()
	mustWritePackFile(t, packDir, "alpha.toml", `
schema_version = "1"
name = "alpha"
version = "1.0"
pass_if = "a == true"

[questions.a]
type = "noul"
instructions = "A?"
`)
	cfg := config.Default()
	cfg.PackDirs = []string{packDir}
	cfg.LockPacks = true
	svc := NewService(cfg)
	if err := svc.InitPacks(); err != nil {
		t.Fatal(err)
	}
	deciders, err := svc.ListDeciders(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !deciders.LockPacks || len(deciders.Packs) != 1 || deciders.Packs[0].Name != "alpha" {
		t.Fatalf("unexpected ListDeciders pack view: %+v", deciders)
	}
}

func TestPackEscalationMissingTargetFunnelNoDoubleCountAndBatchErr(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string                          `json:"model"`
			Questions *wire.OrderedMap[wire.Question] `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ans := make(map[string]any)
		for _, k := range req.Questions.Keys() {
			switch req.Model {
			case "fast-m":
				// Uncertain on fast -> escalates in stage 1 and stage 2.
				ans[k] = map[string]any{"type": "noul", "noul": 0.55}
			default:
				ans[k] = map[string]any{"type": "noul", "noul": 0.92}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"model": req.Model, "answers": ans})
	}))
	defer srv.Close()

	packDir := t.TempDir()
	mustWritePackFile(t, packDir, "noacc.toml", `
schema_version = "1"
name = "noacc"
escalate_to = "accurate"

[questions.q]
type = "noul"
instructions = "Q?"
`)
	mustWritePackFile(t, packDir, "double.toml", `
schema_version = "1"
name = "double"
model = "fast"
escalate_to = "accurate"
pass_if = "s1 && s2"

[questions.s1]
type = "noul"
stage = 1
instructions = "S1?"

[questions.s2]
type = "noul"
stage = 2
when = "s1 == true"
instructions = "S2?"
`)

	// 1. Missing accurate tier with pack escalate_to="accurate" fails instead of falling back to fast.
	cfgNoAcc := config.Default()
	cfgNoAcc.BaseURL = srv.URL
	cfgNoAcc.Wire = "systemone"
	cfgNoAcc.PackDirs = []string{packDir}
	cfgNoAcc.Tiers["fast"] = config.TierConfig{Model: "fast-m"}
	svcNoAcc := NewService(cfgNoAcc)
	if err := svcNoAcc.InitPacks(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svcNoAcc.Decide(context.Background(), DecideRequest{
		Pack:     "noacc",
		State:    "x",
		HasState: true,
	}); err == nil || !strings.Contains(err.Error(), "accurate") {
		t.Fatalf("expected error for unconfigured accurate escalation tier, got %v", err)
	}

	// 2. Same item escalating in both stage 1 and stage 2 counts once (EscalatedCount == 1 <= ItemCount).
	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "systemone"
	cfg.MinConfidence = 0.70
	cfg.MaxItems = 1
	cfg.PackDirs = []string{packDir}
	cfg.Tiers["fast"] = config.TierConfig{Model: "fast-m"}
	cfg.Tiers["accurate"] = config.TierConfig{Model: "acc-m"}
	svc := NewService(cfg)
	if err := svc.InitPacks(); err != nil {
		t.Fatal(err)
	}

	items := wire.NewOrderedMap[any]()
	items.Set("one", "item-1")
	_, batch, err := svc.Decide(context.Background(), DecideRequest{
		Pack:  "double",
		Items: items,
	})
	if err != nil {
		t.Fatalf("Decide funnel failed: %v", err)
	}
	if batch.Meta.EscalatedCount != 1 {
		t.Fatalf("expected EscalatedCount=1 (not double-counted), got %d", batch.Meta.EscalatedCount)
	}

	// 3. Batch error returns nil batch pointer.
	twoItems := wire.NewOrderedMap[any]()
	twoItems.Set("a", "1")
	twoItems.Set("b", "2")
	_, errBatch, err := svc.Decide(context.Background(), DecideRequest{
		Pack:  "double",
		Items: twoItems,
	})
	if err == nil || errBatch != nil {
		t.Fatalf("expected nil BatchDecideResult on error, got batch=%+v err=%v", errBatch, err)
	}
}
