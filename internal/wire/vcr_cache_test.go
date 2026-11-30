package wire

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/media"
)

func TestComputeDecideDigestIgnoresSecretsAndThresholds(t *testing.T) {
	qsA := NewOrderedMap[Question]()
	minLow := 0.55
	qsA.Set("safe", Question{Type: "noul", Instructions: "Is this safe?", MinConfidence: &minLow})

	qsB := NewOrderedMap[Question]()
	minHigh := 0.95
	qsB.Set("safe", Question{Type: "noul", Instructions: "Is this safe?", MinConfidence: &minHigh})

	mediaBytes := []byte("secret-image-payload")
	askA := Ask{
		Model:     "clef-flash",
		State:     map[string]any{"b": 2, "a": 1},
		HasState:  true,
		Media:     []media.Part{{Kind: "image", MIME: "image/png", Data: mediaBytes}},
		Questions: qsA,
		CacheKey:  "session-1",
	}
	askB := Ask{
		Model:     "clef-flash",
		State:     map[string]any{"a": 1, "b": 2},
		HasState:  true,
		Media:     []media.Part{{Kind: "image", MIME: "image/png", Data: mediaBytes}},
		Questions: qsB,
		CacheKey:  "session-2",
	}

	targetA := config.ResolvedTarget{
		Model:   "clef-flash",
		BaseURL: "https://user:secret@upstream-a.example.com",
		APIKey:  "key-alpha",
		Wire:    "systemone",
	}
	targetB := config.ResolvedTarget{
		Model:   "clef-flash",
		BaseURL: "http://127.0.0.1:7700",
		APIKey:  "key-beta",
		Wire:    "systemone",
	}

	digA, mDigA, err := ComputeDecideDigest(targetA, askA)
	if err != nil {
		t.Fatalf("ComputeDecideDigest A: %v", err)
	}
	digB, mDigB, err := ComputeDecideDigest(targetB, askB)
	if err != nil {
		t.Fatalf("ComputeDecideDigest B: %v", err)
	}
	if digA != digB {
		t.Fatalf("expected identical normalized digest across secrets/hosts/min_confidence/key order: %s vs %s", digA, digB)
	}
	if len(mDigA) != 1 || mDigA[0] != mDigB[0] {
		t.Fatalf("expected matching media digests, got %v vs %v", mDigA, mDigB)
	}
	if minLow != 0.55 || minHigh != 0.95 {
		t.Fatal("ComputeDecideDigest mutated caller MinConfidence")
	}

	// One-word state change must produce a distinct digest.
	askB.State = map[string]any{"a": 1, "b": 3}
	digC, _, err := ComputeDecideDigest(targetB, askB)
	if err != nil {
		t.Fatalf("ComputeDecideDigest C: %v", err)
	}
	if digC == digA {
		t.Fatal("expected state change to change digest")
	}
}

