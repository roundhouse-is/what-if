package wire

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/roundhouse-is/what-if/internal/config"
)

type openAIRequest struct {
	Model          string           `json:"model"`
	Input          any              `json:"input,omitempty"`
	InputJSON      any              `json:"input_json,omitempty"`
	Questions      []openAIQuestion `json:"questions"`
	PromptCacheKey string           `json:"prompt_cache_key,omitempty"`
}

type openAIQuestion struct {
	Type         string         `json:"type"`
	Name         string         `json:"name,omitempty"`
	Instructions string         `json:"instructions"`
	Choices      []openAIChoice `json:"choices,omitempty"`
	Levels       []openAILevel  `json:"levels,omitempty"`
}

type openAIChoice struct {
	Value       string `json:"value"`
	Description string `json:"description,omitempty"`
}

type openAILevel struct {
	Label string `json:"label"`
}

type openAIResponse struct {
	Model   string         `json:"model"`
	Answers []openAIAnswer `json:"answers"`
	Usage   Usage          `json:"usage"`
}

type openAIAnswer struct {
	Type          string            `json:"type"`
	Name          string            `json:"name"`
	Probability   *float64          `json:"probability"`
	Choice        any               `json:"choice"`
	Score         *float64          `json:"score"`
	Confidence    *float64          `json:"confidence"`
	Probabilities []openAIProbEntry `json:"probabilities"`
	Reason        string            `json:"reason"`
}

type openAIProbEntry struct {
	Value       any     `json:"value"`
	Label       string  `json:"label"`
	Probability float64 `json:"probability"`
}

func (c *Client) sendOpenAIDecisions(ctx context.Context, target config.ResolvedTarget, ask Ask) (Reply, error) {
	urlStr, err := endpointURL(target.BaseURL, "/v1/decisions")
	if err != nil {
		return Reply{}, err
	}

	reqBody, err := buildOpenAIRequest(target.Model, ask)
	if err != nil {
		return Reply{}, err
	}

	resp, err := c.doJSON(ctx, "POST", urlStr, target.APIKey, reqBody)
	if err != nil {
		return Reply{}, err
	}

	reply, err := parseOpenAIReply(resp.Body, ask.Questions)
	if err != nil {
		return Reply{}, err
	}
	reply.Meta = extractMeta("openai", urlStr, resp)
	return reply, nil
}

func buildOpenAIRequest(model string, ask Ask) (openAIRequest, error) {
	for _, m := range ask.Media {
		if m.Kind != "image" {
			return openAIRequest{}, fmt.Errorf("OpenAI /v1/decisions supports text and images only; got %s (%s)", m.Kind, m.MIME)
		}
	}

	req := openAIRequest{
		Model:          model,
		PromptCacheKey: strings.TrimSpace(ask.CacheKey),
	}

	if len(ask.Media) > 0 {
		parts := make([]map[string]any, 0, len(ask.Media)+1)
		if ask.HasState && ask.State != nil {
			txt, err := stringifyContent(ask.State)
			if err != nil {
				return openAIRequest{}, err
			}
			if txt != "" {
				parts = append(parts, map[string]any{"type": "input_text", "text": txt})
			}
		}
		for _, m := range ask.Media {
			parts = append(parts, map[string]any{
				"type":      "input_image",
				"image_url": m.DataURL(),
			})
		}
		req.Input = []map[string]any{
			{
				"type":    "message",
				"role":    "user",
				"content": parts,
			},
		}
	} else if ask.HasState && ask.State != nil {
		switch s := ask.State.(type) {
		case string:
			req.Input = s
		case map[string]any, []any:
			req.InputJSON = s
		default:
			req.InputJSON = s
		}
	} else {
		req.Input = ""
	}

	if ask.Questions != nil {
		req.Questions = make([]openAIQuestion, 0, ask.Questions.Len())
		for _, entry := range ask.Questions.Entries {
			q := entry.Value
			instr, err := stringifyContent(q.Instructions)
			if err != nil {
				return openAIRequest{}, err
			}
			oq := openAIQuestion{Name: entry.Key, Instructions: instr}
			switch q.Type {
			case "noul":
				oq.Type = "predicate"
				if q.NoulCriteria != nil {
					tStr, err := stringifyContent(q.NoulCriteria.True)
					if err != nil {
						return openAIRequest{}, err
					}
					fStr, err := stringifyContent(q.NoulCriteria.False)
					if err != nil {
						return openAIRequest{}, err
					}
					var notes []string
					if tStr != "" {
						notes = append(notes, "When true: "+tStr)
					}
					if fStr != "" {
						notes = append(notes, "When false: "+fStr)
					}
					if len(notes) > 0 {
						oq.Instructions = instr + "\n" + strings.Join(notes, "\n")
					}
				}
			case "choice":
				oq.Type = "choice"
				if q.ChoiceCriteria != nil {
					for _, opt := range q.ChoiceCriteria.Entries {
						desc, err := stringifyContent(opt.Value)
						if err != nil {
							return openAIRequest{}, err
						}
						oq.Choices = append(oq.Choices, openAIChoice{Value: opt.Key, Description: desc})
					}
				}
			case "score":
				oq.Type = "score"
				for _, lvl := range q.ScoreCriteria {
					oq.Levels = append(oq.Levels, openAILevel{Label: lvl})
				}
			case "span":
				return openAIRequest{}, fmt.Errorf("question %q uses span, which OpenAI /v1/decisions does not support", entry.Key)
			default:
				return openAIRequest{}, fmt.Errorf("unsupported question type %q", q.Type)
			}
			req.Questions = append(req.Questions, oq)
		}
	}

	return req, nil
}

