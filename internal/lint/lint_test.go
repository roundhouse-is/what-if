package lint

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/decide"
	"github.com/roundhouse-is/what-if/internal/wire"
)

func cleanChoiceCriteria() *wire.OrderedMap[any] {
	c := wire.NewOrderedMap[any]()
	c.Set("cli", "Affects command-line flags or formatting")
	c.Set("api", "Affects exported library or MCP API")
	c.Set("other", "None of the listed surfaces or unclear")
	return c
}

func makeCleanQuestions() *wire.OrderedMap[wire.Question] {
	minGate := 0.85
	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("safe_merge", wire.Question{
		Type:          "noul",
		Instructions:  "Are all public API contracts preserved?",
		MinConfidence: &minGate,
	})
	qs.Set("surface", wire.Question{
		Type:           "choice",
		Instructions:   "Which surface is modified?",
		ChoiceCriteria: cleanChoiceCriteria(),
	})
	qs.Set("severity", wire.Question{
		Type:          "score",
		Instructions:  "Rate operational severity.",
		ScoreCriteria: []string{"low", "medium", "high"},
	})
	return qs
}

func findRule(findings []Finding, ruleID string) (Finding, bool) {
	for _, f := range findings {
		if f.RuleID == ruleID {
			return f, true
		}
	}
	return Finding{}, false
}

