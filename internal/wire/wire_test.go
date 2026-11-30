package wire

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/media"
)

func TestZeroRoundhouseRequestHeadersAndSystemOneRoundTrip(t *testing.T) {
	var seenAuth string
	var seenHeaders http.Header
	var seenBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenHeaders = r.Header.Clone()
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &seenBody)

		if r.URL.Path != "/v1/systemone" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		w.Header().Set("x-roundhouse-request-id", "req_rh_123")
		w.Header().Set("x-roundhouse-warning", "uncalibrated")
		_, _ = w.Write([]byte(`{
			"model":"clef-flash",
			"answers":{
				"urgent":{"type":"noul","noul":0.92},
				"team":{"type":"choice","choice":"billing","confidence":0.80,"probabilities":{"billing":0.90,"other":0.10}}
			},
			"usage":{"input_tokens":55,"output_tokens":0}
		}`))
	}))
	defer srv.Close()

	qs := NewOrderedMap[Question]()
	qs.Set("urgent", Question{Type: "noul", Instructions: "Urgent?"})
	crit := NewOrderedMap[any]()
	crit.Set("billing", map[string]any{"what": "Invoices"})
	crit.Set("other", nil)
	qs.Set("team", Question{Type: "choice", Instructions: map[string]any{"ask": "Route"}, ChoiceCriteria: crit})

	client := NewClient(5 * time.Second)
	target := config.ResolvedTarget{
		Model:   "clef-flash",
		BaseURL: srv.URL,
		APIKey:  "test-secret-key",
		Wire:    "auto",
	}
	reply, err := client.Decide(context.Background(), target, Ask{
		Model:    "clef-flash",
		State:    "double charge",
		HasState: true,
		Media: []media.Part{
			{Kind: "image", MIME: "image/png", Data: []byte("png")},
			{Kind: "audio", MIME: "audio/wav", Data: []byte("wav")},
		},
		Questions: qs,
	})
	if err != nil {
		t.Fatalf("Decide failed: %v", err)
	}
	if seenAuth != "Bearer test-secret-key" {
		t.Fatalf("expected standard bearer auth, got %q", seenAuth)
	}
	for k := range seenHeaders {
		if strings.HasPrefix(strings.ToLower(k), "x-roundhouse-") {
			t.Fatalf("forbidden custom request header sent: %s", k)
		}
	}
	// Structured criteria and instructions must flatten to strings for strict System One.
	qMap := seenBody["questions"].(map[string]any)
	teamQ := qMap["team"].(map[string]any)
	if _, ok := teamQ["instructions"].(string); !ok {
		t.Fatalf("expected flattened string instructions, got %T", teamQ["instructions"])
	}
	if reply.Meta.RequestID != "req_rh_123" || reply.Meta.Calibrated {
		t.Fatalf("unexpected meta: %+v", reply.Meta)
	}
}