func parseOpenAIReply(body []byte, questions *OrderedMap[Question]) (Reply, error) {
	var raw openAIResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		return Reply{}, fmt.Errorf("decode OpenAI Decisions response: %w", err)
	}
	if questions != nil && len(raw.Answers) != questions.Len() {
		return Reply{}, fmt.Errorf("upstream returned %d answers for %d questions", len(raw.Answers), questions.Len())
	}

	answers := NewOrderedMap[Answer]()
	for i, a := range raw.Answers {
		key := a.Name
		var q Question
		if questions != nil {
			if key != "" {
				foundQ, ok := questions.Get(key)
				if !ok {
					return Reply{}, fmt.Errorf("upstream returned answer for unknown question %q", key)
				}
				q = foundQ
			} else if i < len(questions.Entries) {
				key = questions.Entries[i].Key
				q = questions.Entries[i].Value
			}
		}
		if _, exists := answers.Get(key); exists {
			return Reply{}, fmt.Errorf("upstream returned duplicate answer for question %q", key)
		}

		switch a.Type {
		case "refusal":
			answers.Set(key, Answer{
				Type:          q.Type,
				Refused:       true,
				RefusalReason: a.Reason,
			})
		case "predicate":
			answers.Set(key, Answer{
				Type: "noul",
				Noul: a.Probability,
			})
		case "choice":
			probs := NewOrderedMap[float64]()
			for _, p := range a.Probabilities {
				probs.Set(fmt.Sprint(p.Value), p.Probability)
			}
			chosen := ""
			if a.Choice != nil {
				chosen = fmt.Sprint(a.Choice)
			}
			answers.Set(key, Answer{
				Type:          "choice",
				Choice:        chosen,
				Confidence:    a.Confidence,
				Probabilities: probs,
			})
		case "score":
			probs := NewOrderedMap[float64]()
			legend := NewOrderedMap[string]()
			for idx, p := range a.Probabilities {
				valKey := fmt.Sprint(idx)
				if p.Value != nil {
					valKey = fmt.Sprint(p.Value)
				}
				probs.Set(valKey, p.Probability)
				if p.Label != "" {
					legend.Set(valKey, p.Label)
				} else if idx < len(q.ScoreCriteria) {
					legend.Set(valKey, q.ScoreCriteria[idx])
				}
			}
			answers.Set(key, Answer{
				Type:          "score",
				Score:         a.Score,
				Confidence:    a.Confidence,
				Legend:        legend,
				Probabilities: probs,
			})
		default:
			return Reply{}, fmt.Errorf("unexpected OpenAI decision answer type %q", a.Type)
		}
	}

	return Reply{
		Model:   raw.Model,
		Answers: answers,
		Usage:   raw.Usage.Normalized(),
	}, nil
}
