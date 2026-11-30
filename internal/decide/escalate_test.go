package decide

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/media"
	"github.com/roundhouse-is/what-if/internal/wire"
)

func TestTierEscalationSelectiveSubsetOrderAndUsage(t *testing.T) {
	var mu sync.Mutex
	var fastReqs [][]string
	var accReqs [][]string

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
			case req.Model == "clef-flash" && k == "q3":
				// Confidence = |2*0.54 - 1| = 0.08 < 0.70 -> uncertain.
				ans[k] = map[string]any{"type": "noul", "noul": 0.54}
			case req.Model == "clef-27b":
				ans[k] = map[string]any{"type": "noul", "noul": 0.92}
			default:
				ans[k] = map[string]any{"type": "noul", "noul": 0.90}
			}
		}
		tok := int64(30)
		if req.Model == "clef-27b" {
			tok = 50
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"answers": ans,
			"usage":   map[string]int64{"input_tokens": tok, "output_tokens": 0},
		})
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "systemone"
	cfg.MinConfidence = 0.70
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash", EscalateTo: "accurate"}
	cfg.Tiers["accurate"] = config.TierConfig{Model: "clef-27b"}
	svc := NewService(cfg)

	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("q1", wire.Question{Type: "noul", Instructions: "First?"})
	qs.Set("q2", wire.Question{Type: "noul", Instructions: "Second?"})
	qs.Set("q3", wire.Question{Type: "noul", Instructions: "Borderline?"})
	qs.Set("q4", wire.Question{Type: "noul", Instructions: "Fourth?"})

	res, _, err := svc.Decide(context.Background(), DecideRequest{
		State:     "payload",
		HasState:  true,
		Questions: qs,
	})
	if err != nil {
		t.Fatalf("Decide failed: %v", err)
	}

	if len(fastReqs) != 1 || !slices.Equal(fastReqs[0], []string{"q1", "q2", "q3", "q4"}) {
		t.Fatalf("unexpected fast requests: %+v", fastReqs)
	}
	if len(accReqs) != 1 || !slices.Equal(accReqs[0], []string{"q3"}) {
		t.Fatalf("expected accurate tier to receive ONLY [q3], got %+v", accReqs)
	}
	if !slices.Equal(res.Answers.Keys(), []string{"q1", "q2", "q3", "q4"}) {
		t.Fatalf("answer key order mutated: %v", res.Answers.Keys())
	}

	a1, _ := res.Answers.Get("q1")
	a3, _ := res.Answers.Get("q3")
	if a1.EscalatedFrom != "" {
		t.Fatalf("did not expect q1 to be escalated: %+v", a1)
	}
	if a3.EscalatedFrom != "fast" || a3.Uncertain || a3.Noul == nil || *a3.Noul != 0.92 {
		t.Fatalf("unexpected escalated q3 answer: %+v", a3)
	}
	if res.Model != "clef-27b" || res.Tier != "accurate" || res.Usage.TotalTokens != 80 {
		t.Fatalf("unexpected escalated envelope: model=%q tier=%q usage=%+v", res.Model, res.Tier, res.Usage)
	}
	if !res.Meta.Escalated || res.Meta.InitialTier != "fast" || !slices.Equal(res.Meta.EscalatedQuestions, []string{"q3"}) {
		t.Fatalf("unexpected escalation meta: %+v", res.Meta)
	}

	// Explicit escalate=false suppresses configured tier escalation.
	noEsc := false
	resNoEsc, _, err := svc.Decide(context.Background(), DecideRequest{
		State:     "payload",
		HasState:  true,
		Questions: qs,
		Escalate:  &noEsc,
	})
	if err != nil {
		t.Fatalf("Decide escalate=false failed: %v", err)
	}
	if resNoEsc.Meta.Escalated || len(accReqs) != 1 {
		t.Fatalf("expected escalate=false to skip accurate tier, meta=%+v accReqs=%+v", resNoEsc.Meta, accReqs)
	}
}