func TestSystemOneInlineHTTP200ErrorRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"model":"d3-lite",
			"answers":{"q1":{"type":"noul","error":"max_length_exceeded","reason":"37585 > 32768"}},
			"usage":{"input_tokens":0,"output_tokens":0}
		}`))
	}))
	defer srv.Close()

	qs := NewOrderedMap[Question]()
	qs.Set("q1", Question{Type: "noul", Instructions: "ok?"})

	client := NewClient(5 * time.Second)
	_, err := client.Decide(context.Background(), config.ResolvedTarget{
		Model:   "d3-lite",
		BaseURL: srv.URL,
		Wire:    "systemone",
	}, Ask{State: "hi", HasState: true, Questions: qs})
	if err == nil || !strings.Contains(err.Error(), "max_length_exceeded") {
		t.Fatalf("expected inline HTTP 200 question error, got %v", err)
	}
}

func TestOpenAIDecisionsWireTranslationAndRefusal(t *testing.T) {
	var seenBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/decisions" {
			t.Fatalf("expected /v1/decisions, got %s", r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &seenBody)
		_, _ = w.Write([]byte(`{
			"model":"gpt-6-luna",
			"answers":[
				{"type":"predicate","name":"urgent","probability":0.88},
				{"type":"refusal","name":"policy","reason":"cannot evaluate"}
			],
			"usage":{"input_tokens":42,"output_tokens":0}
		}`))
	}))
	defer srv.Close()

	qs := NewOrderedMap[Question]()
	qs.Set("urgent", Question{
		Type:         "noul",
		Instructions: "Urgent?",
		NoulCriteria: &NoulCriteria{True: "Needs action today", False: "Can wait"},
	})
	qs.Set("policy", Question{Type: "noul", Instructions: "Allowed?"})

	client := NewClient(5 * time.Second)
	reply, err := client.Decide(context.Background(), config.ResolvedTarget{
		Model:   "gpt-6-luna",
		BaseURL: srv.URL + "/v1", // test /v1 suffix normalization
		Wire:    "auto",
	}, Ask{
		State:     map[string]any{"msg": "help"},
		HasState:  true,
		Questions: qs,
		CacheKey:  "thread-42",
	})
	if err != nil {
		t.Fatalf("OpenAI Decide failed: %v", err)
	}
	if seenBody["prompt_cache_key"] != "thread-42" || seenBody["input_json"] == nil {
		t.Fatalf("unexpected OpenAI request payload: %+v", seenBody)
	}
	if a1, ok := reply.Answers.Get("urgent"); !ok || a1.Noul == nil || *a1.Noul != 0.88 {
		t.Fatalf("unexpected urgent answer: %+v", a1)
	}
	if a2, ok := reply.Answers.Get("policy"); !ok || !a2.Refused {
		t.Fatalf("expected refused answer: %+v", a2)
	}
}

func TestRetry429AndRerankFallbackAndModelsDiscovery(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/rerank":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not implemented"}`))
		case "/v1/systemone":
			if attempts.Add(1) == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"detail":"rate limited"}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"model":"clef-flash",
				"answers":{
					"d0":{"type":"noul","noul":0.15},
					"d1":{"type":"noul","noul":0.91}
				},
				"usage":{"input_tokens":30,"output_tokens":0}
			}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{
				"data":[
					{"id":"chat-model","capabilities":["chat"]},
					{"id":"clef-flash","owned_by":"roundhouse-local","roundhouse":{"state":"served","modalities":["text","vision"],"caps":{"decision":true}}}
				]
			}`))
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	client := NewClient(5 * time.Second)
	target := config.ResolvedTarget{Model: "clef-flash", BaseURL: srv.URL, Wire: "auto"}
	topN := 1
	rr, err := client.Rerank(context.Background(), target, "capital of France", []string{"Berlin", "Paris"}, &topN, true)
	if err != nil {
		t.Fatalf("Rerank fallback failed: %v", err)
	}
	if len(rr.Results) != 1 || rr.Results[0].Index != 1 || rr.Results[0].Document != "Paris" || rr.Meta.ScoreKind != "noul" {
		t.Fatalf("unexpected rerank fallback result: %+v", rr)
	}

	models, err := client.ListModels(context.Background(), srv.URL, "")
	if err != nil {
		t.Fatalf("ListModels failed: %v", err)
	}
	if len(models) != 1 || models[0].ID != "clef-flash" || !models[0].Decision {
		t.Fatalf("expected only decision models filtered from Roundhouse /v1/models, got %+v", models)
	}
}

func TestDialectsOpenRouterAndLiquid(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		_, _ = w.Write([]byte(`{"model":"m","answers":{"q":{"type":"noul","noul":0.75}},"usage":{"input_tokens":10,"output_tokens":0}}`))
	}))
	defer srv.Close()

	qs := NewOrderedMap[Question]()
	qs.Set("q", Question{Type: "noul", Instructions: "ok?"})

	client := NewClient(5 * time.Second)
	audioPart := media.Part{Kind: "audio", MIME: "audio/wav", Data: []byte("wav")}

	_, err := client.Decide(context.Background(), config.ResolvedTarget{
		Model:   "jev-1.14",
		BaseURL: srv.URL + "/api",
		Wire:    "openrouter",
	}, Ask{State: "hi", HasState: true, Media: []media.Part{audioPart}, Questions: qs})
	if err != nil {
		t.Fatalf("openrouter jev failed: %v", err)
	}

	_, err = client.Decide(context.Background(), config.ResolvedTarget{
		Model:   "cloudflare/clef-omni",
		BaseURL: srv.URL,
		Wire:    "openrouter",
	}, Ask{State: "hi", HasState: true, Media: []media.Part{audioPart}, Questions: qs})
	if err != nil {
		t.Fatalf("openrouter alpha failed: %v", err)
	}

	_, err = client.Decide(context.Background(), config.ResolvedTarget{
		Model:   "d1.2",
		BaseURL: srv.URL,
		Wire:    "liquid",
	}, Ask{State: "hi", HasState: true, Media: []media.Part{audioPart}, Questions: qs})
	if err != nil {
		t.Fatalf("liquid failed: %v", err)
	}

	want := []string{"/api/v1/systemone", "/api/alpha/decisions", "/decisions/v1/systemone"}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("path[%d] = %q, want %q", i, paths[i], want[i])
		}
	}
}

func TestParseOpenAIModelsCapsFiltering(t *testing.T) {
	topCaps := []byte(`{"object":"list","data":[{"id":"chat-only","caps":{"decision":false}},{"id":"clef-flash","caps":{"decision":true}}]}`)
	models, err := parseOpenAIModels(topCaps)
	if err != nil {
		t.Fatalf("parseOpenAIModels(topCaps): %v", err)
	}
	if len(models) != 1 || models[0].ID != "clef-flash" {
		t.Fatalf("expected only clef-flash via top-level caps.decision, got %+v", models)
	}

	noneDecision := []byte(`{"object":"list","data":[{"id":"gpt-chat","caps":{"decision":false}},{"id":"other-chat","capabilities":["chat"]}]}`)
	filtered, err := parseOpenAIModels(noneDecision)
	if err != nil {
		t.Fatalf("parseOpenAIModels(noneDecision): %v", err)
	}
	if len(filtered) != 0 {
		t.Fatalf("expected chat-only models excluded when metadata exists, got %+v", filtered)
	}
}

func TestParseOpenAIModelsMixedCapabilities(t *testing.T) {
	mixed := []byte(`{
		"object": "list",
		"data": [
			{
				"id": "qwen3-embedding-0.6b",
				"owned_by": "roundhouse",
				"capabilities": {"embedding": {"dimensions": 1024}}
			},
			{
				"id": "clef-flash",
				"owned_by": "roundhouse",
				"capabilities": ["systemone", "rerank"],
				"roundhouse": {
					"state": "ready",
					"modalities": ["text"],
					"caps": {"decision": true}
				}
			},
			{
				"id": "d1-omni-2b",
				"owned_by": "roundhouse",
				"capabilities": null,
				"roundhouse": {
					"state": "idle",
					"modalities": ["text", "image", "audio"],
					"caps": {"decision": true}
				}
			},
			{
				"id": "custom-decider",
				"owned_by": "custom",
				"capabilities": {"decision": true}
			}
		]
	}`)

	models, err := parseOpenAIModels(mixed)
	if err != nil {
		t.Fatalf("parseOpenAIModels(mixed): %v", err)
	}
	if len(models) != 3 {
		t.Fatalf("expected 3 decision models, got %d (%+v)", len(models), models)
	}
	if models[0].ID != "clef-flash" || models[0].State != "ready" ||
		len(models[0].Capabilities) != 2 || models[0].Capabilities[0] != "systemone" ||
		len(models[0].Modalities) != 1 || models[0].Modalities[0] != "text" {
		t.Fatalf("unexpected first model metadata: %+v", models[0])
	}
	if models[1].ID != "d1-omni-2b" || models[1].State != "idle" || len(models[1].Modalities) != 3 {
		t.Fatalf("unexpected second model metadata: %+v", models[1])
	}
	if models[2].ID != "custom-decider" || !models[2].Decision {
		t.Fatalf("unexpected third model metadata: %+v", models[2])
	}
}

func TestExhaustedRetry429IncludesNoRetryHint(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
	}))
	defer srv.Close()

	qs := NewOrderedMap[Question]()
	qs.Set("ok", Question{Type: "noul", Instructions: "ok?"})

	client := NewClient(5 * time.Second)
	client.MaxRetries = 2
	_, err := client.Decide(context.Background(), config.ResolvedTarget{
		Model:   "clef-flash",
		BaseURL: srv.URL,
		Wire:    "systemone",
	}, Ask{State: "hi", HasState: true, Questions: qs})
	if err == nil || !strings.Contains(err.Error(), "retries exhausted after 3 attempts; do not retry") {
		t.Fatalf("expected exhausted retry hint after 3 attempts, got %v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts.Load())
	}

	attempts.Store(0)
	client.MaxRetries = 0
	_, err = client.Decide(context.Background(), config.ResolvedTarget{
		Model:   "clef-flash",
		BaseURL: srv.URL,
		Wire:    "systemone",
	}, Ask{State: "hi", HasState: true, Questions: qs})
	if err == nil {
		t.Fatal("expected 429 error with MaxRetries=0")
	}
	if strings.Contains(err.Error(), "retries exhausted") {
		t.Fatalf("did not expect retries exhausted hint when MaxRetries=0, got %v", err)
	}
}

func TestUsageNormalizationAndRerankTierAndTokens(t *testing.T) {
	mode := "direct_prompt_tokens"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/systemone":
			var req struct {
				Questions map[string]json.RawMessage `json:"questions"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			answers := make(map[string]any, len(req.Questions))
			for id := range req.Questions {
				answers[id] = map[string]any{"type": "noul", "noul": 0.9}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model":   "clef-flash",
				"answers": answers,
				"usage":   map[string]int64{"input_tokens": 910, "output_tokens": 0},
			})
		case "/v1/decisions":
			_, _ = w.Write([]byte(`{"model":"gpt-6-luna","answers":[{"type":"predicate","name":"q","probability":0.8}],"usage":{"input_tokens":42,"output_tokens":0}}`))
		case "/v1/rerank":
			switch mode {
			case "direct_prompt_tokens":
				_, _ = w.Write([]byte(`{"model":"rerank-1","results":[{"index":0,"relevance_score":0.9}],"usage":{"prompt_tokens":120,"total_tokens":120}}`))
			case "direct_total_only":
				_, _ = w.Write([]byte(`{"model":"rerank-1","results":[{"index":0,"relevance_score":0.9}],"usage":{"total_tokens":85}}`))
			case "fallback_404":
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"not found"}`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	qs := NewOrderedMap[Question]()
	qs.Set("q", Question{Type: "noul", Instructions: "ok?"})
	client := NewClient(5 * time.Second)

	sysReply, err := client.Decide(context.Background(), config.ResolvedTarget{
		Model:   "clef-flash",
		Tier:    "fast",
		BaseURL: srv.URL,
		Wire:    "systemone",
	}, Ask{State: "hi", HasState: true, Questions: qs})
	if err != nil {
		t.Fatalf("System One Decide failed: %v", err)
	}
	if sysReply.Usage.InputTokens != 910 || sysReply.Usage.TotalTokens != 910 {
		t.Fatalf("expected normalized TotalTokens=910 on System One, got %+v", sysReply.Usage)
	}

	oaReply, err := client.Decide(context.Background(), config.ResolvedTarget{
		Model:   "gpt-6-luna",
		Tier:    "fast",
		BaseURL: srv.URL,
		Wire:    "openai",
	}, Ask{State: "hi", HasState: true, Questions: qs})
	if err != nil {
		t.Fatalf("OpenAI Decide failed: %v", err)
	}
	if oaReply.Usage.InputTokens != 42 || oaReply.Usage.TotalTokens != 42 {
		t.Fatalf("expected normalized TotalTokens=42 on OpenAI, got %+v", oaReply.Usage)
	}

	rr, err := client.Rerank(context.Background(), config.ResolvedTarget{
		Model:   "rerank-1",
		Tier:    "fast",
		BaseURL: srv.URL,
		Wire:    "auto",
	}, "query", []string{"doc"}, nil, false)
	if err != nil {
		t.Fatalf("direct Rerank (prompt_tokens) failed: %v", err)
	}
	if rr.Tier != "fast" || rr.Usage.InputTokens != 120 || rr.Usage.TotalTokens != 120 || rr.Meta.LatencyMS < 0 {
		t.Fatalf("unexpected direct Rerank (prompt_tokens) result: tier=%q usage=%+v meta=%+v", rr.Tier, rr.Usage, rr.Meta)
	}

	mode = "direct_total_only"
	rrTotal, err := client.Rerank(context.Background(), config.ResolvedTarget{
		Model:   "rerank-1",
		Tier:    "fast",
		BaseURL: srv.URL,
		Wire:    "auto",
	}, "query", []string{"doc"}, nil, false)
	if err != nil {
		t.Fatalf("direct Rerank (total_only) failed: %v", err)
	}
	if rrTotal.Tier != "fast" || rrTotal.Usage.InputTokens != 85 || rrTotal.Usage.TotalTokens != 85 {
		t.Fatalf("unexpected direct Rerank (total_only) result: tier=%q usage=%+v", rrTotal.Tier, rrTotal.Usage)
	}

	mode = "fallback_404"
	rrFallback, err := client.Rerank(context.Background(), config.ResolvedTarget{
		Model:   "clef-flash",
		Tier:    "fast",
		BaseURL: srv.URL,
		Wire:    "auto",
	}, "query", []string{"doc"}, nil, false)
	if err != nil {
		t.Fatalf("fallback Rerank failed: %v", err)
	}
	if rrFallback.Tier != "fast" || rrFallback.Usage.InputTokens != 910 || rrFallback.Usage.TotalTokens != 910 {
		t.Fatalf("unexpected fallback Rerank result: tier=%q usage=%+v", rrFallback.Tier, rrFallback.Usage)
	}
}
