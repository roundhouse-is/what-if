package telemetry

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	otlpQueueCap      = 1024
	otlpBatchSize     = 64
	otlpFlushInterval = 5 * time.Second
	otlpPostTimeout   = 5 * time.Second
)

// SpanKind aligns with OpenTelemetry OTLP SpanKind enum values.
type SpanKind int

const (
	SpanKindInternal SpanKind = 1
	SpanKindServer   SpanKind = 2
	SpanKindClient   SpanKind = 3
)

// SpanAttr represents a typed, secret-free OTLP span attribute.
type SpanAttr struct {
	Key   string
	Value any
}

// StringAttr builds a string OTLP attribute.
func StringAttr(key, val string) SpanAttr { return SpanAttr{Key: key, Value: val} }

// Int64Attr builds an int64 OTLP attribute.
func Int64Attr(key string, val int64) SpanAttr { return SpanAttr{Key: key, Value: val} }

// BoolAttr builds a boolean OTLP attribute.
func BoolAttr(key string, val bool) SpanAttr { return SpanAttr{Key: key, Value: val} }

// Float64Attr builds a float64 OTLP attribute.
func Float64Attr(key string, val float64) SpanAttr { return SpanAttr{Key: key, Value: val} }

// SpanContext identifies an active W3C traceparent span carried in context.
type SpanContext struct {
	TraceID [16]byte
	SpanID  [8]byte
	Sampled bool
	Valid   bool
}

type spanContextKey struct{}

// WithSpanContext returns a child context carrying sc.
func WithSpanContext(ctx context.Context, sc SpanContext) context.Context {
	return context.WithValue(ctx, spanContextKey{}, sc)
}

// SpanContextFromContext returns any active SpanContext stored in ctx.
func SpanContextFromContext(ctx context.Context) (SpanContext, bool) {
	if ctx == nil {
		return SpanContext{}, false
	}
	sc, ok := ctx.Value(spanContextKey{}).(SpanContext)
	return sc, ok && sc.Valid
}

// ParseTraceparent parses a W3C traceparent header value ("00-<32hex>-<16hex>-<2hex>").
func ParseTraceparent(header string) (SpanContext, bool) {
	trimmed := strings.ToLower(strings.TrimSpace(header))
	if len(trimmed) != 55 {
		return SpanContext{}, false
	}
	parts := strings.Split(trimmed, "-")
	if len(parts) != 4 || parts[0] != "00" || len(parts[1]) != 32 || len(parts[2]) != 16 || len(parts[3]) != 2 {
		return SpanContext{}, false
	}
	traceBytes, err := hex.DecodeString(parts[1])
	if err != nil || len(traceBytes) != 16 || isAllZero(traceBytes) {
		return SpanContext{}, false
	}
	spanBytes, err := hex.DecodeString(parts[2])
	if err != nil || len(spanBytes) != 8 || isAllZero(spanBytes) {
		return SpanContext{}, false
	}
	flags, err := hex.DecodeString(parts[3])
	if err != nil || len(flags) != 1 {
		return SpanContext{}, false
	}

	var sc SpanContext
	copy(sc.TraceID[:], traceBytes)
	copy(sc.SpanID[:], spanBytes)
	sc.Sampled = (flags[0] & 0x01) == 0x01
	sc.Valid = true
	return sc, true
}

// Header formats sc as a standard W3C traceparent value.
func (sc SpanContext) Header() string {
	if !sc.Valid {
		return ""
	}
	flags := "00"
	if sc.Sampled {
		flags = "01"
	}
	return fmt.Sprintf("00-%s-%s-%s", hex.EncodeToString(sc.TraceID[:]), hex.EncodeToString(sc.SpanID[:]), flags)
}

// WithIncomingTraceparent attaches a parsed W3C traceparent header onto ctx when valid.
func WithIncomingTraceparent(ctx context.Context, rawHeader string) context.Context {
	sc, ok := ParseTraceparent(rawHeader)
	if !ok {
		return ctx
	}
	return WithSpanContext(ctx, sc)
}

// TraceparentFromContext formats the active SpanContext from ctx, or returns "" if absent.
func TraceparentFromContext(ctx context.Context) string {
	sc, ok := SpanContextFromContext(ctx)
	if !ok {
		return ""
	}
	return sc.Header()
}

func isAllZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

