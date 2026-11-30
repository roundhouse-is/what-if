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

func TestWhatIfBaselineDeltasAndSensitivity(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Model string         `json:"model"`
			State map[string]any `json:"state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)

		mode, _ := req.State["mode"].(string)
		var riskP, sevScore float64
		var routePick string
		var routeProbs map[string]float64

		switch mode {
		case "big_change":
			riskP = 0.85
			sevScore = 2.0
			routePick = "block"
			routeProbs = map[string]float64{"allow": 0.15, "block": 0.85}
		case "small_change":
			riskP = 0.30
			sevScore = 1.0
			routePick = "allow"
			routeProbs = map[string]float64{"allow": 0.70, "block": 0.30}
		default: // baseline ("base")
			riskP = 0.20
			sevScore = 0.5
			routePick = "allow"
			routeProbs = map[string]float64{"allow": 0.80, "block": 0.20}
		}

		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": req.Model,
			"answers": map[string]any{
				"risk": map[string]any{"type": "noul", "noul": riskP},
				"sev":  map[string]any{"type": "score", "score": sevScore, "confidence": 0.90},
				"route": map[string]any{
					"type":          "choice",
					"choice":        routePick,
					"confidence":    0.85,
					"probabilities": routeProbs,
				},
			},
			"usage": map[string]int64{"input_tokens": 10, "output_tokens": 0},
		})
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "systemone"
	cfg.MinConfidence = 0.50
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	svc := NewService(cfg)

	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("risk", wire.Question{Type: "noul", Instructions: "Risky?"})
	qs.Set("sev", wire.Question{Type: "score", Instructions: "Severity?", ScoreCriteria: []string{"low", "med", "high"}})
	crit := wire.NewOrderedMap[any]()
	crit.Set("allow", "Allow")
	crit.Set("block", "Block")
	qs.Set("route", wire.Question{Type: "choice", Instructions: "Route?", ChoiceCriteria: crit})

	scenarios := wire.NewOrderedMap[ScenarioInput]()
	scenarios.Set("tweak", ScenarioInput{HasPatch: true, Patch: map[string]any{"mode": "small_change"}})
	scenarios.Set("overhaul", ScenarioInput{HasPatch: true, Patch: map[string]any{"mode": "big_change"}})

	res, err := svc.WhatIf(context.Background(), WhatIfRequest{
		BaseState:    map[string]any{"mode": "base"},
		HasBaseState: true,
		Scenarios:    scenarios,
		Questions:    qs,
	})
	if err != nil {
		t.Fatalf("WhatIf failed: %v", err)
	}
	// 1 baseline + 2 scenarios = 3 calls, 30 total tokens.
	if calls.Load() != 3 || res.Baseline == nil || res.Usage.TotalTokens != 30 {
		t.Fatalf("expected baseline evaluation (3 calls, 30 tokens), got calls=%d baseline=%v usage=%+v",
			calls.Load(), res.Baseline != nil, res.Usage)
	}

	riskComp, _ := res.Comparison.Get("risk")
	if riskComp.BaselineValue == nil || *riskComp.BaselineValue != 0.20 {
		t.Fatalf("expected risk baseline_value=0.20, got %+v", riskComp.BaselineValue)
	}
	dTweak, _ := riskComp.DeltasVsBase.Get("tweak")
	dOverhaul, _ := riskComp.DeltasVsBase.Get("overhaul")
	if math.Abs(dTweak-0.10) > 1e-6 || math.Abs(dOverhaul-0.65) > 1e-6 {
		t.Fatalf("unexpected risk deltas: tweak=%v overhaul=%v", dTweak, dOverhaul)
	}
	if !slices.Equal(riskComp.FlipsVsBase, []string{"overhaul"}) {
		t.Fatalf("expected risk flips_vs_base=[overhaul], got %v", riskComp.FlipsVsBase)
	}

	routeComp, _ := res.Comparison.Get("route")
	if routeComp.BaselinePick != "allow" || !slices.Equal(routeComp.FlipsVsBase, []string{"overhaul"}) {
		t.Fatalf("unexpected route baseline comparison: %+v", routeComp)
	}
	tvdOverhaul, _ := routeComp.DeltasVsBase.Get("overhaul")
	if math.Abs(tvdOverhaul-0.65) > 1e-6 {
		t.Fatalf("expected choice TVD=0.65, got %v", tvdOverhaul)
	}

	// Sensitivity ranking: overhaul (risk=0.65, sev=(2.0-0.5)/2=0.75, route=0.65 -> max=0.75, mean=0.683333, flips=2) > tweak.
	if len(res.Sensitivity) != 2 || res.Sensitivity[0].Scenario != "overhaul" {
		t.Fatalf("unexpected sensitivity ranking: %+v", res.Sensitivity)
	}
	top := res.Sensitivity[0]
	if math.Abs(top.MaxLeverage-0.75) > 1e-6 || math.Abs(top.MeanLeverage-0.683333) > 1e-5 || top.FlipCount != 2 || !slices.Equal(top.FlippedQs, []string{"risk", "route"}) {
		t.Fatalf("unexpected top sensitivity entry: %+v", top)
	}

	// include_baseline=false skips baseline HTTP call and omits baseline & sensitivity.
	calls.Store(0)
	noBase := false
	resNoBase, err := svc.WhatIf(context.Background(), WhatIfRequest{
		BaseState:       map[string]any{"mode": "base"},
		HasBaseState:    true,
		IncludeBaseline: &noBase,
		Scenarios:       scenarios,
		Questions:       qs,
	})
	if err != nil {
		t.Fatalf("WhatIf include_baseline=false failed: %v", err)
	}
	if calls.Load() != 2 || resNoBase.Baseline != nil || len(resNoBase.Sensitivity) != 0 {
		t.Fatalf("expected baseline skipped, got calls=%d baseline=%v sens=%+v",
			calls.Load(), resNoBase.Baseline, resNoBase.Sensitivity)
	}

	// include_baseline=true without base_state errors cleanly.
	yesBase := true
	if _, err := svc.WhatIf(context.Background(), WhatIfRequest{
		IncludeBaseline: &yesBase,
		Scenarios:       scenarios,
		Questions:       qs,
	}); err == nil || !strings.Contains(err.Error(), "base_state") {
		t.Fatalf("expected error for include_baseline=true without base_state, got %v", err)
	}

	// Refused choice answer must be excluded from deltas_vs_base and sensitivity compared count.
	refSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			InputJSON map[string]any `json:"input_json"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.InputJSON == nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"model": "clef-flash", "answers": []any{}})
			return
		}
		mode, _ := req.InputJSON["mode"].(string)
		riskP := 0.10
		if mode == "s2" {
			riskP = 0.90
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "clef-flash",
			"answers": []map[string]any{
				{"type": "predicate", "name": "risk", "probability": riskP},
				{"type": "refusal", "name": "route", "reason": "policy"},
			},
		})
	}))
	defer refSrv.Close()

	refCfg := config.Default()
	refCfg.BaseURL = refSrv.URL
	refCfg.Wire = "openai"
	refCfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	refSvc := NewService(refCfg)

	refQs := wire.NewOrderedMap[wire.Question]()
	refQs.Set("risk", wire.Question{Type: "noul", Instructions: "Risky?"})
	refQs.Set("route", wire.Question{Type: "choice", Instructions: "Route?", ChoiceCriteria: crit})
	refSc := wire.NewOrderedMap[ScenarioInput]()
	refSc.Set("s1", ScenarioInput{HasPatch: true, Patch: map[string]any{"mode": "s1"}})
	refSc.Set("s2", ScenarioInput{HasPatch: true, Patch: map[string]any{"mode": "s2"}})

	refRes, err := refSvc.WhatIf(context.Background(), WhatIfRequest{
		BaseState:    map[string]any{"mode": "base"},
		HasBaseState: true,
		Scenarios:    refSc,
		Questions:    refQs,
	})
	if err != nil {
		t.Fatalf("refused WhatIf failed: %v", err)
	}
	rc, _ := refRes.Comparison.Get("route")
	if rc.DeltasVsBase != nil && rc.DeltasVsBase.Len() > 0 {
		t.Fatalf("did not expect refused choice in deltas_vs_base: %+v", rc.DeltasVsBase)
	}
	// MeanLeverage for s2 must be 0.80 / 1 = 0.80 (not 0.80 / 2 = 0.40 diluted by refused choice).
	if len(refRes.Sensitivity) == 0 || math.Abs(refRes.Sensitivity[0].MeanLeverage-0.80) > 1e-6 {
		t.Fatalf("expected refused choice excluded from sensitivity denominator (mean=0.80), got %+v", refRes.Sensitivity)
	}
}
