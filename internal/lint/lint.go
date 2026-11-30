package lint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/decide"
	"github.com/roundhouse-is/what-if/internal/wire"
)

// Severity identifies the diagnostic level of a question lint finding.
type Severity string

const (
	SeverityError Severity = "error"
	SeverityWarn  Severity = "warn"
	SeverityInfo  Severity = "info"
)

// Finding describes one structural or semantic issue detected in a question set.
type Finding struct {
	RuleID     string   `json:"rule_id"`
	Severity   Severity `json:"severity"`
	QuestionID string   `json:"question_id,omitempty"`
	Message    string   `json:"message"`
	Suggestion string   `json:"suggestion,omitempty"`
	Source     string   `json:"source"`
	Confidence *float64 `json:"confidence,omitempty"`
}

// Report aggregates all static and semantic findings for a question set.
type Report struct {
	OK        bool      `json:"ok"`
	Strict    bool      `json:"strict"`
	Semantic  bool      `json:"semantic"`
	Questions int       `json:"questions"`
	Errors    int       `json:"errors"`
	Warnings  int       `json:"warnings"`
	Infos     int       `json:"infos"`
	Findings  []Finding `json:"findings"`
}

var (
	reNegationPolarity = regexp.MustCompile(`(?i)(\bnot\b|\bnever\b|\bwithout\b|\black(?:s|ing)?\b|n't\b|\bcannot\b)`)
	reDeterministic    = regexp.MustCompile(`(?i)(\bhow many\b|\bcount\b|\bsum\b|\bregex\b|\bvalid json\b|\bgreater than\b|\bless than\b|\bequal to\b)`)
	reLeadingFraming   = regexp.MustCompile(`(?i)(^(?:confirm|verify|ensure)\s+that\b|\bobviously\b|\bclearly\b|\bisn't it\b)`)
)

var booleanPairs = [][2]string{
	{"yes", "no"},
	{"true", "false"},
	{"pass", "fail"},
	{"allow", "block"},
	{"enable", "disable"},
}

var escapeOptions = map[string]struct{}{
	"other":             {},
	"unknown":           {},
	"none":              {},
	"unclear":           {},
	"abstain":           {},
	"n_a":               {},
	"na":                {},
	"n/a":               {},
	"not_applicable":    {},
	"none_of_the_above": {},
}

var gateTokens = map[string]struct{}{
	"allow":   {},
	"safe":    {},
	"approve": {},
	"merge":   {},
	"deploy":  {},
	"delete":  {},
}

