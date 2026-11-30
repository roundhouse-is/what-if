package wire

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/roundhouse-is/what-if/internal/config"
)

type systemOneRequest struct {
	Model     string                     `json:"model"`
	State     any                        `json:"state"`
	Questions *OrderedMap[systemOneQues] `json:"questions"`
	Images    []string                   `json:"images,omitempty"`
	Files     []string                   `json:"files,omitempty"`
}

type systemOneQues struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	Criteria     any    `json:"criteria,omitempty"`
}

type systemOneNoulCriteria struct {
	True  string `json:"true,omitempty"`
	False string `json:"false,omitempty"`
}

func (c *Client) sendSystemOne(ctx context.Context, target config.ResolvedTarget, ask Ask) (Reply, error) {
	return c.sendSystemOneAtPath(ctx, target, ask, "/v1/systemone", "systemone")
}

func (c *Client) sendSystemOneAtPath(ctx context.Context, target config.ResolvedTarget, ask Ask, path, wireName string) (Reply, error) {
	urlStr, err := endpointURL(target.BaseURL, path)
	if err != nil {
		return Reply{}, err
	}

	reqBody, err := buildSystemOneRequest(target.Model, ask)
	if err != nil {
		return Reply{}, err
	}

	resp, err := c.doJSON(ctx, "POST", urlStr, target.APIKey, reqBody)
	if err != nil {
		return Reply{}, err
	}

	reply, err := parseSystemOneReply(resp.Body, ask.Questions)
	if err != nil {
		return Reply{}, err
	}
	reply.Meta = extractMeta(wireName, urlStr, resp)
	return reply, nil
}

func buildSystemOneRequest(model string, ask Ask) (systemOneRequest, error) {
	qs, err := buildSystemOneQuestions(ask.Questions)
	if err != nil {
		return systemOneRequest{}, err
	}
	stateVal := ask.State
	if !ask.HasState {
		if len(ask.Media) > 0 {
			stateVal = nil
		} else {
			stateVal = ""
		}
	}

	var images, files []string
	for _, m := range ask.Media {
		if m.Kind == "image" {
			images = append(images, m.DataURL())
		} else {
			files = append(files, m.DataURL())
		}
	}

	return systemOneRequest{
		Model:     model,
		State:     stateVal,
		Questions: qs,
		Images:    images,
		Files:     files,
	}, nil
}

func buildSystemOneQuestions(src *OrderedMap[Question]) (*OrderedMap[systemOneQues], error) {
	out := NewOrderedMap[systemOneQues]()
	if src == nil {
		return out, nil
	}
	for _, entry := range src.Entries {
		q := entry.Value
		instr, err := stringifyContent(q.Instructions)
		if err != nil {
			return nil, fmt.Errorf("question %q instructions: %w", entry.Key, err)
		}
		sq := systemOneQues{
			Type:         q.Type,
			Instructions: instr,
		}
		switch q.Type {
		case "noul":
			if q.NoulCriteria != nil {
				tStr, err := stringifyContent(q.NoulCriteria.True)
				if err != nil {
					return nil, err
				}
				fStr, err := stringifyContent(q.NoulCriteria.False)
				if err != nil {
					return nil, err
				}
				if tStr != "" || fStr != "" {
					sq.Criteria = systemOneNoulCriteria{True: tStr, False: fStr}
				}
			}
		case "choice":
			crit := NewOrderedMap[*string]()
			if q.ChoiceCriteria != nil {
				for _, opt := range q.ChoiceCriteria.Entries {
					if opt.Value == nil {
						crit.Set(opt.Key, nil)
					} else {
						s, err := stringifyContent(opt.Value)
						if err != nil {
							return nil, err
						}
						crit.Set(opt.Key, &s)
					}
				}
			}
			sq.Criteria = crit
		case "score":
			sq.Criteria = q.ScoreCriteria
		case "span":
			sq.Type = "roundhouse.span"
			crit := NewOrderedMap[*string]()
			if q.SpanCriteria != nil {
				for _, opt := range q.SpanCriteria.Entries {
					if opt.Value == nil {
						crit.Set(opt.Key, nil)
					} else {
						s, err := stringifyContent(opt.Value)
						if err != nil {
							return nil, err
						}
						crit.Set(opt.Key, &s)
					}
				}
			}
			sq.Criteria = crit
		default:
			return nil, fmt.Errorf("unsupported question type %q", q.Type)
		}
		out.Set(entry.Key, sq)
	}
	return out, nil
}

func parseSystemOneReply(body []byte, questions *OrderedMap[Question]) (Reply, error) {
	var raw struct {
		Model   string                      `json:"model"`
		Answers OrderedMap[json.RawMessage] `json:"answers"`
		Usage   Usage                       `json:"usage"`
		Error   *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error,omitempty"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return Reply{}, fmt.Errorf("decode System One response: %w", err)
	}
	if raw.Error != nil && raw.Error.Message != "" {
		return Reply{}, fmt.Errorf("upstream System One error (%s): %s", raw.Error.Code, raw.Error.Message)
	}

	answers := NewOrderedMap[Answer]()
	for _, entry := range raw.Answers.Entries {
		var probe struct {
			Type          string               `json:"type"`
			Error         any                  `json:"error"`
			Reason        string               `json:"reason"`
			Noul          *float64             `json:"noul"`
			Choice        string               `json:"choice"`
			Score         *float64             `json:"score"`
			Confidence    *float64             `json:"confidence"`
			Legend        *OrderedMap[string]  `json:"legend"`
			Probabilities *OrderedMap[float64] `json:"probabilities"`
			Spans         []Span               `json:"spans"`
		}
		if err := json.Unmarshal(entry.Value, &probe); err != nil {
			return Reply{}, fmt.Errorf("decode answer %q: %w", entry.Key, err)
		}
		if probe.Error != nil {
			return Reply{}, fmt.Errorf("upstream question %q failed: %v (%s)", entry.Key, probe.Error, probe.Reason)
		}

		kind := strings.ToLower(strings.TrimSpace(probe.Type))
		if kind == "" && questions != nil {
			if q, ok := questions.Get(entry.Key); ok {
				kind = q.Type
			}
		}
		if kind == "roundhouse.span" {
			kind = "span"
		}

		ans := Answer{
			Type:          kind,
			Noul:          probe.Noul,
			Choice:        probe.Choice,
			Score:         probe.Score,
			Confidence:    probe.Confidence,
			Legend:        probe.Legend,
			Probabilities: probe.Probabilities,
			Spans:         probe.Spans,
		}
		answers.Set(entry.Key, ans)
	}

	return Reply{
		Model:   raw.Model,
		Answers: answers,
		Usage:   raw.Usage.Normalized(),
	}, nil
}