func TestVCRRecordReplaySecretHygieneAndConcurrentAccess(t *testing.T) {
	const apiKey = "super-secret-upstream-token"
	rawImg := []byte("unique-png-binary-content-for-vcr-hygiene-test")
	rawImgB64 := base64.StdEncoding.EncodeToString(rawImg)

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/systemone":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "clef-flash",
				"answers": map[string]any{
					"ok": map[string]any{"type": "noul", "noul": 0.85},
				},
				"usage": map[string]int64{"input_tokens": 12, "output_tokens": 0},
			})
		case "/v1/rerank":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "clef-rerank",
				"results": []map[string]any{
					{"index": 1, "relevance_score": 0.92},
					{"index": 0, "relevance_score": 0.21},
				},
				"usage": map[string]int64{"prompt_tokens": 15},
			})
		default:
			http.NotFound(w, r)
		}
	}))

	dir := t.TempDir()
	cassettePath := filepath.Join(dir, "nested", "vcr.jsonl")

	qs := NewOrderedMap[Question]()
	minLow := 0.50
	qs.Set("ok", Question{Type: "noul", Instructions: "Looks valid?", MinConfidence: &minLow})

	target := config.ResolvedTarget{
		Model:   "clef-flash",
		BaseURL: srv.URL,
		APIKey:  apiKey,
		Wire:    "systemone",
	}
	ask := Ask{
		Model:     "clef-flash",
		State:     "deployment check",
		HasState:  true,
		Media:     []media.Part{{Kind: "image", MIME: "image/png", Data: rawImg}},
		Questions: qs,
	}

	recClient := NewClient(5 * time.Second)
	if err := recClient.EnableRecord(cassettePath); err != nil {
		t.Fatalf("EnableRecord: %v", err)
	}
	r1, err := recClient.Decide(context.Background(), target, ask)
	if err != nil {
		t.Fatalf("record Decide: %v", err)
	}
	if r1.Answers == nil || hits.Load() != 1 {
		t.Fatalf("expected 1 upstream call during record, got hits=%d", hits.Load())
	}
	// Duplicate identical call must record once in the cassette file.
	if _, err := recClient.Decide(context.Background(), target, ask); err != nil {
		t.Fatalf("record Decide duplicate: %v", err)
	}
	rr1, err := recClient.Rerank(context.Background(), target, "q", []string{"alpha", "beta"}, nil, false)
	if err != nil {
		t.Fatalf("record Rerank: %v", err)
	}
	if len(rr1.Results) != 2 {
		t.Fatalf("unexpected rerank results: %+v", rr1.Results)
	}
	if err := recClient.Close(); err != nil {
		t.Fatalf("Close recorder: %v", err)
	}

	// Shut down mock server before replaying.
	srv.Close()

	// Verify cassette contains zero secrets, hosts, or raw base64 media payloads, and deduped entries (2 lines).
	rawCassette, err := os.ReadFile(cassettePath)
	if err != nil {
		t.Fatalf("ReadFile cassette: %v", err)
	}
	cassStr := string(rawCassette)
	if strings.Contains(cassStr, apiKey) {
		t.Fatalf("cassette leaked API key: %s", cassStr)
	}
	hostOnly := strings.TrimPrefix(srv.URL, "http://")
	if strings.Contains(cassStr, hostOnly) {
		t.Fatalf("cassette leaked upstream endpoint host %q: %s", hostOnly, cassStr)
	}
	if strings.Contains(cassStr, rawImgB64) {
		t.Fatalf("cassette leaked raw base64 media bytes: %s", cassStr)
	}
	if !strings.Contains(cassStr, `"endpoint":"/v1/systemone"`) {
		t.Fatalf("expected sanitized path endpoint in cassette: %s", cassStr)
	}
	lines := strings.Split(strings.TrimSpace(cassStr), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 deduplicated lines (decide + rerank), got %d:\n%s", len(lines), cassStr)
	}

	// Replay with altered BaseURL/APIKey/MinConfidence succeeds completely offline.
	repClient := NewClient(5 * time.Second)
	if err := repClient.EnableReplay(cassettePath); err != nil {
		t.Fatalf("EnableReplay: %v", err)
	}
	defer func() { _ = repClient.Close() }()

	qsDiffMin := NewOrderedMap[Question]()
	minHigh := 0.99
	qsDiffMin.Set("ok", Question{Type: "noul", Instructions: "Looks valid?", MinConfidence: &minHigh})
	askReplay := ask
	askReplay.Questions = qsDiffMin
	targetReplay := config.ResolvedTarget{
		Model:   "clef-flash",
		BaseURL: "http://127.0.0.1:1",
		APIKey:  "completely-different-key",
		Wire:    "systemone",
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := repClient.Decide(context.Background(), targetReplay, askReplay)
			if err != nil {
				t.Errorf("concurrent replay failed: %v", err)
				return
			}
			ans, ok := got.Answers.Get("ok")
			if !ok || ans.Noul == nil || *ans.Noul != 0.85 {
				t.Errorf("unexpected replayed answer: %+v", ans)
				return
			}
			// Mutate returned slices to confirm each caller receives an isolated deep copy.
			got.Meta.Warnings = append(got.Meta.Warnings, "caller-mutation")
		}()
	}
	wg.Wait()

	// Rerank replay works offline.
	rrRep, err := repClient.Rerank(context.Background(), targetReplay, "q", []string{"alpha", "beta"}, nil, false)
	if err != nil || len(rrRep.Results) != 2 || rrRep.Results[0].Index != 1 {
		t.Fatalf("rerank replay failed: (%+v, %v)", rrRep, err)
	}

	// Tweak one word in state -> must return deterministic replay miss with zero network attempts.
	askMiss := askReplay
	askMiss.State = "deployment blocked"
	_, missErr := repClient.Decide(context.Background(), targetReplay, askMiss)
	if missErr == nil || !strings.Contains(missErr.Error(), "vcr replay miss for sha256:") {
		t.Fatalf("expected deterministic vcr replay miss error, got %v", missErr)
	}
	// Verify replayBlockedTransport blocks direct HTTP calls too.
	if _, listErr := repClient.ListModels(context.Background(), "http://127.0.0.1:1", ""); listErr == nil || !strings.Contains(listErr.Error(), "forbids outbound network") {
		t.Fatalf("expected replay transport guard to block outbound HTTP, got %v", listErr)
	}
}

