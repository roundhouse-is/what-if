package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/decide"
)

func TestHTTPMetricsAuthOTLPAndTraceparent(t *testing.T) {
	var upstreamAttempts atomic.Int32
	var mu sync.Mutex
	var seenTraceparent string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenTraceparent = r.Header.Get("Traceparent")
		mu.Unlock()

		if upstreamAttempts.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"slow down"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "clef-flash",
			"answers": map[string]any{
				"safe": map[string]any{"type": "noul", "noul": 0.91},
			},
		})
	}))
	defer upstream.Close()

	var otlpMu sync.Mutex
	var otlpBodies []string
	otlpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		otlpMu.Lock()
		otlpBodies = append(otlpBodies, string(b))
		otlpMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer otlpSrv.Close()

	// 1. Default metrics_enabled=false -> 404.
	defaultCfg := config.Default()
	defaultTS := httptest.NewServer(NewHTTPHandler(decide.NewService(defaultCfg)))
	defer defaultTS.Close()
	resp404, err := http.Get(defaultTS.URL + "/_/metrics")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp404.Body.Close()
	if resp404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 when metrics_enabled=false, got %d", resp404.StatusCode)
	}

	// 2. Auth-guarded /_/metrics (metrics_enabled=true, metrics_public=false, server_token set).
	const token = "metrics-bearer-secret"
	cfg := config.Default()
	cfg.BaseURL = upstream.URL
	cfg.Wire = "systemone"
	cfg.ServerToken = token
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	cfg.Telemetry.MetricsEnabled = true
	cfg.Telemetry.MetricsPublic = false
	cfg.Telemetry.OTLPEndpoint = otlpSrv.URL
	cfg.Telemetry.PropagateTraceparent = true

	svc := decide.NewService(cfg)
	if err := svc.InitObservability(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	ts := httptest.NewServer(NewHTTPHandler(svc))
	t.Cleanup(ts.Close)

	unauthResp, err := http.Get(ts.URL + "/_/metrics")
	if err != nil {
		t.Fatal(err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated /_/metrics, got %d", unauthResp.StatusCode)
	}

	// Perform decide over HTTP MCP carrying incoming Traceparent.
	const incomingTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	const incomingTP = "00-" + incomingTraceID + "-00f067aa0ba902b7-01"
	sess := connectHTTPClient(t, ts.URL+"/_/mcp", map[string]string{
		"Authorization": "Bearer " + token,
		"Traceparent":   incomingTP,
	})
	callRes, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"state":     "deploy patch",
			"questions": map[string]any{"safe": map[string]any{"type": "noul", "instructions": "Safe?"}},
		},
	})
	if err != nil || callRes.IsError {
		t.Fatalf("decide over HTTP failed: err=%v text=%s", err, toolText(callRes))
	}
	_ = sess.Close()

	// Verify upstream received propagated traceparent sharing incoming TraceID.
	mu.Lock()
	gotTP := seenTraceparent
	mu.Unlock()
	if !strings.HasPrefix(gotTP, "00-"+incomingTraceID+"-") || gotTP == incomingTP {
		t.Fatalf("expected upstream Traceparent sharing trace ID %s with fresh child span ID, got %q", incomingTraceID, gotTP)
	}

	// Authenticated /_/metrics scrape succeeds with Prometheus 0.0.4 data.
	authReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/_/metrics", nil)
	authReq.Header.Set("Authorization", "Bearer "+token)
	authResp, err := http.DefaultClient.Do(authReq)
	if err != nil {
		t.Fatal(err)
	}
	metricsBytes, _ := io.ReadAll(authResp.Body)
	_ = authResp.Body.Close()
	metricsBody := string(metricsBytes)
	if authResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on authenticated /_/metrics, got %d (%s)", authResp.StatusCode, metricsBody)
	}
	for _, want := range []string{
		`whatif_requests_total{op="decide",tier="fast",status="ok"} 1`,
		`whatif_answers_total{tier="fast",outcome="confident"} 1`,
		`whatif_upstream_retries_total{wire="systemone"} 1`,
		`whatif_otlp_spans_dropped_total 0`,
	} {
		if !strings.Contains(metricsBody, want) {
			t.Fatalf("missing %q in /_/metrics:\n%s", want, metricsBody)
		}
	}

	// Close service and verify OTLP spans flushed cleanly to collector.
	if err := svc.Close(); err != nil {
		t.Fatalf("svc.Close: %v", err)
	}
	otlpMu.Lock()
	joinedOTLP := strings.Join(otlpBodies, "\n")
	otlpMu.Unlock()
	if !strings.Contains(joinedOTLP, incomingTraceID) || !strings.Contains(joinedOTLP, "whatif.decide") || !strings.Contains(joinedOTLP, "upstream.systemone") {
		t.Fatalf("expected OTLP spans with traceID and upstream child span, got: %s", joinedOTLP)
	}

	// 3. metrics_public=true allows unauthenticated /_/metrics even with server_token set.
	pubCfg := config.Default()
	pubCfg.ServerToken = token
	pubCfg.Telemetry.MetricsEnabled = true
	pubCfg.Telemetry.MetricsPublic = true
	pubTS := httptest.NewServer(NewHTTPHandler(decide.NewService(pubCfg)))
	defer pubTS.Close()

	pubResp, err := http.Get(pubTS.URL + "/_/metrics")
	if err != nil {
		t.Fatal(err)
	}
	_ = pubResp.Body.Close()
	if pubResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for unauthenticated public /_/metrics, got %d", pubResp.StatusCode)
	}
}
