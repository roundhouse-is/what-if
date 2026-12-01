package telemetry

import (
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	confidenceBounds = []float64{0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7, 0.8, 0.9, 0.95, 1.0}
	marginBounds     = []float64{0.02, 0.05, 0.1, 0.15, 0.25, 0.4, 0.6, 0.8, 1.0}
	latencyBounds    = []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0, 30.0}
)

type reqKey struct {
	op     string
	tier   string
	status string
}

type ansKey struct {
	tier    string
	outcome string
}

type wireTierKey struct {
	wire string
	tier string
}

type histogramState struct {
	buckets []uint64
	count   uint64
	sum     float64
}

func newHistogramState(boundCount int) *histogramState {
	return &histogramState{
		buckets: make([]uint64, boundCount+1),
	}
}

func (h *histogramState) observe(bounds []float64, val float64) {
	placed := false
	for i, b := range bounds {
		if val <= b {
			h.buckets[i]++
			placed = true
			break
		}
	}
	if !placed {
		h.buckets[len(bounds)]++
	}
	h.count++
	h.sum += val
}

// Registry records bounded-cardinality counters and histograms exposed at GET /_/metrics.
type Registry struct {
	mu               sync.Mutex
	requests         map[reqKey]uint64
	answers          map[ansKey]uint64
	upstreamRetries  map[string]uint64
	cacheEvents      map[string]uint64
	confidence       map[string]*histogramState
	top2Margin       map[string]*histogramState
	upstreamDuration map[wireTierKey]*histogramState
	otlpDropped      atomic.Uint64
}

// NewRegistry constructs an empty bounded-cardinality metrics registry.
func NewRegistry() *Registry {
	return &Registry{
		requests:         make(map[reqKey]uint64),
		answers:          make(map[ansKey]uint64),
		upstreamRetries:  make(map[string]uint64),
		cacheEvents:      make(map[string]uint64),
		confidence:       make(map[string]*histogramState),
		top2Margin:       make(map[string]*histogramState),
		upstreamDuration: make(map[wireTierKey]*histogramState),
	}
}

// NormalizeTierLabel bounds tier cardinality to fast, accurate, omni, quorum, default, or raw.
func NormalizeTierLabel(tier string) string {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "fast":
		return "fast"
	case "accurate":
		return "accurate"
	case "omni":
		return "omni"
	case "quorum":
		return "quorum"
	case "":
		return "default"
	default:
		return "raw"
	}
}

// NormalizeOpLabel bounds operation cardinality.
func NormalizeOpLabel(op string) string {
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "decide":
		return "decide"
	case "decide_batch":
		return "decide_batch"
	case "what_if":
		return "what_if"
	case "rerank":
		return "rerank"
	default:
		return "other"
	}
}

// NormalizeWireLabel bounds wire adapter cardinality.
func NormalizeWireLabel(wireName string) string {
	switch strings.ToLower(strings.TrimSpace(wireName)) {
	case "systemone":
		return "systemone"
	case "openai":
		return "openai"
	case "openrouter":
		return "openrouter"
	case "liquid":
		return "liquid"
	case "quorum":
		return "quorum"
	case "rerank":
		return "rerank"
	case "models":
		return "models"
	default:
		return "unknown"
	}
}

func normalizeOutcomeLabel(outcome string) string {
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case "confident":
		return "confident"
	case "uncertain":
		return "uncertain"
	case "refused":
		return "refused"
	case "skipped":
		return "skipped"
	default:
		return "uncertain"
	}
}

func normalizeCacheEventLabel(event string) string {
	switch strings.ToLower(strings.TrimSpace(event)) {
	case "hit":
		return "hit"
	case "miss":
		return "miss"
	case "vcr_replay":
		return "vcr_replay"
	case "vcr_record":
		return "vcr_record"
	default:
		return "other"
	}
}

// RecordRequest increments whatif_requests_total.
func (r *Registry) RecordRequest(op, tier string, err error) {
	if r == nil {
		return
	}
	status := "ok"
	if err != nil {
		status = "error"
	}
	k := reqKey{
		op:     NormalizeOpLabel(op),
		tier:   NormalizeTierLabel(tier),
		status: status,
	}
	r.mu.Lock()
	r.requests[k]++
	r.mu.Unlock()
}

