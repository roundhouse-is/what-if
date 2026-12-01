package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/roundhouse-is/what-if/internal/media"
)

// NoulCriteria describes optional true/false boundary definitions for a noul question.
type NoulCriteria struct {
	True  any `json:"true,omitempty"`
	False any `json:"false,omitempty"`
}

// Question is a normalized typed question accepted across wires.
type Question struct {
	Type           string           `json:"type"`
	Instructions   any              `json:"instructions"`
	NoulCriteria   *NoulCriteria    `json:"-"`
	ChoiceCriteria *OrderedMap[any] `json:"-"`
	ScoreCriteria  []string         `json:"-"`
	SpanCriteria   *OrderedMap[any] `json:"-"`
	MinConfidence  *float64         `json:"min_confidence,omitempty"`
}

// UnmarshalJSON parses a discriminated question object (noul, choice, score, or span).
func (q *Question) UnmarshalJSON(data []byte) error {
	type rawQuestion struct {
		Type          string          `json:"type"`
		Instructions  json.RawMessage `json:"instructions"`
		Criteria      json.RawMessage `json:"criteria"`
		MinConfidence *float64        `json:"min_confidence"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var r rawQuestion
	if err := dec.Decode(&r); err != nil {
		return fmt.Errorf("invalid question: %w", err)
	}

	kind := strings.ToLower(strings.TrimSpace(r.Type))
	if kind == "" {
		return errors.New("question.type is required (noul, choice, score)")
	}
	if kind == "roundhouse.span" {
		kind = "span"
	}
	if len(bytes.TrimSpace(r.Instructions)) == 0 || bytes.Equal(bytes.TrimSpace(r.Instructions), []byte("null")) {
		return errors.New("question.instructions is required")
	}
	var instr any
	if err := json.Unmarshal(r.Instructions, &instr); err != nil {
		return fmt.Errorf("invalid question.instructions: %w", err)
	}

	q.Type = kind
	q.Instructions = instr
	q.MinConfidence = r.MinConfidence
	q.NoulCriteria = nil
	q.ChoiceCriteria = nil
	q.ScoreCriteria = nil
	q.SpanCriteria = nil

	hasCrit := len(bytes.TrimSpace(r.Criteria)) > 0 && !bytes.Equal(bytes.TrimSpace(r.Criteria), []byte("null"))
	switch kind {
	case "noul":
		if hasCrit {
			var nc map[string]any
			if err := json.Unmarshal(r.Criteria, &nc); err != nil {
				return fmt.Errorf("noul criteria must be an object with true/false keys: %w", err)
			}
			for k := range nc {
				if k != "true" && k != "false" {
					return fmt.Errorf("noul criteria key %q invalid; only 'true' and 'false' are allowed", k)
				}
			}
			q.NoulCriteria = &NoulCriteria{True: nc["true"], False: nc["false"]}
		}
	case "choice":
		if !hasCrit {
			return errors.New("choice question requires criteria map of option -> description")
		}
		var om OrderedMap[any]
		if err := json.Unmarshal(r.Criteria, &om); err != nil {
			return fmt.Errorf("choice criteria must be an object mapping option -> description: %w", err)
		}
		q.ChoiceCriteria = &om
	case "score":
		if !hasCrit {
			return errors.New("score question requires criteria array of ordered levels")
		}
		var levels []string
		if err := json.Unmarshal(r.Criteria, &levels); err != nil {
			return fmt.Errorf("score criteria must be an array of level strings: %w", err)
		}
		q.ScoreCriteria = levels
	case "span":
		if !hasCrit {
			return errors.New("span question requires criteria map of label -> description")
		}
		var om OrderedMap[any]
		if err := json.Unmarshal(r.Criteria, &om); err != nil {
			return fmt.Errorf("span criteria must be an object mapping label -> description: %w", err)
		}
		q.SpanCriteria = &om
	default:
		hint := ""
		if kind == "bool" || kind == "boolean" || kind == "yes_no" || kind == "predicate" {
			hint = "; use 'noul' for yes/no questions"
		}
		return fmt.Errorf("unsupported question type %q%s", r.Type, hint)
	}
	return nil
}

// MarshalJSON serializes Question back into standard System One JSON format.
func (q Question) MarshalJSON() ([]byte, error) {
	type outQuestion struct {
		Type          string   `json:"type"`
		Instructions  any      `json:"instructions"`
		Criteria      any      `json:"criteria,omitempty"`
		MinConfidence *float64 `json:"min_confidence,omitempty"`
	}
	out := outQuestion{
		Type:          q.Type,
		Instructions:  q.Instructions,
		MinConfidence: q.MinConfidence,
	}
	switch q.Type {
	case "noul":
		if q.NoulCriteria != nil {
			out.Criteria = q.NoulCriteria
		}
	case "choice":
		out.Criteria = q.ChoiceCriteria
	case "score":
		out.Criteria = q.ScoreCriteria
	case "span":
		out.Criteria = q.SpanCriteria
	}
	return json.Marshal(out)
}

// Ask is the neutral internal decision request passed to wire adapters.
type Ask struct {
	Model     string
	State     any
	HasState  bool
	Media     []media.Part
	Questions *OrderedMap[Question]
	CacheKey  string
}

// Span represents a text span answer with code-point offsets.
type Span struct {
	Label string  `json:"label"`
	Text  string  `json:"text"`
	Start int64   `json:"start"`
	End   int64   `json:"end"`
	Score float64 `json:"score"`
}

// Answer holds a raw normalized answer from any upstream wire.
type Answer struct {
	Type          string               `json:"type"`
	Noul          *float64             `json:"noul,omitempty"`
	Choice        string               `json:"choice,omitempty"`
	Score         *float64             `json:"score,omitempty"`
	Confidence    *float64             `json:"confidence,omitempty"`
	Legend        *OrderedMap[string]  `json:"legend,omitempty"`
	Probabilities *OrderedMap[float64] `json:"probabilities,omitempty"`
	Spans         []Span               `json:"spans,omitempty"`
	Refused       bool                 `json:"refused,omitempty"`
	RefusalReason string               `json:"refusal_reason,omitempty"`
}

// Usage captures reported token consumption.
type Usage struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	TotalTokens  int64 `json:"total_tokens"`
}

// Normalized fills TotalTokens from InputTokens + OutputTokens when omitted by upstream.
func (u Usage) Normalized() Usage {
	if u.TotalTokens == 0 && (u.InputTokens > 0 || u.OutputTokens > 0) {
		u.TotalTokens = u.InputTokens + u.OutputTokens
	}
	return u
}

// QuorumVoteAnswer captures one quorum member's raw answer before consensus pooling.
type QuorumVoteAnswer struct {
	Type          string               `json:"type"`
	Noul          *float64             `json:"noul,omitempty"`
	Choice        string               `json:"choice,omitempty"`
	Score         *float64             `json:"score,omitempty"`
	Confidence    *float64             `json:"confidence,omitempty"`
	Refused       bool                 `json:"refused,omitempty"`
	Probabilities *OrderedMap[float64] `json:"probabilities,omitempty"`
}

// QuorumVote captures diagnostics and raw answers from a single quorum member.
type QuorumVote struct {
	Member     string                        `json:"member"`
	Model      string                        `json:"model,omitempty"`
	Tier       string                        `json:"tier,omitempty"`
	Wire       string                        `json:"wire,omitempty"`
	Calibrated bool                          `json:"calibrated"`
	LatencyMS  float64                       `json:"latency_ms,omitempty"`
	Error      string                        `json:"error,omitempty"`
	Answers    *OrderedMap[QuorumVoteAnswer] `json:"answers,omitempty"`
}

// ReplyMeta holds non-fatal diagnostics extracted from upstream HTTP responses.
type ReplyMeta struct {
	Wire               string       `json:"wire"`
	Endpoint           string       `json:"endpoint,omitempty"`
	RequestID          string       `json:"request_id,omitempty"`
	LatencyMS          float64      `json:"latency_ms"`
	Calibrated         bool         `json:"calibrated"`
	CacheHit           bool         `json:"cache_hit,omitempty"`
	Warnings           []string     `json:"warnings,omitempty"`
	DroppedFields      []string     `json:"dropped_fields,omitempty"`
	ScoreKind          string       `json:"score_kind,omitempty"`
	Escalated          bool         `json:"escalated,omitempty"`
	InitialTier        string       `json:"initial_tier,omitempty"`
	EscalatedQuestions []string     `json:"escalated_questions,omitempty"`
	Quorum             string       `json:"quorum,omitempty"`
	QuorumVotes        []QuorumVote `json:"quorum_votes,omitempty"`
}

// Reply is the normalized response across all decision wires.
type Reply struct {
	Model   string              `json:"model"`
	Answers *OrderedMap[Answer] `json:"answers"`
	Usage   Usage               `json:"usage"`
	Meta    ReplyMeta           `json:"meta"`
}

// RerankResult represents a single ranked candidate document.
type RerankResult struct {
	Index          int     `json:"index"`
	RelevanceScore float64 `json:"relevance_score"`
	Document       string  `json:"document,omitempty"`
}

// RerankReply holds ranked candidate results from /v1/rerank or noul fallback.
type RerankReply struct {
	Model   string         `json:"model"`
	Tier    string         `json:"tier,omitempty"`
	Results []RerankResult `json:"results"`
	Usage   Usage          `json:"usage"`
	Meta    ReplyMeta      `json:"meta"`
}

// ModelInfo describes a decision-capable upstream model returned by list endpoints.
type ModelInfo struct {
	ID           string   `json:"id"`
	OwnedBy      string   `json:"owned_by,omitempty"`
	Description  string   `json:"description,omitempty"`
	Modalities   []string `json:"modalities,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	State        string   `json:"state,omitempty"`
	Decision     bool     `json:"decision"`
}

// APIError captures non-2xx HTTP upstream failures without exposing secrets.
type APIError struct {
	StatusCode int
	Endpoint   string
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("upstream %s returned HTTP %d (%s): %s", e.Endpoint, e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("upstream %s returned HTTP %d: %s", e.Endpoint, e.StatusCode, e.Message)
}

// stringifyContent renders structured instructions or descriptions into deterministic strings
// for strict System One endpoints that reject non-string descriptions.
func stringifyContent(v any) (string, error) {
	if v == nil {
		return "", nil
	}
	if s, ok := v.(string); ok {
		return s, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
