package wire

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/roundhouse-is/what-if/internal/config"
)

func TestWireClientObserverHooksAndTraceparent(t *testing.T) {
	var attempts atomic.Int32
	var mu sync.Mutex
	var gotTP string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k := range r.Header {
			if len(k) >= 12 && k[:12] == "X-Roundhouse" {
				t.Fatalf("forbidden custom header %q sent upstream", k)
			}
		}
		mu.Lock()
		gotTP = r.Header.Get("Traceparent")
		mu.Unlock()

		if attempts.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limit"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "m",
			"answers": map[string]any{
				"ok": map[string]any{"type": "noul", "noul": 0.9},
			},
		})
	}))
	defer srv.Close()

	var (
		cacheEvents  []string
		upstreamWire string
		upstreamTier string
		gotRetries   int
		gotStatus    int
		gotDur       time.Duration
	)
	const wantTP = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

	client := NewClient(5 * time.Second)
	if err := client.EnableCache(t.TempDir(), time.Minute, 1<<20); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	client.Observer = &ClientObserver{
		OnCacheEvent: func(ev string) { cacheEvents = append(cacheEvents, ev) },
		StartUpstreamSpan: func(ctx context.Context, wireName, tier string) (context.Context, func(time.Duration, int, int, error)) {
			upstreamWire = wireName
			upstreamTier = tier
			return ctx, func(dur time.Duration, retries, statusCode int, _ error) {
				gotDur = dur
				gotRetries = retries
				gotStatus = statusCode
			}
		},
		Traceparent: func(_ context.Context) string { return wantTP },
	}

	qs := NewOrderedMap[Question]()
	qs.Set("ok", Question{Type: "noul", Instructions: "OK?"})
	target := config.ResolvedTarget{
		Model:   "m",
		Tier:    "fast",
		BaseURL: srv.URL,
		Wire:    "systemone",
	}
	ask := Ask{Model: "m", State: "hi", HasState: true, Questions: qs}

	if _, err := client.Decide(context.Background(), target, ask); err != nil {
		t.Fatalf("first Decide failed: %v", err)
	}
	if _, err := client.Decide(context.Background(), target, ask); err != nil {
		t.Fatalf("second Decide failed: %v", err)
	}

	mu.Lock()
	seenTP := gotTP
	mu.Unlock()
	if seenTP != wantTP {
		t.Fatalf("upstream Traceparent = %q, want %q", seenTP, wantTP)
	}
	if upstreamWire != "systemone" || upstreamTier != "fast" || gotRetries != 1 || gotStatus != http.StatusOK || gotDur <= 0 {
		t.Fatalf("unexpected upstream observer metrics: wire=%s tier=%s retries=%d status=%d dur=%v", upstreamWire, upstreamTier, gotRetries, gotStatus, gotDur)
	}
	if len(cacheEvents) != 2 || cacheEvents[0] != "miss" || cacheEvents[1] != "hit" {
		t.Fatalf("unexpected cacheEvents: %v", cacheEvents)
	}
}
