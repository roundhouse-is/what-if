package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRegistryBoundedLabelsAndPrometheusFormat(t *testing.T) {
	reg := NewRegistry()
	conf := 0.88
	margin := 0.22

	reg.RecordRequest("decide", "custom-model-xyz", nil)
	reg.RecordRequest("decide", "quorum", nil)
	reg.RecordRequest("what_if", "fast", errors.New("boom"))
	reg.RecordAnswer("custom-model-xyz", "confident", &conf, &margin)
	reg.RecordAnswer("quorum", "confident", &conf, &margin)
	reg.RecordAnswer("fast", "skipped", &conf, &margin)
	reg.RecordUpstream("systemone", "fast", 150*time.Millisecond, 2)
	reg.RecordCacheEvent("hit")
	reg.AddOTLPDropped(3)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/_/metrics", nil)
	reg.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain; version=0.0.4") {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("unexpected Cache-Control: %q", cc)
	}
	body := rec.Body.String()
	if strings.Contains(body, "custom-model-xyz") {
		t.Fatalf("raw model ID leaked into metric labels:\n%s", body)
	}
	for _, want := range []string{
		`whatif_requests_total{op="decide",tier="raw",status="ok"} 1`,
		`whatif_requests_total{op="decide",tier="quorum",status="ok"} 1`,
		`whatif_requests_total{op="what_if",tier="fast",status="error"} 1`,
		`whatif_answers_total{tier="raw",outcome="confident"} 1`,
		`whatif_answers_total{tier="quorum",outcome="confident"} 1`,
		`whatif_answers_total{tier="fast",outcome="skipped"} 1`,
		`whatif_confidence_count{tier="raw"} 1`,
		`whatif_confidence_bucket{tier="raw",le="0.9"} 1`,
		`whatif_confidence_bucket{tier="raw",le="+Inf"} 1`,
		`whatif_top2_margin_count{tier="raw"} 1`,
		`whatif_upstream_duration_seconds_bucket{wire="systemone",tier="fast",le="0.25"} 1`,
		`whatif_upstream_retries_total{wire="systemone"} 2`,
		`whatif_cache_events_total{event="hit"} 1`,
		`whatif_otlp_spans_dropped_total 3`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in metrics output:\n%s", want, body)
		}
	}
	// Skipped answer must not populate confidence/margin series for fast tier.
	if strings.Contains(body, `whatif_confidence_count{tier="fast"}`) {
		t.Fatalf("skipped answer should not populate whatif_confidence histogram:\n%s", body)
	}
}

func TestTraceparentParseAndOTLPBatchExport(t *testing.T) {
	inHeader := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	sc, ok := ParseTraceparent(inHeader)
	if !ok || !sc.Sampled || sc.Header() != inHeader {
		t.Fatalf("unexpected parsed SpanContext: ok=%t sc=%+v", ok, sc)
	}
	for _, bad := range []string{
		"",
		"00-00000000000000000000000000000000-00f067aa0ba902b7-01",
		"00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01",
		"ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"00-nothex-00f067aa0ba902b7-01",
	} {
		if _, ok := ParseTraceparent(bad); ok {
			t.Fatalf("expected invalid traceparent %q to fail", bad)
		}
	}

	var mu sync.Mutex
	var exports []otlpExportRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/collector/v1/traces" {
			http.NotFound(w, r)
			return
		}
		var doc otlpExportRequest
		if err := json.NewDecoder(r.Body).Decode(&doc); err != nil {
			t.Fatalf("decode OTLP payload: %v", err)
		}
		mu.Lock()
		exports = append(exports, doc)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	reg := NewRegistry()
	tr, err := NewTracer(srv.URL+"/collector", "test-v1", func() { reg.AddOTLPDropped(1) })
	if err != nil {
		t.Fatalf("NewTracer: %v", err)
	}

	ctx := WithIncomingTraceparent(context.Background(), inHeader)
	childCtx, endRoot := StartChildSpan(ctx, tr, "whatif.decide", SpanKindServer, true, StringAttr("whatif.op", "decide"))
	childTP := TraceparentFromContext(childCtx)
	if !strings.HasPrefix(childTP, "00-4bf92f3577b34da6a3ce929d0e0e4736-") || childTP == inHeader {
		t.Fatalf("unexpected child traceparent: %q", childTP)
	}
	_, endClient := StartChildSpan(childCtx, tr, "upstream.systemone", SpanKindClient, true, Int64Attr("whatif.retries", 1))
	endClient("")
	endRoot("upstream failed")

	shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := tr.Shutdown(shutCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(exports) != 1 || len(exports[0].ResourceSpans) != 1 || len(exports[0].ResourceSpans[0].ScopeSpans) != 1 {
		t.Fatalf("unexpected OTLP export shape: %+v", exports)
	}
	spans := exports[0].ResourceSpans[0].ScopeSpans[0].Spans
	if len(spans) != 2 {
		t.Fatalf("expected 2 spans flushed on Shutdown, got %d", len(spans))
	}
	if spans[1].TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" || spans[1].ParentSpanID != "00f067aa0ba902b7" {
		t.Fatalf("unexpected parent trace linkage: %+v", spans[1])
	}
	if spans[0].ParentSpanID != spans[1].SpanID {
		t.Fatalf("expected client span parent %s == root span %s", spans[0].ParentSpanID, spans[1].SpanID)
	}
	if spans[1].Status.Code != 2 {
		t.Fatalf("expected root span error status code=2, got %+v", spans[1].Status)
	}

	// Post-shutdown enqueue increments dropped counter without blocking.
	tr.enqueue(otlpSpan{Name: "late"})
	if tr.Dropped() != 1 {
		t.Fatalf("expected 1 dropped span after shutdown, got %d", tr.Dropped())
	}
}

func TestTracerQueueOverflowIncrementsDropped(t *testing.T) {
	gate := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-gate
		w.WriteHeader(http.StatusOK)
	}))
	defer func() {
		close(gate)
		srv.Close()
	}()

	reg := NewRegistry()
	tr, err := NewTracer(srv.URL, "test", func() { reg.AddOTLPDropped(1) })
	if err != nil {
		t.Fatal(err)
	}

	for range otlpQueueCap + 128 {
		tr.enqueue(otlpSpan{TraceID: "4bf92f3577b34da6a3ce929d0e0e4736", SpanID: "00f067aa0ba902b7", Name: "burst"})
	}
	if tr.Dropped() == 0 || reg.otlpDropped.Load() == 0 {
		t.Fatalf("expected non-zero dropped count on queue overflow, got tracer=%d reg=%d", tr.Dropped(), reg.otlpDropped.Load())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_ = tr.Shutdown(ctx)
}