func newRandomID(dst []byte) {
	_, _ = rand.Read(dst)
	if isAllZero(dst) {
		dst[len(dst)-1] = 1
	}
}

// Tracer asynchronously batches spans and exports OTLP/HTTP JSON to an endpoint.
type Tracer struct {
	endpoint       string
	serviceVersion string
	httpClient     *http.Client
	queue          chan otlpSpan
	onDrop         func()
	dropped        atomic.Uint64

	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}

	mu     sync.RWMutex
	closed bool
}

// NewTracer starts an async OTLP/HTTP JSON tracer sending batches to <endpoint>/v1/traces.
func NewTracer(endpoint, serviceVersion string, onDrop func()) (*Tracer, error) {
	ep := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if ep == "" {
		return nil, errors.New("otlp_endpoint must not be empty")
	}
	if !strings.HasSuffix(ep, "/v1/traces") {
		ep += "/v1/traces"
	}
	t := &Tracer{
		endpoint:       ep,
		serviceVersion: serviceVersion,
		httpClient:     &http.Client{Timeout: otlpPostTimeout},
		queue:          make(chan otlpSpan, otlpQueueCap),
		onDrop:         onDrop,
		stopCh:         make(chan struct{}),
		doneCh:         make(chan struct{}),
	}
	go t.run()
	return t, nil
}

// Dropped returns the number of spans dropped due to a full queue or post-shutdown calls.
func (t *Tracer) Dropped() uint64 {
	if t == nil {
		return 0
	}
	return t.dropped.Load()
}

// StartChildSpan starts a child SpanContext in ctx without requiring an active Tracer when propagateOnly is needed.
func StartChildSpan(ctx context.Context, tracer *Tracer, name string, kind SpanKind, propagate bool, attrs ...SpanAttr) (context.Context, func(statusErr string, extraAttrs ...SpanAttr)) {
	parent, hasParent := SpanContextFromContext(ctx)
	if tracer == nil && !propagate && !hasParent {
		return ctx, func(string, ...SpanAttr) {}
	}

	var sc SpanContext
	var parentSpanHex string
	if hasParent {
		sc.TraceID = parent.TraceID
		sc.Sampled = parent.Sampled
		parentSpanHex = hex.EncodeToString(parent.SpanID[:])
	} else {
		newRandomID(sc.TraceID[:])
		sc.Sampled = true
	}
	newRandomID(sc.SpanID[:])
	sc.Valid = true

	childCtx := WithSpanContext(ctx, sc)
	if tracer == nil || !sc.Sampled {
		return childCtx, func(string, ...SpanAttr) {}
	}

	started := time.Now()
	traceHex := hex.EncodeToString(sc.TraceID[:])
	spanHex := hex.EncodeToString(sc.SpanID[:])

	return childCtx, func(statusErr string, extraAttrs ...SpanAttr) {
		ended := time.Now()
		allAttrs := make([]otlpAttribute, 0, len(attrs)+len(extraAttrs))
		for _, a := range attrs {
			allAttrs = append(allAttrs, encodeOTLPAttr(a))
		}
		for _, a := range extraAttrs {
			allAttrs = append(allAttrs, encodeOTLPAttr(a))
		}
		status := otlpStatus{Code: 1}
		if statusErr != "" {
			status = otlpStatus{Code: 2, Message: truncateStatus(statusErr)}
		}
		tracer.enqueue(otlpSpan{
			TraceID:           traceHex,
			SpanID:            spanHex,
			ParentSpanID:      parentSpanHex,
			Name:              name,
			Kind:              int(kind),
			StartTimeUnixNano: strconv.FormatInt(started.UnixNano(), 10),
			EndTimeUnixNano:   strconv.FormatInt(ended.UnixNano(), 10),
			Attributes:        allAttrs,
			Status:            status,
		})
	}
}

func (t *Tracer) enqueue(span otlpSpan) {
	t.mu.RLock()
	closed := t.closed
	if !closed {
		select {
		case t.queue <- span:
		default:
			t.recordDrop()
		}
	} else {
		t.recordDrop()
	}
	t.mu.RUnlock()
}

func (t *Tracer) recordDrop() {
	t.dropped.Add(1)
	if t.onDrop != nil {
		t.onDrop()
	}
}