func TestDiskCacheHitExpiryEvictionAndUncalibratedSkip(t *testing.T) {
	var upstreamCalls atomic.Int64
	var returnUncalibrated atomic.Bool
	var returnServerError atomic.Bool
	prob := 0.88

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		if returnServerError.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"boom"}}`))
			return
		}
		if returnUncalibrated.Load() {
			w.Header().Set("x-roundhouse-warning", "uncalibrated")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "clef-flash",
			"answers": map[string]any{"ok": map[string]any{"type": "noul", "noul": prob}},
			"usage":   map[string]int64{"input_tokens": 10},
		})
	}))
	defer srv.Close()

	cacheDir := filepath.Join(t.TempDir(), "cache")
	client := NewClient(5 * time.Second)
	client.MaxRetries = 0
	if err := client.EnableCache(cacheDir, 10*time.Minute, 256<<20); err != nil {
		t.Fatalf("EnableCache: %v", err)
	}
	defer func() { _ = client.Close() }()

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	client.Cache.now = func() time.Time { return now }

	qs := NewOrderedMap[Question]()
	qs.Set("ok", Question{Type: "noul", Instructions: "Valid?"})
	target := config.ResolvedTarget{
		Model:   "clef-flash",
		BaseURL: srv.URL,
		APIKey:  "secret-cache-key",
		Wire:    "systemone",
	}
	ask := Ask{Model: "clef-flash", State: "item-1", HasState: true, Questions: qs}

	// 1. First call misses cache, writes calibrated response.
	r1, err := client.Decide(context.Background(), target, ask)
	if err != nil {
		t.Fatalf("first Decide: %v", err)
	}
	if r1.Meta.CacheHit || upstreamCalls.Load() != 1 {
		t.Fatalf("expected cache miss on call 1, hit=%t calls=%d", r1.Meta.CacheHit, upstreamCalls.Load())
	}

	// 2. Second call hits disk cache with zero upstream call.
	r2, err := client.Decide(context.Background(), target, ask)
	if err != nil {
		t.Fatalf("second Decide: %v", err)
	}
	if !r2.Meta.CacheHit || upstreamCalls.Load() != 1 {
		t.Fatalf("expected cache hit on call 2, hit=%t calls=%d", r2.Meta.CacheHit, upstreamCalls.Load())
	}

	// Verify cached file leaks no secrets/host.
	entries, err := os.ReadDir(cacheDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 cache entry, got %d err=%v", len(entries), err)
	}
	rawCached, _ := os.ReadFile(filepath.Join(cacheDir, entries[0].Name()))
	if strings.Contains(string(rawCached), "secret-cache-key") || strings.Contains(string(rawCached), strings.TrimPrefix(srv.URL, "http://")) {
		t.Fatalf("cache file leaked secret/host: %s", rawCached)
	}

	// 3. TTL expiration triggers fresh upstream call.
	now = now.Add(11 * time.Minute)
	r3, err := client.Decide(context.Background(), target, ask)
	if err != nil {
		t.Fatalf("post-TTL Decide: %v", err)
	}
	if r3.Meta.CacheHit || upstreamCalls.Load() != 2 {
		t.Fatalf("expected expired cache miss, hit=%t calls=%d", r3.Meta.CacheHit, upstreamCalls.Load())
	}

	// 4. Uncalibrated replies must NOT be cached.
	returnUncalibrated.Store(true)
	askUncal := Ask{Model: "clef-flash", State: "uncal-item", HasState: true, Questions: qs}
	r4, err := client.Decide(context.Background(), target, askUncal)
	if err != nil || r4.Meta.Calibrated {
		t.Fatalf("expected uncalibrated reply, r4=%+v err=%v", r4, err)
	}
	r5, err := client.Decide(context.Background(), target, askUncal)
	if err != nil || r5.Meta.CacheHit || upstreamCalls.Load() != 4 {
		t.Fatalf("expected uncalibrated call to remain uncached, hit=%t calls=%d err=%v", r5.Meta.CacheHit, upstreamCalls.Load(), err)
	}
	returnUncalibrated.Store(false)

	// 5. HTTP 500 error must NOT be cached.
	returnServerError.Store(true)
	askErr := Ask{Model: "clef-flash", State: "err-item", HasState: true, Questions: qs}
	if _, err := client.Decide(context.Background(), target, askErr); err == nil {
		t.Fatal("expected HTTP 500 error")
	}
	returnServerError.Store(false)
	rAfterErr, err := client.Decide(context.Background(), target, askErr)
	if err != nil || rAfterErr.Meta.CacheHit {
		t.Fatalf("expected no cached failure entry, hit=%t err=%v", rAfterErr.Meta.CacheHit, err)
	}
}

func TestDiskCacheMaxBytesEviction(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	dir := filepath.Join(t.TempDir(), "bounded-cache")

	// Estimate entry size by putting one sample in a generous cache first.
	sample, err := NewDiskCache(filepath.Join(t.TempDir(), "probe"), time.Hour, 1024*1024)
	if err != nil {
		t.Fatal(err)
	}
	sample.now = func() time.Time { return now }

	mkReply := func(p float64) Reply {
		ans := NewOrderedMap[Answer]()
		ans.Set("ok", Answer{Type: "noul", Noul: &p})
		return Reply{
			Model:   "clef-flash",
			Answers: ans,
			Meta:    ReplyMeta{Wire: "systemone", Endpoint: "/v1/systemone", Calibrated: true},
		}
	}
	q := NewOrderedMap[Question]()
	q.Set("ok", Question{Type: "noul", Instructions: "OK?"})
	target := config.ResolvedTarget{Model: "clef-flash", Wire: "systemone"}

	dig1, _, _ := ComputeDecideDigest(target, Ask{Model: "clef-flash", State: "s1", HasState: true, Questions: q})
	dig2, _, _ := ComputeDecideDigest(target, Ask{Model: "clef-flash", State: "s2", HasState: true, Questions: q})
	if err := sample.PutDecide(dig1, mkReply(0.8)); err != nil {
		t.Fatal(err)
	}
	entryName, _ := cacheFileName(dig1)
	info, err := sample.root.Stat(entryName)
	_ = sample.Close()
	if err != nil {
		t.Fatal(err)
	}
	singleSize := info.Size()

	// Budget holds 1.5x one entry so inserting dig2 evicts oldest dig1 cleanly.
	bounded, err := NewDiskCache(dir, time.Hour, singleSize+singleSize/2)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bounded.Close() }()
	bounded.now = func() time.Time { return now }

	if err := bounded.PutDecide(dig1, mkReply(0.8)); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Second)
	if err := bounded.PutDecide(dig2, mkReply(0.9)); err != nil {
		t.Fatal(err)
	}

	if _, ok := bounded.GetDecide(dig1); ok {
		t.Fatal("expected oldest entry dig1 to be evicted when max_bytes exceeded")
	}
	if _, ok := bounded.GetDecide(dig2); !ok {
		t.Fatal("expected newest entry dig2 to remain cached")
	}

	// Corrupted cache entry fails safely and removes corrupt file rather than crashing.
	name2, _ := cacheFileName(dig2)
	if err := bounded.root.WriteFile(name2, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := bounded.GetDecide(dig2); ok {
		t.Fatal("expected corrupted cache entry to miss")
	}
}

func TestRerankFallbackVCRAndCache(t *testing.T) {
	var upstreamCalls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/rerank" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"no rerank"}}`))
			return
		}
		if r.URL.Path == "/v1/systemone" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "clef-flash",
				"answers": map[string]any{
					"d0": map[string]any{"type": "noul", "noul": 0.25},
					"d1": map[string]any{"type": "noul", "noul": 0.90},
				},
				"usage": map[string]int64{"input_tokens": 20},
			})
			return
		}
		http.NotFound(w, r)
	}))

	dir := t.TempDir()
	cassettePath := filepath.Join(dir, "rerank-fallback.jsonl")
	target := config.ResolvedTarget{
		Model:   "clef-flash",
		BaseURL: srv.URL,
		APIKey:  "k",
		Wire:    "systemone",
	}

	// Record fallback rerank: must store exactly 1 top-level "rerank" cassette line.
	rec := NewClient(5 * time.Second)
	if err := rec.EnableRecord(cassettePath); err != nil {
		t.Fatal(err)
	}
	rr, err := rec.Rerank(context.Background(), target, "find best", []string{"first", "second"}, nil, true)
	if err != nil {
		t.Fatalf("record fallback Rerank: %v", err)
	}
	if len(rr.Results) != 2 || rr.Results[0].Index != 1 {
		t.Fatalf("unexpected fallback rerank order: %+v", rr.Results)
	}
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(cassettePath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], `"op":"rerank"`) {
		t.Fatalf("expected exactly 1 rerank cassette line, got %d:\n%s", len(lines), raw)
	}

	// Cache hit on fallback rerank avoids further upstream hits.
	cached := NewClient(5 * time.Second)
	if err := cached.EnableCache(filepath.Join(dir, "cache"), time.Hour, 1024*1024); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cached.Close() }()
	if _, err := cached.Rerank(context.Background(), target, "find best", []string{"first", "second"}, nil, true); err != nil {
		t.Fatal(err)
	}
	beforeSecond := upstreamCalls.Load()
	rHit, err := cached.Rerank(context.Background(), target, "find best", []string{"first", "second"}, nil, true)
	if err != nil || !rHit.Meta.CacheHit || upstreamCalls.Load() != beforeSecond {
		t.Fatalf("expected rerank cache hit, hit=%t calls=%d before=%d err=%v", rHit.Meta.CacheHit, upstreamCalls.Load(), beforeSecond, err)
	}

	// Replay works offline after server shutdown.
	srv.Close()
	rep := NewClient(5 * time.Second)
	if err := rep.EnableReplay(cassettePath); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rep.Close() }()
	rRep, err := rep.Rerank(context.Background(), target, "find best", []string{"first", "second"}, nil, true)
	if err != nil || len(rRep.Results) != 2 || rRep.Results[0].Document != "second" {
		t.Fatalf("offline fallback rerank replay failed: %+v err=%v", rRep, err)
	}
}