// RecordAnswer increments whatif_answers_total and observes confidence/margin histograms.
func (r *Registry) RecordAnswer(tier, outcome string, confidence, top2Margin *float64) {
	if r == nil {
		return
	}
	t := NormalizeTierLabel(tier)
	out := normalizeOutcomeLabel(outcome)
	r.mu.Lock()
	r.answers[ansKey{tier: t, outcome: out}]++
	if out != "skipped" {
		if confidence != nil {
			h := r.confidence[t]
			if h == nil {
				h = newHistogramState(len(confidenceBounds))
				r.confidence[t] = h
			}
			h.observe(confidenceBounds, *confidence)
		}
		if top2Margin != nil {
			h := r.top2Margin[t]
			if h == nil {
				h = newHistogramState(len(marginBounds))
				r.top2Margin[t] = h
			}
			h.observe(marginBounds, *top2Margin)
		}
	}
	r.mu.Unlock()
}

// RecordUpstream observes upstream request latency and retry counts.
func (r *Registry) RecordUpstream(wireName, tier string, duration time.Duration, retries int) {
	if r == nil {
		return
	}
	w := NormalizeWireLabel(wireName)
	t := NormalizeTierLabel(tier)
	secs := duration.Seconds()
	if secs < 0 {
		secs = 0
	}
	k := wireTierKey{wire: w, tier: t}
	r.mu.Lock()
	h := r.upstreamDuration[k]
	if h == nil {
		h = newHistogramState(len(latencyBounds))
		r.upstreamDuration[k] = h
	}
	h.observe(latencyBounds, secs)
	if retries > 0 {
		r.upstreamRetries[w] += uint64(retries)
	}
	r.mu.Unlock()
}

// RecordCacheEvent increments whatif_cache_events_total.
func (r *Registry) RecordCacheEvent(event string) {
	if r == nil {
		return
	}
	ev := normalizeCacheEventLabel(event)
	r.mu.Lock()
	r.cacheEvents[ev]++
	r.mu.Unlock()
}

// AddOTLPDropped adds dropped spans to whatif_otlp_spans_dropped_total.
func (r *Registry) AddOTLPDropped(delta uint64) {
	if r == nil || delta == 0 {
		return
	}
	r.otlpDropped.Add(delta)
}

// ServeHTTP serves Prometheus text exposition format 0.0.4.
func (r *Registry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req != nil && req.Method != http.MethodGet && req.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if req != nil && req.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_ = r.WritePrometheus(w)
}

