package wire

import (
	"strings"
	"testing"
)

func TestParseOpenAIReplyReorderedAnswers(t *testing.T) {
	qs := NewOrderedMap[Question]()
	qs.Set("safe", Question{Type: "noul", Instructions: "Is it safe?"})
	qs.Set("quality", Question{
		Type:          "score",
		Instructions:  "Rate quality",
		ScoreCriteria: []string{"poor", "fair", "good"},
	})

	body := []byte(`{
		"model": "decisions-v1",
		"answers": [
			{
				"type": "score",
				"name": "quality",
				"score": 1.5,
				"confidence": 0.72,
				"probabilities": [
					{"value": 0, "probability": 0.1},
					{"value": 1, "probability": 0.3},
					{"value": 2, "probability": 0.6}
				]
			},
			{
				"type": "refusal",
				"name": "safe",
				"reason": "policy"
			}
		],
		"usage": {"input_tokens": 12, "output_tokens": 4}
	}`)

	reply, err := parseOpenAIReply(body, qs)
	if err != nil {
		t.Fatalf("parseOpenAIReply returned unexpected error: %v", err)
	}

	scoreAns, ok := reply.Answers.Get("quality")
	if !ok {
		t.Fatalf("missing answer for quality")
	}
	if scoreAns.Type != "score" {
		t.Fatalf("expected quality type score, got %q", scoreAns.Type)
	}
	wantLabels := []struct {
		key   string
		label string
	}{
		{"0", "poor"},
		{"1", "fair"},
		{"2", "good"},
	}
	if scoreAns.Legend.Len() != len(wantLabels) {
		t.Fatalf("expected legend length %d, got %d (%+v)", len(wantLabels), scoreAns.Legend.Len(), scoreAns.Legend)
	}
	for _, want := range wantLabels {
		got, ok := scoreAns.Legend.Get(want.key)
		if !ok || got != want.label {
			t.Fatalf("expected legend[%q] = %q, got %q (ok=%v)", want.key, want.label, got, ok)
		}
	}

	refusalAns, ok := reply.Answers.Get("safe")
	if !ok {
		t.Fatalf("missing answer for safe")
	}
	if refusalAns.Type != "noul" {
		t.Fatalf("expected refusal type noul, got %q", refusalAns.Type)
	}
	if !refusalAns.Refused {
		t.Fatalf("expected Refused=true for safe")
	}
	if refusalAns.RefusalReason != "policy" {
		t.Fatalf("expected RefusalReason=policy, got %q", refusalAns.RefusalReason)
	}
}

func TestParseOpenAIReplyUnknownQuestion(t *testing.T) {
	qs := NewOrderedMap[Question]()
	qs.Set("a", Question{Type: "noul", Instructions: "Question A"})

	body := []byte(`{
		"model": "decisions-v1",
		"answers": [
			{"type": "predicate", "name": "bogus", "probability": 0.5}
		]
	}`)

	_, err := parseOpenAIReply(body, qs)
	if err == nil || !strings.Contains(err.Error(), "unknown question") {
		t.Fatalf("expected error mentioning unknown question, got %v", err)
	}
}

func TestParseOpenAIReplyDuplicateAnswer(t *testing.T) {
	qs := NewOrderedMap[Question]()
	qs.Set("a", Question{Type: "noul", Instructions: "Question A"})
	qs.Set("b", Question{Type: "noul", Instructions: "Question B"})

	body := []byte(`{
		"model": "decisions-v1",
		"answers": [
			{"type": "predicate", "name": "a", "probability": 0.2},
			{"type": "predicate", "name": "a", "probability": 0.8}
		]
	}`)

	_, err := parseOpenAIReply(body, qs)
	if err == nil || !strings.Contains(err.Error(), "duplicate answer") {
		t.Fatalf("expected error mentioning duplicate answer, got %v", err)
	}
}

func TestParseOpenAIReplyPositionalFallback(t *testing.T) {
	qs := NewOrderedMap[Question]()
	qs.Set("first", Question{Type: "noul", Instructions: "First?"})
	qs.Set("second", Question{
		Type:          "score",
		Instructions:  "Second?",
		ScoreCriteria: []string{"low", "high"},
	})

	body := []byte(`{
		"model": "decisions-v1",
		"answers": [
			{"type": "predicate", "probability": 0.9},
			{
				"type": "score",
				"score": 1.0,
				"probabilities": [
					{"value": 0, "probability": 0.25},
					{"value": 1, "probability": 0.75}
				]
			}
		]
	}`)

	reply, err := parseOpenAIReply(body, qs)
	if err != nil {
		t.Fatalf("parseOpenAIReply returned unexpected error: %v", err)
	}

	firstAns, ok := reply.Answers.Get("first")
	if !ok || firstAns.Type != "noul" || firstAns.Noul == nil || *firstAns.Noul != 0.9 {
		t.Fatalf("unexpected first answer: %+v (ok=%v)", firstAns, ok)
	}

	secondAns, ok := reply.Answers.Get("second")
	if !ok || secondAns.Type != "score" {
		t.Fatalf("unexpected second answer: %+v (ok=%v)", secondAns, ok)
	}
	if got, ok := secondAns.Legend.Get("0"); !ok || got != "low" {
		t.Fatalf("expected legend[0]=low, got %q (ok=%v)", got, ok)
	}
	if got, ok := secondAns.Legend.Get("1"); !ok || got != "high" {
		t.Fatalf("expected legend[1]=high, got %q (ok=%v)", got, ok)
	}
}