func TestMultiChunkRerankFallbackUncalibratedNotCached(t *testing.T) {
	var chunkIdx atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/rerank" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"no rerank"}}`))
			return
		}
		call := chunkIdx.Add(1)
		if call == 1 {
			w.Header().Set("x-roundhouse-warning", "uncalibrated")
		}
		var req struct {
			Questions map[string]any `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ans := make(map[string]any, len(req.Questions))
		for k := range req.Questions {
			ans[k] = map[string]any{"type": "noul", "noul": 0.7}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"model": "clef-flash", "answers": ans})
	}))
	defer srv.Close()

	docs := make([]string, rerankChunkSize+1)
	for i := range docs {
		docs[i] = "doc"
	}

	client := NewClient(5 * time.Second)
	if err := client.EnableCache(filepath.Join(t.TempDir(), "cache"), time.Hour, 1024*1024); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	target := config.ResolvedTarget{Model: "clef-flash", BaseURL: srv.URL, Wire: "systemone"}
	r1, err := client.Rerank(context.Background(), target, "q", docs, nil, false)
	if err != nil || r1.Meta.Calibrated {
		t.Fatalf("expected uncalibrated multi-chunk fallback result, cal=%t err=%v", r1.Meta.Calibrated, err)
	}
	r2, err := client.Rerank(context.Background(), target, "q", docs, nil, false)
	if err != nil || r2.Meta.CacheHit {
		t.Fatalf("expected uncalibrated multi-chunk fallback not to cache, hit=%t err=%v", r2.Meta.CacheHit, err)
	}
}
