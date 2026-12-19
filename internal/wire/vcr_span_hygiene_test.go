package wire

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/roundhouse-is/what-if/internal/config"
)

func TestVCRSpanRedactsCassetteAndRehydratesReplay(t *testing.T) {
	const marker = "sk-demo-span-secret-token"
	const prefix = "café "
	state := prefix + marker + " done"
	start := int64(len([]rune(prefix)))
	end := start + int64(len([]rune(marker)))
	if int64(len(prefix)) == start {
		t.Fatalf("expected multi-byte UTF-8 prefix where byte len != rune len, got %d", start)
	}

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "clef-flash",
			"answers": map[string]any{
				"leak": map[string]any{
					"type": "span",
					"spans": []map[string]any{
						{
							"label": "secret",
							"text":  marker,
							"start": start,
							"end":   end,
							"score": 0.97,
						},
					},
				},
			},
			"usage": map[string]int64{"input_tokens": 18, "output_tokens": 0},
		})
	}))

	cassettePath := filepath.Join(t.TempDir(), "span-vcr.jsonl")
	qs := NewOrderedMap[Question]()
	qs.Set("leak", Question{Type: "span", Instructions: "Find secret tokens"})
	target := config.ResolvedTarget{
		Model:   "clef-flash",
		BaseURL: srv.URL,
		APIKey:  "demo-key",
		Wire:    "systemone",
	}
	ask := Ask{
		Model:     "clef-flash",
		State:     state,
		HasState:  true,
		Questions: qs,
	}

	recClient := NewClient(5 * time.Second)
	if err := recClient.EnableRecord(cassettePath); err != nil {
		t.Fatalf("EnableRecord: %v", err)
	}
	liveReply, err := recClient.Decide(context.Background(), target, ask)
	if err != nil {
		t.Fatalf("record Decide: %v", err)
	}
	if err := recClient.Close(); err != nil {
		t.Fatalf("Close recorder: %v", err)
	}
	srv.Close()

	if hits.Load() != 1 {
		t.Fatalf("expected 1 upstream call, got %d", hits.Load())
	}

	// 1. Live reply returned by recording call must retain span text without mutation.
	liveAns, ok := liveReply.Answers.Get("leak")
	if !ok || len(liveAns.Spans) != 1 || liveAns.Spans[0].Text != marker {
		t.Fatalf("expected live reply to retain span text %q, got %+v", marker, liveAns.Spans)
	}

	// 2. Cassette file on disk must NOT contain the span text marker.
	rawCassette, err := os.ReadFile(cassettePath)
	if err != nil {
		t.Fatalf("ReadFile cassette: %v", err)
	}
	if strings.Contains(string(rawCassette), marker) {
		t.Fatalf("cassette leaked spans[].text marker %q: %s", marker, string(rawCassette))
	}

	// 3. Replaying offline with the same string State rehydrates spans[].text via rune offsets.
	repClient := NewClient(5 * time.Second)
	if err := repClient.EnableReplay(cassettePath); err != nil {
		t.Fatalf("EnableReplay: %v", err)
	}
	defer func() { _ = repClient.Close() }()

	replayed, err := repClient.Decide(context.Background(), target, ask)
	if err != nil {
		t.Fatalf("replay Decide: %v", err)
	}
	repAns, ok := replayed.Answers.Get("leak")
	if !ok || len(repAns.Spans) != 1 {
		t.Fatalf("expected 1 replayed span, got %+v", repAns.Spans)
	}
	if repAns.Spans[0].Text != marker {
		t.Fatalf("expected rehydrated span text %q, got %q (start=%d end=%d)",
			marker, repAns.Spans[0].Text, repAns.Spans[0].Start, repAns.Spans[0].End)
	}
	if repAns.Spans[0].Start != start || repAns.Spans[0].End != end {
		t.Fatalf("unexpected rehydrated span offsets: got (%d,%d), want (%d,%d)",
			repAns.Spans[0].Start, repAns.Spans[0].End, start, end)
	}
}