func TestTierEscalationRefusalDoesNotEscalate(t *testing.T) {
	var accCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Model == "clef-27b" {
			accCalls.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": req.Model,
			"answers": []map[string]any{
				{"type": "refusal", "name": "q1", "reason": "policy"},
			},
			"usage": map[string]int64{"input_tokens": 12, "output_tokens": 0},
		})
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "openai"
	cfg.MinConfidence = 0.70
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash", EscalateTo: "accurate"}
	cfg.Tiers["accurate"] = config.TierConfig{Model: "clef-27b"}
	svc := NewService(cfg)

	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("q1", wire.Question{Type: "noul", Instructions: "Policy check?"})

	res, _, err := svc.Decide(context.Background(), DecideRequest{
		State:     "blocked content",
		HasState:  true,
		Questions: qs,
	})
	if err != nil {
		t.Fatalf("Decide failed: %v", err)
	}
	a1, _ := res.Answers.Get("q1")
	if accCalls.Load() != 0 || !a1.Refused || !a1.Uncertain || res.Meta.Escalated {
		t.Fatalf("expected refusal not to escalate: accCalls=%d ans=%+v meta=%+v", accCalls.Load(), a1, res.Meta)
	}
}

func TestTierEscalationMarginTriggerAndGuards(t *testing.T) {
	root := t.TempDir()
	wavPath := filepath.Join(root, "clip.wav")
	if err := os.WriteFile(wavPath, []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x80>\x00\x00\x00}\x00\x00\x02\x00\x10\x00data\x00\x00\x00\x00"), 0o600); err != nil {
		t.Fatal(err)
	}

	var accCalls atomic.Int32
	var crossAuthHeader string
	var crossMu sync.Mutex

	defaultSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Model == "clef-27b" {
			accCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "clef-27b",
				"answers": map[string]any{
					"route": map[string]any{
						"type":          "choice",
						"choice":        "b",
						"confidence":    0.85,
						"probabilities": map[string]float64{"a": 0.15, "b": 0.85},
					},
				},
			})
			return
		}
		if req.Model == "clef-omni" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "clef-omni",
				"answers": map[string]any{
					"ok": map[string]any{"type": "noul", "noul": 0.52},
				},
			})
			return
		}
		// Confident (>= 0.15) would pass min_confidence=0.10, but top2_margin=0.06 < 0.15 triggers margin escalation.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "clef-flash",
			"answers": map[string]any{
				"route": map[string]any{
					"type":          "choice",
					"choice":        "a",
					"confidence":    0.20,
					"probabilities": map[string]float64{"a": 0.53, "b": 0.47},
				},
			},
		})
	}))
	defer defaultSrv.Close()

	crossSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		crossMu.Lock()
		crossAuthHeader = r.Header.Get("Authorization")
		crossMu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "cross-27b",
			"answers": map[string]any{
				"route": map[string]any{"type": "choice", "choice": "b", "confidence": 0.9, "probabilities": map[string]float64{"a": 0.1, "b": 0.9}},
			},
		})
	}))
	defer crossSrv.Close()

	// 1. Margin trigger escalates even when uncertain=false.
	margin := 0.15
	cfg := config.Default()
	cfg.BaseURL = defaultSrv.URL
	cfg.Wire = "systemone"
	cfg.MinConfidence = 0.10
	cfg.MediaRoots = []string{root}
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash", EscalateTo: "accurate", EscalateMinMargin: &margin}
	cfg.Tiers["accurate"] = config.TierConfig{Model: "clef-27b"}
	cfg.Tiers["omni"] = config.TierConfig{Model: "clef-omni", EscalateTo: "accurate"}
	svc := NewService(cfg)

	crit := wire.NewOrderedMap[any]()
	crit.Set("a", "A")
	crit.Set("b", "B")
	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("route", wire.Question{Type: "choice", Instructions: "Pick?", ChoiceCriteria: crit})

	res, _, err := svc.Decide(context.Background(), DecideRequest{State: "x", HasState: true, Questions: qs})
	if err != nil {
		t.Fatalf("margin escalation failed: %v", err)
	}
	ans, _ := res.Answers.Get("route")
	if accCalls.Load() != 1 || ans.Choice != "b" || ans.EscalatedFrom != "fast" {
		t.Fatalf("expected margin trigger escalation to b, calls=%d ans=%+v", accCalls.Load(), ans)
	}

	// 2. Audio/video on omni does not escalate to non-omni accurate tier.
	avQs := wire.NewOrderedMap[wire.Question]()
	avQs.Set("ok", wire.Question{Type: "noul", Instructions: "Clear?"})
	avRes, _, err := svc.Decide(context.Background(), DecideRequest{
		Media:     []media.Input{{Path: "clip.wav"}},
		Questions: avQs,
	})
	if err != nil {
		t.Fatalf("av Decide failed: %v", err)
	}
	if avRes.Meta.Escalated || !slices.Contains(avRes.Meta.Warnings, "escalation_skipped:modality_mismatch") {
		t.Fatalf("expected modality_mismatch skip warning, got meta=%+v", avRes.Meta)
	}

	// 3. Cross-origin passthrough without tier API key skips rather than leaking caller key.
	passCfg := config.Default()
	passCfg.BaseURL = defaultSrv.URL
	passCfg.Wire = "systemone"
	passCfg.MinConfidence = 0.70
	passCfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash", EscalateTo: "accurate", EscalateMinMargin: &margin}
	passCfg.Tiers["accurate"] = config.TierConfig{Model: "cross-27b", BaseURL: crossSrv.URL}
	passSvc := NewService(passCfg)

	ctxWithCaller := WithUpstreamAPIKey(context.Background(), "caller-secret-token")
	passRes, _, err := passSvc.Decide(ctxWithCaller, DecideRequest{State: "x", HasState: true, Questions: qs})
	if err != nil {
		t.Fatalf("passthrough cross-origin Decide failed: %v", err)
	}
	crossMu.Lock()
	gotCrossAuth := crossAuthHeader
	crossMu.Unlock()
	if gotCrossAuth != "" || passRes.Meta.Escalated || !slices.Contains(passRes.Meta.Warnings, "escalation_skipped:cross_origin_no_key") {
		t.Fatalf("expected cross_origin_no_key skip with zero cross calls, auth=%q meta=%+v", gotCrossAuth, passRes.Meta)
	}
}

