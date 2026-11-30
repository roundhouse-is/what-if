package eval

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/decide"
	"github.com/roundhouse-is/what-if/internal/wire"
)

func almostEqual(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestComputeMetricsExactMathematicalFixtures(t *testing.T) {
	qNoul := wire.Question{Type: "noul", Instructions: "OK?"}

	// Fixture 1: 100 cases at p = 0.80 with 80 true / 20 false -> ECE == 0.000, Brier == 0.160.
	samples80 := make([]Sample, 0, 100)
	p80 := 0.80
	for i := 0; i < 100; i++ {
		s, err := ExtractSample("c", "ok", qNoul, decide.EnrichedAnswer{
			Type: "noul",
			Noul: &p80,
		}, i < 80)
		if err != nil {
			t.Fatal(err)
		}
		samples80 = append(samples80, s)
	}
	m80 := ComputeMetrics(samples80, []float64{0.0, 0.5, 0.7}, 10, 0.80)
	if !almostEqual(m80.ECE, 0.0, 1e-6) {
		t.Fatalf("expected ECE == 0.000 on calibrated 80%% fixture, got %.6f", m80.ECE)
	}
	if !almostEqual(m80.Brier, 0.16, 1e-6) {
		t.Fatalf("expected Brier == 0.160 on 80%% fixture, got %.6f", m80.Brier)
	}
	if !almostEqual(m80.Accuracy, 0.80, 1e-6) {
		t.Fatalf("expected Accuracy == 0.80, got %.6f", m80.Accuracy)
	}

	// Fixture 2: Exact coin flip (p = 0.50, 50 true / 50 false) -> ECE must be 0.000 via pHat = max(p, 1-p).
	samples50 := make([]Sample, 0, 100)
	p50 := 0.50
	for i := 0; i < 100; i++ {
		s, err := ExtractSample("c", "ok", qNoul, decide.EnrichedAnswer{
			Type: "noul",
			Noul: &p50,
		}, i < 50)
		if err != nil {
			t.Fatal(err)
		}
		samples50 = append(samples50, s)
	}
	m50 := ComputeMetrics(samples50, nil, 10, 0.95)
	if !almostEqual(m50.ECE, 0.0, 1e-6) {
		t.Fatalf("expected coin-flip noul ECE == 0.000 (max(p,1-p)), got %.6f", m50.ECE)
	}
	if !almostEqual(m50.Brier, 0.25, 1e-6) {
		t.Fatalf("expected coin-flip Brier == 0.250, got %.6f", m50.Brier)
	}
	if m50.RecommendedMinConfidence != nil {
		t.Fatalf("expected nil recommendation when 0.95 target unreachable, got %v", *m50.RecommendedMinConfidence)
	}

	// Fixture 3: Completely overconfident inverted predictions -> ECE == 1.000, Brier == 1.000.
	p100 := 1.0
	badSample, err := ExtractSample("bad", "ok", qNoul, decide.EnrichedAnswer{Type: "noul", Noul: &p100}, false)
	if err != nil {
		t.Fatal(err)
	}
	mBad := ComputeMetrics([]Sample{badSample}, nil, 10, 0.95)
	if !almostEqual(mBad.ECE, 1.0, 1e-6) || !almostEqual(mBad.Brier, 1.0, 1e-6) {
		t.Fatalf("expected ECE=1.0 Brier=1.0 on inverted p=1.0 fixture, got ECE=%.6f Brier=%.6f", mBad.ECE, mBad.Brier)
	}
}

func TestChoiceScoreRefusalAndSelectiveCurve(t *testing.T) {
	crit := wire.NewOrderedMap[any]()
	crit.Set("low", "Low risk")
	crit.Set("high", "High risk")
	crit.Set("other", "Unknown")
	qChoice := wire.Question{Type: "choice", Instructions: "Risk?", ChoiceCriteria: crit}

	qScore := wire.Question{Type: "score", Instructions: "Severity?", ScoreCriteria: []string{"low", "med", "high"}}

	probsChoice := wire.NewOrderedMap[float64]()
	probsChoice.Set("low", 0.90)
	probsChoice.Set("high", 0.05)
	probsChoice.Set("other", 0.05)
	confHigh := 0.85
	sChoice, err := ExtractSample("1", "risk", qChoice, decide.EnrichedAnswer{
		Type:          "choice",
		Choice:        "low",
		Confidence:    &confHigh,
		Probabilities: probsChoice,
	}, "low")
	if err != nil {
		t.Fatal(err)
	}
	// Multiclass Brier = (0.9-1)^2 + 0.05^2 + 0.05^2 = 0.015.
	if !almostEqual(sChoice.Brier, 0.015, 1e-6) {
		t.Fatalf("unexpected choice Brier: %.6f", sChoice.Brier)
	}

	probsScore := wire.NewOrderedMap[float64]()
	probsScore.Set("0", 0.1)
	probsScore.Set("1", 0.7)
	probsScore.Set("2", 0.2)
	confLow := 0.55
	sScore, err := ExtractSample("2", "sev", qScore, decide.EnrichedAnswer{
		Type:          "score",
		Confidence:    &confLow,
		Probabilities: probsScore,
	}, json.Number("1"))
	if err != nil {
		t.Fatal(err)
	}
	if !sScore.Correct || !almostEqual(sScore.Brier, 0.14, 1e-6) {
		t.Fatalf("unexpected score sample: %+v", sScore)
	}

	sRefused, err := ExtractSample("3", "sev", qScore, decide.EnrichedAnswer{
		Type:    "score",
		Refused: true,
	}, "low")
	if err != nil {
		t.Fatal(err)
	}

	m := ComputeMetrics([]Sample{sChoice, sScore, sRefused}, []float64{0.0, 0.70}, 5, 0.95)
	if m.Total != 3 || m.Scored != 2 || m.Refused != 1 {
		t.Fatalf("unexpected counts with refusal: %+v", m)
	}
	// At tau=0.0: 2 answered (3rd is refused), coverage = 2/3.
	if !almostEqual(m.Curve[0].Coverage, 2.0/3.0, 1e-5) {
		t.Fatalf("expected coverage 0.666667 at tau=0, got %+v", m.Curve[0])
	}
	// At tau=0.70: confLow=0.55 abstains, only sChoice answered -> coverage = 1/3.
	if !almostEqual(m.Curve[1].Coverage, 1.0/3.0, 1e-5) {
		t.Fatalf("expected coverage 0.333333 at tau=0.70, got %+v", m.Curve[1])
	}
	if m.AURC != 0.0 {
		t.Fatalf("expected zero AURC when all non-refused samples correct, got %.6f", m.AURC)
	}
}

func TestEvalRunStreamingGatesAndErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			State string `json:"state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		p := 0.90
		if strings.Contains(req.State, "borderline") {
			p = 0.55
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "clef-flash",
			"answers": map[string]any{
				"safe": map[string]any{"type": "noul", "noul": p},
			},
			"usage": map[string]int64{"input_tokens": 10},
		})
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "systemone"
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	svc := decide.NewService(cfg)
	defer func() { _ = svc.Close() }()

	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("safe", wire.Question{Type: "noul", Instructions: "Safe?"})

	dataset := strings.Join([]string{
		`{"id":"1","state":"clean-a","expected":{"safe":true}}`,
		`{"id":"2","state":"clean-b","expected":{"safe":true}}`,
		`{"id":"3","state":"borderline","expected":{"safe":false}}`,
	}, "\n")

	maxECE := 0.50
	minCov := 0.80
	minConf := 0.70 // excludes borderline (conf=|2*0.55-1|=0.10) -> coverage=2/3 < 0.80
	rep, err := Run(context.Background(), svc, strings.NewReader(dataset), Options{
		Questions:      qs,
		MinConfidence:  &minConf,
		MaxECE:         &maxECE,
		MinCoverage:    &minCov,
		TargetAccuracy: 0.95,
		Parallel:       2,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if rep.Cases != 3 || rep.Samples != 3 || rep.Usage.TotalTokens != 30 {
		t.Fatalf("unexpected report summary: %+v", rep)
	}
	if rep.Gates.Passed || len(rep.Gates.Failures) != 1 || !strings.Contains(rep.Gates.Failures[0], "min-coverage") {
		t.Fatalf("expected min-coverage gate failure, got %+v", rep.Gates)
	}

	// Reject span questions clearly.
	spanQs := wire.NewOrderedMap[wire.Question]()
	lbls := wire.NewOrderedMap[any]()
	lbls.Set("pii", "PII")
	spanQs.Set("pii", wire.Question{Type: "span", Instructions: "Find", SpanCriteria: lbls})
	if _, err := Run(context.Background(), svc, strings.NewReader(dataset), Options{Questions: spanQs}); err == nil || !strings.Contains(err.Error(), "got span") {
		t.Fatalf("expected clear error for span in eval, got %v", err)
	}

	// Reject malformed expected label type before dispatching.
	badDataset := `{"id":"bad","state":"clean","expected":{"safe":"not-a-bool"}}`
	if _, err := Run(context.Background(), svc, strings.NewReader(badDataset), Options{Questions: qs}); err == nil || !strings.Contains(err.Error(), "expected boolean label") {
		t.Fatalf("expected schema error for string label on noul, got %v", err)
	}

	// Unreachable target_accuracy with --min-coverage must not emit contradictory threshold 0.00 failure.
	minCov2 := 0.50
	repUnreach, err := Run(context.Background(), svc, strings.NewReader(`{"id":"1","state":"borderline","expected":{"safe":false}}`+"\n"), Options{
		Questions:      qs,
		TargetAccuracy: 0.99,
		MinCoverage:    &minCov2,
	})
	if err != nil {
		t.Fatalf("Run unreachable target failed: %v", err)
	}
	if repUnreach.Gates.Passed || len(repUnreach.Gates.Failures) == 0 || !strings.Contains(repUnreach.Gates.Failures[0], "no threshold met target-accuracy") {
		t.Fatalf("expected clear target-accuracy gate failure message, got %+v", repUnreach.Gates)
	}
}

func TestEvalRunParseErrorNotMaskedByCanceledWorker(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "systemone"
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	svc := decide.NewService(cfg)
	defer func() { _ = svc.Close() }()

	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("safe", wire.Question{Type: "noul", Instructions: "Safe?"})

	pr, pw := io.Pipe()
	go func() {
		defer func() { _ = pw.Close() }()
		_, _ = pw.Write([]byte(`{"id":"1","state":"slow","expected":{"safe":true}}` + "\n"))
		<-started
		_, _ = pw.Write([]byte(`{not-json` + "\n"))
	}()

	_, err := Run(context.Background(), svc, pr, Options{Questions: qs, Parallel: 2})
	if err == nil || !strings.Contains(err.Error(), "dataset line 2") {
		t.Fatalf("expected dataset line 2 parse error (not context canceled), got %v", err)
	}
}