func TestVCRSpanCacheRedactsAndRehydrates(t *testing.T) {
	const marker = "sk-demo-span-secret-token"
	const prefix = "café "
	state := prefix + marker + " tail"
	start := int64(len([]rune(prefix)))
	end := start + int64(len([]rune(marker)))

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "clef-flash",
			"answers": map[string]any{
				"leak": map[string]any{
					"type": "span",
					"spans": []map[string]any{
						{"label": "secret", "text": marker, "start": start, "end": end, "score": 0.91},
					},
				},
			},
			"usage": map[string]int64{"input_tokens": 12},
		})
	}))
	defer srv.Close()

	cacheDir := filepath.Join(t.TempDir(), "cache")
	client := NewClient(5 * time.Second)
	if err := client.EnableCache(cacheDir, 10*time.Minute, 16<<20); err != nil {
		t.Fatalf("EnableCache: %v", err)
	}
	defer func() { _ = client.Close() }()

	qs := NewOrderedMap[Question]()
	qs.Set("leak", Question{Type: "span", Instructions: "Find secret tokens"})
	target := config.ResolvedTarget{
		Model:   "clef-flash",
		BaseURL: srv.URL,
		APIKey:  "demo-key",
		Wire:    "systemone",
	}
	ask := Ask{Model: "clef-flash", State: state, HasState: true, Questions: qs}

	r1, err := client.Decide(context.Background(), target, ask)
	if err != nil {
		t.Fatalf("first Decide: %v", err)
	}
	if a1, _ := r1.Answers.Get("leak"); len(a1.Spans) != 1 || a1.Spans[0].Text != marker {
		t.Fatalf("expected live reply to retain span text, got %+v", a1.Spans)
	}

	entries, err := os.ReadDir(cacheDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 cache file, got %d err=%v", len(entries), err)
	}
	rawCached, err := os.ReadFile(filepath.Join(cacheDir, entries[0].Name()))
	if err != nil {
		t.Fatalf("ReadFile cache: %v", err)
	}
	if strings.Contains(string(rawCached), marker) {
		t.Fatalf("cache file leaked spans[].text marker %q: %s", marker, string(rawCached))
	}

	r2, err := client.Decide(context.Background(), target, ask)
	if err != nil {
		t.Fatalf("second Decide: %v", err)
	}
	if !r2.Meta.CacheHit || hits.Load() != 1 {
		t.Fatalf("expected cache hit with 1 upstream call, hit=%t hits=%d", r2.Meta.CacheHit, hits.Load())
	}
	if a2, _ := r2.Answers.Get("leak"); len(a2.Spans) != 1 || a2.Spans[0].Text != marker {
		t.Fatalf("expected cache hit to rehydrate span text %q, got %+v", marker, a2.Spans)
	}
}

func TestVCRSpanOutOfBoundsAndNonStringState(t *testing.T) {
	const marker = "sk-demo-span-secret-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "clef-flash",
			"answers": map[string]any{
				"oob": map[string]any{
					"type": "span",
					"spans": []map[string]any{
						{"label": "neg", "text": marker, "start": -1, "end": 4, "score": 0.5},
						{"label": "rev", "text": marker, "start": 5, "end": 2, "score": 0.5},
						{"label": "past", "text": marker, "start": 0, "end": 999, "score": 0.5},
					},
				},
			},
		})
	}))

	cassettePath := filepath.Join(t.TempDir(), "span-edge.jsonl")
	qs := NewOrderedMap[Question]()
	qs.Set("oob", Question{Type: "span", Instructions: "Find spans"})
	target := config.ResolvedTarget{
		Model:   "clef-flash",
		BaseURL: srv.URL,
		Wire:    "systemone",
	}

	strAsk := Ask{Model: "clef-flash", State: "short", HasState: true, Questions: qs}
	mapAsk := Ask{Model: "clef-flash", State: map[string]any{"body": "café " + marker}, HasState: true, Questions: qs}

	rec := NewClient(5 * time.Second)
	if err := rec.EnableRecord(cassettePath); err != nil {
		t.Fatalf("EnableRecord: %v", err)
	}
	if _, err := rec.Decide(context.Background(), target, strAsk); err != nil {
		t.Fatalf("record strAsk: %v", err)
	}
	if _, err := rec.Decide(context.Background(), target, mapAsk); err != nil {
		t.Fatalf("record mapAsk: %v", err)
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("Close recorder: %v", err)
	}
	srv.Close()

	rawCassette, err := os.ReadFile(cassettePath)
	if err != nil {
		t.Fatalf("ReadFile cassette: %v", err)
	}
	if strings.Contains(string(rawCassette), marker) {
		t.Fatalf("cassette leaked marker %q", marker)
	}

	rep := NewClient(5 * time.Second)
	if err := rep.EnableReplay(cassettePath); err != nil {
		t.Fatalf("EnableReplay: %v", err)
	}
	defer func() { _ = rep.Close() }()

	// Out-of-bounds offsets must not panic and must leave Text empty.
	gotStr, err := rep.Decide(context.Background(), target, strAsk)
	if err != nil {
		t.Fatalf("replay strAsk: %v", err)
	}
	strAns, _ := gotStr.Answers.Get("oob")
	if len(strAns.Spans) != 3 {
		t.Fatalf("expected 3 spans for strAsk, got %d", len(strAns.Spans))
	}
	for i, sp := range strAns.Spans {
		if sp.Text != "" {
			t.Fatalf("span[%d] out-of-bounds should remain empty, got %q", i, sp.Text)
		}
	}

	// Non-string map State must not panic and must leave Text empty.
	gotMap, err := rep.Decide(context.Background(), target, mapAsk)
	if err != nil {
		t.Fatalf("replay mapAsk: %v", err)
	}
	mapAns, _ := gotMap.Answers.Get("oob")
	if len(mapAns.Spans) != 3 {
		t.Fatalf("expected 3 spans for mapAsk, got %d", len(mapAns.Spans))
	}
	for i, sp := range mapAns.Spans {
		if sp.Text != "" {
			t.Fatalf("span[%d] with non-string state should remain empty, got %q", i, sp.Text)
		}
	}
}