func TestTierEscalationBatchFilterSelective(t *testing.T) {
	var accItems []string
	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string                          `json:"model"`
			State     map[string]any                  `json:"state"`
			Questions *wire.OrderedMap[wire.Question] `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		item, _ := req.State["item"].(string)

		if req.Model == "clef-27b" {
			mu.Lock()
			accItems = append(accItems, item)
			mu.Unlock()
		}

		p := 0.95
		switch item {
		case "drop_me":
			p = 0.05
		case "borderline":
			if req.Model == "clef-flash" {
				p = 0.52
			} else {
				p = 0.91
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"answers": map[string]any{"ok": map[string]any{"type": "noul", "noul": p}},
			"usage":   map[string]int64{"input_tokens": 10, "output_tokens": 0},
		})
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "systemone"
	cfg.MinConfidence = 0.70
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash", EscalateTo: "accurate"}
	cfg.Tiers["accurate"] = config.TierConfig{Model: "clef-27b"}
	svc := NewService(cfg)

	items := wire.NewOrderedMap[any]()
	items.Set("k1", "keep_me")
	items.Set("k2", "drop_me")
	items.Set("k3", "borderline")

	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("ok", wire.Question{Type: "noul", Instructions: "Keep?"})

	_, batch, err := svc.Decide(context.Background(), DecideRequest{
		Items:     items,
		Questions: qs,
		Filter:    "all",
	})
	if err != nil {
		t.Fatalf("batch filter with escalation failed: %v", err)
	}
	if !slices.Equal(accItems, []string{"borderline"}) {
		t.Fatalf("expected accurate tier to run ONLY on borderline, got %v", accItems)
	}
	if !slices.Equal(batch.Matched.Keys(), []string{"k1", "k3"}) || len(*batch.UncertainIDs) != 0 || *batch.DroppedCount != 1 {
		t.Fatalf("unexpected filtered batch outcome: matched=%v uncertain=%v dropped=%d",
			batch.Matched.Keys(), *batch.UncertainIDs, *batch.DroppedCount)
	}
	if batch.Meta.EscalatedCount != 1 || batch.Usage.TotalTokens != 40 {
		t.Fatalf("unexpected batch meta/usage: meta=%+v usage=%+v", batch.Meta, batch.Usage)
	}
	k3, _ := batch.Matched.Get("k3")
	ans3, _ := k3.Answers.Get("ok")
	if ans3.EscalatedFrom != "fast" {
		t.Fatalf("expected escalated_from=fast on k3, got %+v", ans3)
	}

	// Confident audio batch on omni with escalate_to=accurate must NOT emit escalation_skipped warning.
	wavRoot := t.TempDir()
	wavPath := filepath.Join(wavRoot, "clip.wav")
	if err := os.WriteFile(wavPath, []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x80>\x00\x00\x00}\x00\x00\x02\x00\x10\x00data\x00\x00\x00\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	omniCfg := config.Default()
	omniCfg.BaseURL = srv.URL
	omniCfg.Wire = "systemone"
	omniCfg.MinConfidence = 0.70
	omniCfg.MediaRoots = []string{wavRoot}
	omniCfg.Tiers["omni"] = config.TierConfig{Model: "clef-omni", EscalateTo: "accurate"}
	omniCfg.Tiers["accurate"] = config.TierConfig{Model: "clef-27b"}
	omniSvc := NewService(omniCfg)

	avItems := wire.NewOrderedMap[any]()
	avItems.Set("k1", "keep_me")
	avItems.Set("k2", "drop_me")
	_, avBatch, err := omniSvc.Decide(context.Background(), DecideRequest{
		Items:     avItems,
		Media:     []media.Input{{Path: "clip.wav"}},
		Questions: qs,
		Filter:    "all",
	})
	if err != nil {
		t.Fatalf("confident audio batch failed: %v", err)
	}
	if len(avBatch.Meta.Warnings) > 0 {
		t.Fatalf("did not expect escalation_skipped warning on confident audio batch, got %v", avBatch.Meta.Warnings)
	}

	// Exact 0.5 noul tie under min_confidence=0 escalates when escalate=true.
	tieItems := wire.NewOrderedMap[any]()
	tieItems.Set("t1", "tie")
	tieSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		p := 0.5
		if req.Model == "clef-27b" {
			p = 0.90
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"answers": map[string]any{"ok": map[string]any{"type": "noul", "noul": p}},
			"usage":   map[string]int64{"input_tokens": 5, "output_tokens": 0},
		})
	}))
	defer tieSrv.Close()

	tieCfg := config.Default()
	tieCfg.BaseURL = tieSrv.URL
	tieCfg.Wire = "systemone"
	tieCfg.MinConfidence = 0
	tieCfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	tieCfg.Tiers["accurate"] = config.TierConfig{Model: "clef-27b"}
	tieSvc := NewService(tieCfg)
	escYes := true
	_, tieBatch, err := tieSvc.Decide(context.Background(), DecideRequest{
		Items:     tieItems,
		Questions: qs,
		Filter:    "all",
		Escalate:  &escYes,
	})
	if err != nil {
		t.Fatalf("tie escalation failed: %v", err)
	}
	if tieBatch.Matched.Len() != 1 || tieBatch.Meta.EscalatedCount != 1 {
		t.Fatalf("expected 0.5 tie to escalate and match, matched=%d esc=%d", tieBatch.Matched.Len(), tieBatch.Meta.EscalatedCount)
	}

	if _, _, err := tieSvc.Decide(context.Background(), DecideRequest{
		State:     "x",
		HasState:  true,
		Questions: qs,
		Model:     "accurate",
		Escalate:  &escYes,
	}); err == nil || err.Error() != "escalate=true requires tiers.accurate.escalate_to" {
		t.Fatalf("unexpected error on accurate tier with escalate=true: %v", err)
	}
}
