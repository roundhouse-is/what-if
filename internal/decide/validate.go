package decide

import (
	"errors"
	"fmt"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/wire"
)

const (
	MaxQuestions = 400
	MinChoices   = 2
	MaxChoices   = 255
	MinLevels    = 2
	MaxLevels    = 10
)

// ValidateQuestions enforces System One / OpenAI schema invariants before egress.
func ValidateQuestions(cfg config.Config, qs *wire.OrderedMap[wire.Question]) error {
	if qs == nil || qs.Len() == 0 {
		return errors.New("questions must contain at least 1 entry")
	}
	if qs.Len() > MaxQuestions {
		return fmt.Errorf("too many questions (%d > %d)", qs.Len(), MaxQuestions)
	}

	for _, entry := range qs.Entries {
		id := entry.Key
		q := entry.Value
		if q.MinConfidence != nil && (*q.MinConfidence < 0 || *q.MinConfidence > 1) {
			return fmt.Errorf("question %q min_confidence must be in [0, 1], got %g", id, *q.MinConfidence)
		}
		switch q.Type {
		case "noul":
			// Bounds validated at Question unmarshal.
		case "choice":
			n := q.ChoiceCriteria.Len()
			if n < MinChoices || n > MaxChoices {
				return fmt.Errorf("choice question %q must have %d to %d options, got %d", id, MinChoices, MaxChoices, n)
			}
		case "score":
			n := len(q.ScoreCriteria)
			if n < MinLevels || n > MaxLevels {
				return fmt.Errorf("score question %q must have %d to %d levels, got %d", id, MinLevels, MaxLevels, n)
			}
		case "span":
			if !cfg.EnableSpans {
				return fmt.Errorf("span question %q is disabled; set enable_spans = true or WHAT_IF_ENABLE_SPANS=true", id)
			}
			n := q.SpanCriteria.Len()
			if n < 1 || n > MaxChoices {
				return fmt.Errorf("span question %q must have 1 to %d labels, got %d", id, MaxChoices, n)
			}
		default:
			return fmt.Errorf("question %q has unsupported type %q", id, q.Type)
		}
	}
	return nil
}