func TestLintStaticMutations(t *testing.T) {
	cfg := config.Default()

	// Baseline clean rubric yields zero findings.
	clean := makeCleanQuestions()
	if got := LintStatic(cfg, clean, 0); len(got) != 0 {
		t.Fatalf("expected 0 findings for clean rubric, got %+v", got)
	}

	// Q001: empty question set and single-option choice.
	if f := LintStatic(cfg, wire.NewOrderedMap[wire.Question](), 0); len(f) == 0 || f[0].RuleID != "Q001" || f[0].Severity != SeverityError {
		t.Fatalf("expected Q001 error on empty questions, got %+v", f)
	}
	q001Set := makeCleanQuestions()
	oneOpt := wire.NewOrderedMap[any]()
	oneOpt.Set("only", "Sole choice")
	q001Set.Set("surface", wire.Question{Type: "choice", Instructions: "Pick", ChoiceCriteria: oneOpt})
	if f, ok := findRule(LintStatic(cfg, q001Set, 0), "Q001"); !ok || f.Severity != SeverityError {
		t.Fatalf("expected Q001 error on 1-option choice, got (%+v, %v)", f, ok)
	}

	// Q002: boolean pair in choice.
	q002Set := makeCleanQuestions()
	yn := wire.NewOrderedMap[any]()
	yn.Set("Yes", "Approved")
	yn.Set("No", "Rejected")
	q002Set.Set("surface", wire.Question{Type: "choice", Instructions: "Select", ChoiceCriteria: yn})
	if f, ok := findRule(LintStatic(cfg, q002Set, 0), "Q002"); !ok || f.Severity != SeverityWarn {
		t.Fatalf("expected Q002 warn on yes/no choice, got (%+v, %v)", f, ok)
	}

	// Q003: choice missing escape option.
	q003Set := makeCleanQuestions()
	noEscape := wire.NewOrderedMap[any]()
	noEscape.Set("cli", "CLI")
	noEscape.Set("api", "API")
	noEscape.Set("docs", "Docs")
	q003Set.Set("surface", wire.Question{Type: "choice", Instructions: "Surface?", ChoiceCriteria: noEscape})
	if f, ok := findRule(LintStatic(cfg, q003Set, 0), "Q003"); !ok || f.Severity != SeverityWarn {
		t.Fatalf("expected Q003 warn without escape option, got (%+v, %v)", f, ok)
	}

	// Q004 (choice): blank/nil choice description.
	q004ChoiceSet := makeCleanQuestions()
	blankDesc := cleanChoiceCriteria()
	blankDesc.Set("api", nil)
	q004ChoiceSet.Set("surface", wire.Question{Type: "choice", Instructions: "Surface?", ChoiceCriteria: blankDesc})
	if f, ok := findRule(LintStatic(cfg, q004ChoiceSet, 0), "Q004"); !ok || f.Severity != SeverityWarn {
		t.Fatalf("expected Q004 warn on nil choice description, got (%+v, %v)", f, ok)
	}

	// Q004 (score): repeated adjacent labels.
	q004ScoreSet := makeCleanQuestions()
	q004ScoreSet.Set("severity", wire.Question{
		Type:          "score",
		Instructions:  "Rate severity.",
		ScoreCriteria: []string{"low", "Low", "high"},
	})
	if f, ok := findRule(LintStatic(cfg, q004ScoreSet, 0), "Q004"); !ok || f.Severity != SeverityWarn {
		t.Fatalf("expected Q004 warn on repeated adjacent score label, got (%+v, %v)", f, ok)
	}

	// Q005: negation polarity in noul.
	q005Set := makeCleanQuestions()
	q005Set.Set("safe_merge", wire.Question{
		Type:          "noul",
		Instructions:  "Does this patch not introduce regressions?",
		MinConfidence: clean.Entries[0].Value.MinConfidence,
	})
	if f, ok := findRule(LintStatic(cfg, q005Set, 0), "Q005"); !ok || f.Severity != SeverityWarn {
		t.Fatalf("expected Q005 warn on negated noul question, got (%+v, %v)", f, ok)
	}

	// Q006: deterministic/arithmetic/regex instructions.
	q006Set := makeCleanQuestions()
	q006Set.Set("safe_merge", wire.Question{
		Type:          "noul",
		Instructions:  "How many exported functions exceed threshold?",
		MinConfidence: clean.Entries[0].Value.MinConfidence,
	})
	if f, ok := findRule(LintStatic(cfg, q006Set, 0), "Q006"); !ok || f.Severity != SeverityWarn {
		t.Fatalf("expected Q006 warn on deterministic counting prompt, got (%+v, %v)", f, ok)
	}

	// Q007: leading framing.
	q007Set := makeCleanQuestions()
	q007Set.Set("safe_merge", wire.Question{
		Type:          "noul",
		Instructions:  "Verify that this release is production ready.",
		MinConfidence: clean.Entries[0].Value.MinConfidence,
	})
	if f, ok := findRule(LintStatic(cfg, q007Set, 0), "Q007"); !ok || f.Severity != SeverityWarn {
		t.Fatalf("expected Q007 warn on leading framing, got (%+v, %v)", f, ok)
	}

	// Q008: gate-like ID without question or tier min_confidence.
	q008Set := makeCleanQuestions()
	q008Set.Set("approveDeploy", wire.Question{
		Type:         "noul",
		Instructions: "Does evidence satisfy deploy criteria?",
	})
	if f, ok := findRule(LintStatic(cfg, q008Set, 0), "Q008"); !ok || f.Severity != SeverityInfo {
		t.Fatalf("expected Q008 info on unguarded gate question, got (%+v, %v)", f, ok)
	}
	// Tier floor > 0 suppresses Q008 info unless the question explicitly sets min_confidence = 0.
	if _, ok := findRule(LintStatic(cfg, q008Set, 0.70), "Q008"); ok {
		t.Fatal("expected Q008 not to fire when effective min_confidence > 0")
	}
	zeroMin := 0.0
	q008Set.Set("approveDeploy", wire.Question{
		Type:          "noul",
		Instructions:  "Does evidence satisfy deploy criteria?",
		MinConfidence: &zeroMin,
	})
	if f, ok := findRule(LintStatic(cfg, q008Set, 0.70), "Q008"); !ok || f.Severity != SeverityInfo {
		t.Fatalf("expected Q008 info when question overrides tier floor with min_confidence=0, got (%+v, %v)", f, ok)
	}

	// BuildReport strict behavior: warn fails under strict=true, info still passes under strict=true.
	repInfo := BuildReport(1, []Finding{{RuleID: "Q008", Severity: SeverityInfo}}, true, false)
	if !repInfo.OK || repInfo.Infos != 1 {
		t.Fatalf("expected strict=true with only info finding to pass, got %+v", repInfo)
	}
	repWarnNonStrict := BuildReport(1, []Finding{{RuleID: "Q005", Severity: SeverityWarn}}, false, false)
	if !repWarnNonStrict.OK {
		t.Fatalf("expected warn with strict=false to pass, got %+v", repWarnNonStrict)
	}
	repWarnStrict := BuildReport(1, []Finding{{RuleID: "Q005", Severity: SeverityWarn}}, true, false)
	if repWarnStrict.OK || repWarnStrict.Warnings != 1 {
		t.Fatalf("expected warn with strict=true to fail, got %+v", repWarnStrict)
	}
}

func TestLintSemanticThresholdAndChoiceCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			State struct {
				ID string `json:"id"`
			} `json:"state"`
			Questions map[string]any `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)

		ans := map[string]any{
			"double_barreled":         map[string]any{"type": "noul", "noul": 0.90},
			"unobservable_subjective": map[string]any{"type": "noul", "noul": 0.54}, // borderline (conf=0.08 < 0.70 -> uncertain!)
		}
		if _, hasOverlap := req.Questions["overlapping_choices"]; hasOverlap {
			ans["overlapping_choices"] = map[string]any{"type": "noul", "noul": 0.88}
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "clef-flash",
			"answers": ans,
			"usage":   map[string]int64{"input_tokens": 12},
		})
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "systemone"
	cfg.MinConfidence = 0.70
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	svc := decide.NewService(cfg)
	defer func() { _ = svc.Close() }()

	findings, err := LintSemantic(context.Background(), svc, makeCleanQuestions(), "", nil, nil)
	if err != nil {
		t.Fatalf("LintSemantic failed: %v", err)
	}
	// Expect S001 for all 3 questions, S002 only for choice question ("surface"), and NO S003 (conf 0.08 < 0.70 uncertain!).
	var s001Count, s002Count, s003Count int
	for _, f := range findings {
		if f.Source != "semantic" {
			t.Fatalf("expected source=semantic, got %+v", f)
		}
		switch f.RuleID {
		case "S001":
			s001Count++
		case "S002":
			s002Count++
			if f.QuestionID != "surface" {
				t.Fatalf("S002 should only target choice question, got %q", f.QuestionID)
			}
		case "S003":
			s003Count++
		}
	}
	if s001Count != 3 || s002Count != 1 || s003Count != 0 {
		t.Fatalf("unexpected semantic rule counts S001=%d S002=%d S003=%d (%+v)", s001Count, s002Count, s003Count, findings)
	}

	// Exact 0.5 coin-flip must NOT fire S001-S003 even when min_confidence == 0.
	coinQs := wire.NewOrderedMap[wire.Question]()
	coinQs.Set("one", wire.Question{Type: "noul", Instructions: "One property?"})
	coinSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "clef-flash",
			"answers": map[string]any{
				"double_barreled":         map[string]any{"type": "noul", "noul": 0.5},
				"unobservable_subjective": map[string]any{"type": "noul", "noul": 0.5},
			},
		})
	}))
	defer coinSrv.Close()
	coinCfg := config.Default()
	coinCfg.BaseURL = coinSrv.URL
	coinCfg.Wire = "systemone"
	coinCfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	coinSvc := decide.NewService(coinCfg)
	defer func() { _ = coinSvc.Close() }()
	if coinFindings, err := LintSemantic(context.Background(), coinSvc, coinQs, "", nil, nil); err != nil || len(coinFindings) != 0 {
		t.Fatalf("expected 0 findings on exact 0.5 tie, got err=%v findings=%+v", err, coinFindings)
	}
}
