package decide

import (
	"math"
	"sort"

	"github.com/roundhouse-is/what-if/internal/wire"
)

// EnrichedAnswer augments a wire Answer with margin, derived confidence, and abstention flags.
type EnrichedAnswer struct {
	Type           string                    `json:"type"`
	Noul           *float64                  `json:"noul,omitempty"`
	Choice         string                    `json:"choice,omitempty"`
	Score          *float64                  `json:"score,omitempty"`
	Confidence     *float64                  `json:"confidence,omitempty"`
	Top2Margin     *float64                  `json:"top2_margin,omitempty"`
	Disagreement   *float64                  `json:"disagreement,omitempty"`
	AgreementRatio *float64                  `json:"agreement_ratio,omitempty"`
	Uncertain      bool                      `json:"uncertain"`
	Skipped        bool                      `json:"skipped,omitempty"`
	SkippedReason  string                    `json:"skipped_reason,omitempty"`
	EscalatedFrom  string                    `json:"escalated_from,omitempty"`
	Legend         *wire.OrderedMap[string]  `json:"legend,omitempty"`
	Probabilities  *wire.OrderedMap[float64] `json:"probabilities,omitempty"`
	Spans          []wire.Span               `json:"spans,omitempty"`
	Refused        bool                      `json:"refused,omitempty"`
	RefusalReason  string                    `json:"refusal_reason,omitempty"`
}

// EnrichReply converts raw upstream answers into sensor-enriched answers using configured thresholds.
func EnrichReply(reply wire.Reply, questions *wire.OrderedMap[wire.Question], defaultMinConf float64) *wire.OrderedMap[EnrichedAnswer] {
	out := wire.NewOrderedMap[EnrichedAnswer]()
	if reply.Answers == nil {
		return out
	}

	for _, entry := range reply.Answers.Entries {
		ans := entry.Value
		threshold := defaultMinConf
		if questions != nil {
			if q, ok := questions.Get(entry.Key); ok && q.MinConfidence != nil {
				threshold = *q.MinConfidence
			}
		}

		enriched := EnrichedAnswer{
			Type:          ans.Type,
			Noul:          ans.Noul,
			Choice:        ans.Choice,
			Score:         ans.Score,
			Confidence:    ans.Confidence,
			Legend:        ans.Legend,
			Probabilities: ans.Probabilities,
			Spans:         ans.Spans,
			Refused:       ans.Refused,
			RefusalReason: ans.RefusalReason,
		}

		if ans.Refused {
			enriched.Uncertain = true
			out.Set(entry.Key, enriched)
			continue
		}

		switch ans.Type {
		case "noul":
			if ans.Noul != nil {
				c := math.Abs(2*(*ans.Noul) - 1)
				enriched.Confidence = &c
				if threshold > 0 && c < threshold {
					enriched.Uncertain = true
				}
			}
		case "choice":
			p1, p2, n := topTwoProbs(ans.Probabilities)
			if n >= 2 {
				margin := p1 - p2
				enriched.Top2Margin = &margin
				if enriched.Confidence == nil {
					c := (float64(n)*p1 - 1) / float64(n-1)
					if c < 0 {
						c = 0
					}
					enriched.Confidence = &c
				}
			}
			if enriched.Confidence != nil && threshold > 0 && *enriched.Confidence < threshold {
				enriched.Uncertain = true
			}
		case "score":
			if enriched.Confidence != nil && threshold > 0 && *enriched.Confidence < threshold {
				enriched.Uncertain = true
			}
		case "span":
			if threshold > 0 && len(ans.Spans) > 0 {
				minScore := ans.Spans[0].Score
				for _, sp := range ans.Spans[1:] {
					if sp.Score < minScore {
						minScore = sp.Score
					}
				}
				enriched.Confidence = &minScore
				if minScore < threshold {
					enriched.Uncertain = true
				}
			}
		}

		out.Set(entry.Key, enriched)
	}
	return out
}

func topTwoProbs(probs *wire.OrderedMap[float64]) (p1, p2 float64, count int) {
	if probs == nil || probs.Len() == 0 {
		return 0, 0, 0
	}
	vals := make([]float64, len(probs.Entries))
	for i, e := range probs.Entries {
		vals[i] = e.Value
	}
	sort.Slice(vals, func(i, j int) bool { return vals[i] > vals[j] })
	if len(vals) == 1 {
		return vals[0], 0, 1
	}
	return vals[0], vals[1], len(vals)
}