// WritePrometheus writes all registered metrics in sorted Prometheus 0.0.4 text format.
func (r *Registry) WritePrometheus(w io.Writer) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	var sb strings.Builder

	sb.WriteString("# HELP whatif_requests_total Total high-level decision requests processed.\n")
	sb.WriteString("# TYPE whatif_requests_total counter\n")
	if len(r.requests) > 0 {
		keys := make([]reqKey, 0, len(r.requests))
		for k := range r.requests {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].op != keys[j].op {
				return keys[i].op < keys[j].op
			}
			if keys[i].tier != keys[j].tier {
				return keys[i].tier < keys[j].tier
			}
			return keys[i].status < keys[j].status
		})
		for _, k := range keys {
			fmt.Fprintf(&sb, "whatif_requests_total{op=%q,tier=%q,status=%q} %d\n", k.op, k.tier, k.status, r.requests[k])
		}
	}

	sb.WriteString("# HELP whatif_answers_total Total evaluated question answers by outcome.\n")
	sb.WriteString("# TYPE whatif_answers_total counter\n")
	if len(r.answers) > 0 {
		keys := make([]ansKey, 0, len(r.answers))
		for k := range r.answers {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].tier != keys[j].tier {
				return keys[i].tier < keys[j].tier
			}
			return keys[i].outcome < keys[j].outcome
		})
		for _, k := range keys {
			fmt.Fprintf(&sb, "whatif_answers_total{tier=%q,outcome=%q} %d\n", k.tier, k.outcome, r.answers[k])
		}
	}

	writeSingleLabelHistogram(&sb, "whatif_confidence", "Distribution of question confidence scores.", "tier", confidenceBounds, r.confidence)
	writeSingleLabelHistogram(&sb, "whatif_top2_margin", "Distribution of choice top-2 probability margins.", "tier", marginBounds, r.top2Margin)
	writeWireTierHistogram(&sb, "whatif_upstream_duration_seconds", "Upstream HTTP request duration in seconds.", latencyBounds, r.upstreamDuration)

	sb.WriteString("# HELP whatif_upstream_retries_total Total upstream HTTP retries performed on 429 or 529 responses.\n")
	sb.WriteString("# TYPE whatif_upstream_retries_total counter\n")
	if len(r.upstreamRetries) > 0 {
		wires := make([]string, 0, len(r.upstreamRetries))
		for wireName := range r.upstreamRetries {
			wires = append(wires, wireName)
		}
		sort.Strings(wires)
		for _, wireName := range wires {
			fmt.Fprintf(&sb, "whatif_upstream_retries_total{wire=%q} %d\n", wireName, r.upstreamRetries[wireName])
		}
	}

	sb.WriteString("# HELP whatif_cache_events_total Total local cache and VCR replay/record events.\n")
	sb.WriteString("# TYPE whatif_cache_events_total counter\n")
	if len(r.cacheEvents) > 0 {
		events := make([]string, 0, len(r.cacheEvents))
		for ev := range r.cacheEvents {
			events = append(events, ev)
		}
		sort.Strings(events)
		for _, ev := range events {
			fmt.Fprintf(&sb, "whatif_cache_events_total{event=%q} %d\n", ev, r.cacheEvents[ev])
		}
	}

	sb.WriteString("# HELP whatif_otlp_spans_dropped_total Total OTLP trace spans dropped because the export queue was full.\n")
	sb.WriteString("# TYPE whatif_otlp_spans_dropped_total counter\n")
	fmt.Fprintf(&sb, "whatif_otlp_spans_dropped_total %d\n", r.otlpDropped.Load())

	_, err := io.WriteString(w, sb.String())
	return err
}

func writeSingleLabelHistogram(sb *strings.Builder, name, help, labelKey string, bounds []float64, series map[string]*histogramState) {
	fmt.Fprintf(sb, "# HELP %s %s\n", name, help)
	fmt.Fprintf(sb, "# TYPE %s histogram\n", name)
	if len(series) == 0 {
		return
	}
	keys := make([]string, 0, len(series))
	for k := range series {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		labels := fmt.Sprintf("%s=%q", labelKey, k)
		writeHistogramSeries(sb, name, labels, bounds, series[k])
	}
}

func writeWireTierHistogram(sb *strings.Builder, name, help string, bounds []float64, series map[wireTierKey]*histogramState) {
	fmt.Fprintf(sb, "# HELP %s %s\n", name, help)
	fmt.Fprintf(sb, "# TYPE %s histogram\n", name)
	if len(series) == 0 {
		return
	}
	keys := make([]wireTierKey, 0, len(series))
	for k := range series {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].wire != keys[j].wire {
			return keys[i].wire < keys[j].wire
		}
		return keys[i].tier < keys[j].tier
	})
	for _, k := range keys {
		labels := fmt.Sprintf("wire=%q,tier=%q", k.wire, k.tier)
		writeHistogramSeries(sb, name, labels, bounds, series[k])
	}
}

func writeHistogramSeries(sb *strings.Builder, name, labels string, bounds []float64, h *histogramState) {
	var cumulative uint64
	for i, b := range bounds {
		cumulative += h.buckets[i]
		bStr := strconv.FormatFloat(b, 'g', -1, 64)
		fmt.Fprintf(sb, "%s_bucket{%s,le=%q} %d\n", name, labels, bStr, cumulative)
	}
	cumulative += h.buckets[len(bounds)]
	fmt.Fprintf(sb, "%s_bucket{%s,le=\"+Inf\"} %d\n", name, labels, cumulative)
	fmt.Fprintf(sb, "%s_sum{%s} %s\n", name, labels, strconv.FormatFloat(h.sum, 'g', -1, 64))
	fmt.Fprintf(sb, "%s_count{%s} %d\n", name, labels, h.count)
}
