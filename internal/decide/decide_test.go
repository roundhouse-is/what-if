package decide

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/abn/what-if-mcp/internal/config"
	"github.com/abn/what-if-mcp/internal/media"
	"github.com/abn/what-if-mcp/internal/wire"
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