// LintStatic evaluates zero-network Q001-Q008 question design checks deterministically.
func LintStatic(cfg config.Config, qs *wire.OrderedMap[wire.Question], effectiveMinConf float64) []Finding {
	findings := make([]Finding, 0)
	if qs == nil || qs.Len() == 0 {
		findings = append(findings, Finding{
			RuleID:     "Q001",
			Severity:   SeverityError,
			Message:    "questions must contain at least 1 entry",
			Suggestion: "define one or more noul, choice, score, or span questions",
			Source:     "static",
		})
		return findings
	}
	if qs.Len() > decide.MaxQuestions {
		findings = append(findings, Finding{
			RuleID:     "Q001",
			Severity:   SeverityError,
			Message:    fmt.Sprintf("too many questions (%d > %d)", qs.Len(), decide.MaxQuestions),
			Suggestion: fmt.Sprintf("reduce question count to <= %d", decide.MaxQuestions),
			Source:     "static",
		})
	}

	q001ByID := make(map[string]bool, qs.Len())
	for _, entry := range qs.Entries {
		id := entry.Key
		q := entry.Value
		qErrs := checkQ001Question(cfg, id, q)
		if len(qErrs) > 0 {
			q001ByID[id] = true
			findings = append(findings, qErrs...)
		}

		instr := flattenInstructions(q.Instructions)
		if qErrs == nil && q.Type == "choice" {
			if hasBooleanPair(q.ChoiceCriteria) {
				findings = append(findings, Finding{
					RuleID:     "Q002",
					Severity:   SeverityWarn,
					QuestionID: id,
					Message:    "2-option choice uses a boolean pair",
					Suggestion: "replace this binary choice with type=\"noul\" for cleaner calibration",
					Source:     "static",
				})
			}
			if !hasEscapeOption(q.ChoiceCriteria) {
				findings = append(findings, Finding{
					RuleID:     "Q003",
					Severity:   SeverityWarn,
					QuestionID: id,
					Message:    "choice question has no explicit escape option",
					Suggestion: "include an \"other\", \"unknown\", or \"none\" option to avoid forced probabilities",
					Source:     "static",
				})
			}
			if hasBlankChoiceDescription(q.ChoiceCriteria) {
				findings = append(findings, Finding{
					RuleID:     "Q004",
					Severity:   SeverityWarn,
					QuestionID: id,
					Message:    "choice criteria includes nil or blank option descriptions",
					Suggestion: "write contrastive descriptions for every choice option",
					Source:     "static",
				})
			}
		}

		if qErrs == nil && q.Type == "score" {
			if issue := checkScoreLabels(q.ScoreCriteria); issue != "" {
				findings = append(findings, Finding{
					RuleID:     "Q004",
					Severity:   SeverityWarn,
					QuestionID: id,
					Message:    issue,
					Suggestion: "use distinct non-empty ordered score level labels",
					Source:     "static",
				})
			}
		}

		if q.Type == "noul" && reNegationPolarity.MatchString(instr) {
			findings = append(findings, Finding{
				RuleID:     "Q005",
				Severity:   SeverityWarn,
				QuestionID: id,
				Message:    "noul instructions use negative polarity framing",
				Suggestion: "rephrase as a positive assertion to stabilize probability polarity",
				Source:     "static",
			})
		}

		if reDeterministic.MatchString(instr) {
			findings = append(findings, Finding{
				RuleID:     "Q006",
				Severity:   SeverityWarn,
				QuestionID: id,
				Message:    "instructions appear to ask for deterministic counting, arithmetic, or regex logic",
				Suggestion: "compute deterministic checks in code and ask the model only for semantic judgment",
				Source:     "static",
			})
		}

		if reLeadingFraming.MatchString(strings.TrimSpace(instr)) {
			findings = append(findings, Finding{
				RuleID:     "Q007",
				Severity:   SeverityWarn,
				QuestionID: id,
				Message:    "instructions contain leading or editorialized framing",
				Suggestion: "use neutral question phrasing without presupposing the answer",
				Source:     "static",
			})
		}

		qMinConf := effectiveMinConf
		if q.MinConfidence != nil {
			qMinConf = *q.MinConfidence
		}
		if isGateLikeID(id) && qMinConf <= 0 {
			findings = append(findings, Finding{
				RuleID:     "Q008",
				Severity:   SeverityInfo,
				QuestionID: id,
				Message:    "gate-like question has no min_confidence floor configured",
				Suggestion: "set question min_confidence (or tier min_confidence) above 0 to abstain when uncertain",
				Source:     "static",
			})
		}
	}

	if len(q001ByID) == 0 && qs.Len() <= decide.MaxQuestions {
		if err := decide.ValidateQuestions(cfg, qs); err != nil {
			findings = append(findings, Finding{
				RuleID:   "Q001",
				Severity: SeverityError,
				Message:  err.Error(),
				Source:   "static",
			})
		}
	}

	return findings
}

func checkQ001Question(cfg config.Config, id string, q wire.Question) []Finding {
	var out []Finding
	addErr := func(msg, sug string) {
		out = append(out, Finding{
			RuleID:     "Q001",
			Severity:   SeverityError,
			QuestionID: id,
			Message:    msg,
			Suggestion: sug,
			Source:     "static",
		})
	}
	if strings.TrimSpace(id) == "" {
		addErr("question id must not be empty", "provide a non-empty snake_case question identifier")
	}
	if strings.TrimSpace(flattenInstructions(q.Instructions)) == "" {
		addErr(fmt.Sprintf("question %q instructions must not be empty", id), "provide concise decision instructions")
	}
	if q.MinConfidence != nil && (*q.MinConfidence < 0 || *q.MinConfidence > 1) {
		addErr(fmt.Sprintf("question %q min_confidence must be in [0, 1], got %g", id, *q.MinConfidence), "set min_confidence in [0, 1]")
	}

	switch q.Type {
	case "noul":
	case "choice":
		n := q.ChoiceCriteria.Len()
		if n < decide.MinChoices || n > decide.MaxChoices {
			addErr(
				fmt.Sprintf("choice question %q must have %d to %d options, got %d", id, decide.MinChoices, decide.MaxChoices, n),
				"define 2..255 criteria options",
			)
		}
	case "score":
		n := len(q.ScoreCriteria)
		if n < decide.MinLevels || n > decide.MaxLevels {
			addErr(
				fmt.Sprintf("score question %q must have %d to %d levels, got %d", id, decide.MinLevels, decide.MaxLevels, n),
				"define 2..10 ordered level labels",
			)
		}
	case "span":
		if !cfg.EnableSpans {
			addErr(
				fmt.Sprintf("span question %q is disabled; set enable_spans = true or pass --span", id),
				"enable spans via config or pass span questions with --span",
			)
		}
		n := q.SpanCriteria.Len()
		if n < 1 || n > decide.MaxChoices {
			addErr(
				fmt.Sprintf("span question %q must have 1 to %d labels, got %d", id, decide.MaxChoices, n),
				"define 1..255 span labels",
			)
		}
	default:
		addErr(fmt.Sprintf("question %q has unsupported type %q", id, q.Type), "use noul, choice, score, or span")
	}
	return out
}

