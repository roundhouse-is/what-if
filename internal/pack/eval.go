package pack

// AnswerView exposes normalized answer attributes for expression evaluation
// without coupling internal/pack to internal/decide.
type AnswerView struct {
	Type       string
	Noul       *float64
	Choice     string
	Score      *float64
	Confidence *float64
	Top2Margin *float64
	Uncertain  bool
	Refused    bool
	Skipped    bool
}

// ApplyWhenMask walks p.TopoOrder and marks questions whose when predicate
// evaluates to TriFalse or TriUnknown as skipped (clearing Uncertain).
// Returns map[qid]reason for each masked question.
func ApplyWhenMask(p *Pack, answers map[string]AnswerView) map[string]string {
	masked := make(map[string]string)
	if p == nil || p.Questions == nil || answers == nil {
		return masked
	}
	for _, id := range p.TopoOrder {
		pq, ok := p.Questions.Get(id)
		if !ok || pq.whenAST == nil {
			continue
		}
		res := pq.whenAST.Eval(answers)
		if res == TriTrue {
			continue
		}
		reason := "when_false:" + pq.When
		if res == TriUnknown {
			reason = "when_uncertain:" + pq.When
		}
		masked[id] = reason
		answers[id] = AnswerView{
			Type:    pq.Question.Type,
			Skipped: true,
		}
	}
	return masked
}

// NeedsStage2 reports whether at least one stage-2 question's when gate holds True
// against stage-1 answers (or omits a when condition).
func NeedsStage2(p *Pack, stage1Answers map[string]AnswerView) bool {
	if p == nil || p.Questions == nil {
		return false
	}
	for _, entry := range p.Questions.Entries {
		if entry.Value.EffectiveStage() != 2 {
			continue
		}
		if entry.Value.whenAST == nil || entry.Value.whenAST.Eval(stage1Answers) == TriTrue {
			return true
		}
	}
	return false
}

// EvaluatePassIf evaluates p.PassIf against masked answers, returning "pass",
// "fail", "uncertain", or "" when the pack defines no pass_if predicate.
func EvaluatePassIf(p *Pack, answers map[string]AnswerView) string {
	if p == nil || p.passAST == nil {
		return ""
	}
	switch p.passAST.Eval(answers) {
	case TriTrue:
		return "pass"
	case TriFalse:
		return "fail"
	default:
		return "uncertain"
	}
}