func (t *Tracer) run() {
	defer close(t.doneCh)
	ticker := time.NewTicker(otlpFlushInterval)
	defer ticker.Stop()

	batch := make([]otlpSpan, 0, otlpBatchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		t.exportBatch(batch)
		batch = make([]otlpSpan, 0, otlpBatchSize)
	}

	for {
		select {
		case s := <-t.queue:
			batch = append(batch, s)
			if len(batch) >= otlpBatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-t.stopCh:
			for {
				select {
				case s := <-t.queue:
					batch = append(batch, s)
					if len(batch) >= otlpBatchSize {
						flush()
					}
				default:
					flush()
					return
				}
			}
		}
	}
}

// Shutdown flushes queued spans and terminates the exporter goroutine until ctx expires.
func (t *Tracer) Shutdown(ctx context.Context) error {
	if t == nil {
		return nil
	}
	t.stopOnce.Do(func() {
		t.mu.Lock()
		t.closed = true
		close(t.stopCh)
		t.mu.Unlock()
	})
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-t.doneCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (t *Tracer) exportBatch(spans []otlpSpan) {
	payload := otlpExportRequest{
		ResourceSpans: []otlpResourceSpans{
			{
				Resource: otlpResource{
					Attributes: []otlpAttribute{
						{Key: "service.name", Value: otlpAnyValue{StringValue: "what-if"}},
						{Key: "service.version", Value: otlpAnyValue{StringValue: t.serviceVersion}},
					},
				},
				ScopeSpans: []otlpScopeSpans{
					{
						Scope: otlpScope{
							Name:    "github.com/roundhouse-is/what-if/internal/telemetry",
							Version: t.serviceVersion,
						},
						Spans: spans,
					},
				},
			},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), otlpPostTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.httpClient.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
}

func truncateStatus(msg string) string {
	if len(msg) <= 256 {
		return msg
	}
	return msg[:253] + "..."
}

func encodeOTLPAttr(a SpanAttr) otlpAttribute {
	switch v := a.Value.(type) {
	case string:
		return otlpAttribute{Key: a.Key, Value: otlpAnyValue{StringValue: v}}
	case int:
		return otlpAttribute{Key: a.Key, Value: otlpAnyValue{IntValue: strconv.Itoa(v)}}
	case int64:
		return otlpAttribute{Key: a.Key, Value: otlpAnyValue{IntValue: strconv.FormatInt(v, 10)}}
	case bool:
		b := v
		return otlpAttribute{Key: a.Key, Value: otlpAnyValue{BoolValue: &b}}
	case float64:
		f := v
		return otlpAttribute{Key: a.Key, Value: otlpAnyValue{DoubleValue: &f}}
	default:
		return otlpAttribute{Key: a.Key, Value: otlpAnyValue{StringValue: fmt.Sprint(v)}}
	}
}

type otlpExportRequest struct {
	ResourceSpans []otlpResourceSpans `json:"resourceSpans"`
}

type otlpResourceSpans struct {
	Resource   otlpResource     `json:"resource"`
	ScopeSpans []otlpScopeSpans `json:"scopeSpans"`
}

type otlpResource struct {
	Attributes []otlpAttribute `json:"attributes"`
}

type otlpScopeSpans struct {
	Scope otlpScope  `json:"scope"`
	Spans []otlpSpan `json:"spans"`
}

type otlpScope struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

type otlpSpan struct {
	TraceID           string          `json:"traceId"`
	SpanID            string          `json:"spanId"`
	ParentSpanID      string          `json:"parentSpanId,omitempty"`
	Name              string          `json:"name"`
	Kind              int             `json:"kind"`
	StartTimeUnixNano string          `json:"startTimeUnixNano"`
	EndTimeUnixNano   string          `json:"endTimeUnixNano"`
	Attributes        []otlpAttribute `json:"attributes,omitempty"`
	Status            otlpStatus      `json:"status"`
}

type otlpAttribute struct {
	Key   string       `json:"key"`
	Value otlpAnyValue `json:"value"`
}

type otlpAnyValue struct {
	StringValue string   `json:"stringValue,omitempty"`
	IntValue    string   `json:"intValue,omitempty"`
	BoolValue   *bool    `json:"boolValue,omitempty"`
	DoubleValue *float64 `json:"doubleValue,omitempty"`
}

type otlpStatus struct {
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}