func flattenInstructions(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func hasBooleanPair(crit *wire.OrderedMap[any]) bool {
	if crit == nil || crit.Len() != 2 {
		return false
	}
	k0 := strings.ToLower(strings.TrimSpace(crit.Entries[0].Key))
	k1 := strings.ToLower(strings.TrimSpace(crit.Entries[1].Key))
	for _, pair := range booleanPairs {
		if (k0 == pair[0] && k1 == pair[1]) || (k0 == pair[1] && k1 == pair[0]) {
			return true
		}
	}
	return false
}

func hasEscapeOption(crit *wire.OrderedMap[any]) bool {
	if crit == nil {
		return false
	}
	for _, e := range crit.Entries {
		k := strings.ToLower(strings.TrimSpace(e.Key))
		if _, ok := escapeOptions[k]; ok {
			return true
		}
	}
	return false
}

func hasBlankChoiceDescription(crit *wire.OrderedMap[any]) bool {
	if crit == nil {
		return false
	}
	for _, e := range crit.Entries {
		if e.Value == nil {
			return true
		}
		if s, ok := e.Value.(string); ok && strings.TrimSpace(s) == "" {
			return true
		}
	}
	return false
}

func checkScoreLabels(levels []string) string {
	for i, lbl := range levels {
		trimmed := strings.TrimSpace(lbl)
		if trimmed == "" {
			return fmt.Sprintf("score level[%d] has blank label", i)
		}
		if i > 0 && strings.EqualFold(strings.TrimSpace(levels[i-1]), trimmed) {
			return fmt.Sprintf("score repeats adjacent label %q", trimmed)
		}
	}
	return ""
}

func isGateLikeID(id string) bool {
	for _, tok := range splitIDTokens(id) {
		if _, ok := gateTokens[tok]; ok {
			return true
		}
	}
	return false
}

func splitIDTokens(id string) []string {
	var tokens []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			tokens = append(tokens, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	runes := []rune(id)
	for i, r := range runes {
		if r == '_' || r == '-' || r == '.' || unicode.IsSpace(r) {
			flush()
			continue
		}
		if i > 0 && unicode.IsUpper(r) && (unicode.IsLower(runes[i-1]) || (i+1 < len(runes) && unicode.IsLower(runes[i+1]))) {
			flush()
		}
		cur = append(cur, r)
	}
	flush()
	return tokens
}

// LintSemantic evaluates each question schema through the model sensor to flag
// compound (S001), overlapping (S002), or unobservable/subjective (S003) questions.
func LintSemantic(ctx context.Context, svc *decide.Service, qs *wire.OrderedMap[wire.Question], model string, minConf *float64, escalate *bool) ([]Finding, error) {
	if svc == nil {
		return nil, errors.New("decide service is nil")
	}
	if qs == nil || qs.Len() == 0 {
		return nil, nil
	}

	n := qs.Len()
	perQuestion := make([][]Finding, n)
	errs := make([]error, n)

	maxPar := min(svc.Cfg.MaxParallel, n)
	if maxPar < 1 {
		maxPar = 1
	}
	sem := make(chan struct{}, maxPar)
	var wg sync.WaitGroup

	for i, entry := range qs.Entries {
		wg.Add(1)
		go func(idx int, id string, q wire.Question) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				errs[idx] = ctx.Err()
				return
			}

			findings, err := lintSemanticOne(ctx, svc, id, q, model, minConf, escalate)
			if err != nil {
				errs[idx] = err
				return
			}
			perQuestion[idx] = findings
		}(i, entry.Key, entry.Value)
	}
	wg.Wait()

	var out []Finding
	for i := range n {
		if errs[i] != nil {
			return nil, errs[i]
		}
		out = append(out, perQuestion[i]...)
	}
	return out, nil
}

func lintSemanticOne(ctx context.Context, svc *decide.Service, id string, q wire.Question, model string, minConf *float64, escalate *bool) ([]Finding, error) {
	checkQs := wire.NewOrderedMap[wire.Question]()
	checkQs.Set("double_barreled", wire.Question{
		Type:         "noul",
		Instructions: "Does this question ask two or more distinct properties or compound conditions at once?",
	})
	if q.Type == "choice" {
		checkQs.Set("overlapping_choices", wire.Question{
			Type:         "noul",
			Instructions: "Do two or more choice criteria options overlap or fail to be mutually exclusive?",
		})
	}
	checkQs.Set("unobservable_subjective", wire.Question{
		Type:         "noul",
		Instructions: "Does this question depend on unobservable intent, subjective taste, or information absent from a concrete input state?",
	})

	state := map[string]any{
		"id":           id,
		"type":         q.Type,
		"instructions": q.Instructions,
	}
	switch q.Type {
	case "noul":
		if q.NoulCriteria != nil {
			state["criteria"] = q.NoulCriteria
		}
	case "choice":
		state["criteria"] = q.ChoiceCriteria
	case "score":
		state["criteria"] = q.ScoreCriteria
	case "span":
		state["criteria"] = q.SpanCriteria
	}

	res, _, err := svc.Decide(ctx, decide.DecideRequest{
		State:         state,
		HasState:      true,
		Questions:     checkQs,
		Model:         model,
		MinConfidence: minConf,
		Escalate:      escalate,
	})
	if err != nil {
		return nil, fmt.Errorf("semantic lint question %q: %w", id, err)
	}

	type checkMeta struct {
		key  string
		rule string
		msg  string
		sug  string
	}
	checks := []checkMeta{
		{
			key:  "double_barreled",
			rule: "S001",
			msg:  "question appears double-barreled (combines distinct properties)",
			sug:  "split compound checks into separate atomic noul questions",
		},
		{
			key:  "overlapping_choices",
			rule: "S002",
			msg:  "choice options appear to overlap rather than remain mutually exclusive",
			sug:  "tighten contrastive choice descriptions so boundaries do not overlap",
		},
		{
			key:  "unobservable_subjective",
			rule: "S003",
			msg:  "question relies on unobservable intent or subjective framing",
			sug:  "anchor the question to observable evidence in state or media",
		},
	}

	var out []Finding
	for _, chk := range checks {
		ans, ok := res.Answers.Get(chk.key)
		if !ok || ans.Refused || ans.Uncertain || ans.Noul == nil || *ans.Noul <= 0.5 {
			continue
		}
		var confPtr *float64
		if ans.Confidence != nil {
			v := *ans.Confidence
			confPtr = &v
		}
		out = append(out, Finding{
			RuleID:     chk.rule,
			Severity:   SeverityWarn,
			QuestionID: id,
			Message:    chk.msg,
			Suggestion: chk.sug,
			Source:     "semantic",
			Confidence: confPtr,
		})
	}
	return out, nil
}

// BuildReport summarizes findings into pass/fail gate counts.
// Errors always fail; warnings fail only when strict is true; infos never fail.
func BuildReport(questionCount int, findings []Finding, strict, semantic bool) Report {
	if findings == nil {
		findings = []Finding{}
	}
	rep := Report{
		Strict:    strict,
		Semantic:  semantic,
		Questions: questionCount,
		Findings:  findings,
	}
	for _, f := range findings {
		switch f.Severity {
		case SeverityError:
			rep.Errors++
		case SeverityWarn:
			rep.Warnings++
		case SeverityInfo:
			rep.Infos++
		}
	}
	rep.OK = rep.Errors == 0 && (!strict || rep.Warnings == 0)
	return rep
}
