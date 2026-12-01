package decide

import (
	"context"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/roundhouse-is/what-if/internal/audit"
	"github.com/roundhouse-is/what-if/internal/media"
	"github.com/roundhouse-is/what-if/internal/pack"
	"github.com/roundhouse-is/what-if/internal/telemetry"
	"github.com/roundhouse-is/what-if/internal/wire"
)

type callerContextKey struct{}

// WithCaller attaches a non-secret caller identity onto ctx for audit logging.
func WithCaller(ctx context.Context, caller string) context.Context {
	trimmed := strings.TrimSpace(caller)
	if trimmed == "" {
		return ctx
	}
	return context.WithValue(ctx, callerContextKey{}, trimmed)
}

// CallerFromContext returns any non-secret caller identity bound to ctx.
func CallerFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(callerContextKey{}).(string)
	return v
}

type auditMediaContextKey struct{}

type auditMediaCollector struct {
	mu     sync.Mutex
	hashes []string
	seen   map[string]struct{}
}

func withAuditMediaCollector(ctx context.Context) (context.Context, *auditMediaCollector) {
	c := &auditMediaCollector{seen: make(map[string]struct{})}
	return context.WithValue(ctx, auditMediaContextKey{}, c), c
}

func addAuditMediaHashes(ctx context.Context, parts []media.Part) {
	if ctx == nil || len(parts) == 0 {
		return
	}
	c, _ := ctx.Value(auditMediaContextKey{}).(*auditMediaCollector)
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, p := range parts {
		var h string
		if len(p.Data) > 0 {
			h = audit.HashBytes(p.Data)
		} else {
			h = audit.HashBytes([]byte("ref:" + p.Kind + ":" + p.SourcePath))
		}
		if _, ok := c.seen[h]; !ok {
			c.seen[h] = struct{}{}
			c.hashes = append(c.hashes, h)
		}
	}
}

func (c *auditMediaCollector) snapshot(fallbackInputs []media.Input) []string {
	if c != nil {
		c.mu.Lock()
		out := slices.Clone(c.hashes)
		c.mu.Unlock()
		if len(out) > 0 {
			return out
		}
	}
	if len(fallbackInputs) == 0 {
		return nil
	}
	out := make([]string, 0, len(fallbackInputs))
	for _, in := range fallbackInputs {
		out = append(out, audit.HashBytes([]byte("ref:"+in.Kind+":"+in.Path)))
	}
	return out
}

func auditTraceID(ctx context.Context) string {
	if sc, ok := telemetry.SpanContextFromContext(ctx); ok {
		return hex.EncodeToString(sc.TraceID[:])
	}
	return ""
}

func auditPackOutcome(name string, spec *pack.Pack) *pack.Outcome {
	if spec != nil {
		return spec.OutcomeHeader()
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return nil
	}
	return &pack.Outcome{Name: trimmed}
}

func sanitizeAuditAnswers(answers *wire.OrderedMap[EnrichedAnswer], includeText bool) *wire.OrderedMap[EnrichedAnswer] {
	if answers == nil {
		return nil
	}
	if includeText {
		return answers
	}
	out := wire.NewOrderedMap[EnrichedAnswer]()
	for _, entry := range answers.Entries {
		a := entry.Value
		if len(a.Spans) > 0 {
			spans := slices.Clone(a.Spans)
			for i := range spans {
				spans[i].Text = ""
			}
			a.Spans = spans
		}
		out.Set(entry.Key, a)
	}
	return out
}

func sanitizeAuditRerankResults(results []wire.RerankResult, includeText bool) []wire.RerankResult {
	if len(results) == 0 {
		return nil
	}
	if includeText {
		return results
	}
	out := slices.Clone(results)
	for i := range out {
		out[i].Document = ""
	}
	return out
}

func (s *Service) emitAudit(e audit.Entry) {
	if s == nil || s.Audit == nil {
		return
	}
	if err := s.Audit.Record(e); err != nil {
		fmt.Fprintf(os.Stderr, "what-if: audit write failed: %v\n", err)
	}
}

func (s *Service) recordDecideAudit(
	ctx context.Context,
	op string,
	req DecideRequest,
	mediaCol *auditMediaCollector,
	single *DecideResult,
	batch *BatchDecideResult,
	retErr error,
	started time.Time,
) {
	if s == nil || s.Audit == nil {
		return
	}
	includeText := s.Audit.IncludeText()
	entry := audit.Entry{
		TraceID:     auditTraceID(ctx),
		Op:          op,
		Caller:      CallerFromContext(ctx),
		Model:       req.Model,
		MediaSHA256: mediaCol.snapshot(req.Media),
		LatencyMS:   math.Round(float64(time.Since(started).Microseconds())/10.0) / 100.0,
	}
	if retErr != nil {
		entry.Error = s.Cfg.SanitizeErrorWith(retErr, UpstreamAPIKeyFromContext(ctx))
	}

	if req.Items != nil && req.Items.Len() > 0 {
		stateObj := map[string]any{"items": req.Items}
		if req.HasState {
			stateObj["state"] = req.State
		}
		entry.StateSHA256 = audit.HashJSON(stateObj)
		if includeText {
			entry.State = stateObj
		}
		entry.ItemCount = req.Items.Len()
	} else if req.HasState {
		entry.StateSHA256 = audit.HashJSON(req.State)
		if includeText {
			entry.State = req.State
		}
	}

	switch {
	case single != nil:
		entry.Pack = single.Pack
		if single.Model != "" {
			entry.Model = single.Model
		}
		entry.Tier = single.Tier
		entry.Wire = single.Meta.Wire
		entry.Escalated = single.Meta.Escalated
		entry.CacheHit = single.Meta.CacheHit
		u := single.Usage
		entry.Usage = &u
		if single.Meta.LatencyMS > 0 {
			entry.LatencyMS = single.Meta.LatencyMS
		}
		entry.Answers = sanitizeAuditAnswers(single.Answers, includeText)

	case batch != nil:
		entry.Pack = auditPackOutcome(req.Pack, req.PackSpec)
		if batch.Model != "" {
			entry.Model = batch.Model
		}
		entry.Tier = batch.Tier
		entry.ItemCount = batch.Meta.ItemCount
		entry.FailedCount = batch.Meta.FailedCount
		entry.Escalated = batch.Meta.EscalatedCount > 0
		u := batch.Usage
		entry.Usage = &u
		if batch.Meta.LatencyMS > 0 {
			entry.LatencyMS = batch.Meta.LatencyMS
		}
		switch {
		case batch.Results != nil:
			ansMap := wire.NewOrderedMap[any]()
			for _, re := range batch.Results.Entries {
				ansMap.Set(re.Key, map[string]any{
					"pack":    re.Value.Pack,
					"answers": sanitizeAuditAnswers(re.Value.Answers, includeText),
				})
			}
			entry.Answers = ansMap
		case batch.Matched != nil:
			ansMap := wire.NewOrderedMap[any]()
			for _, me := range batch.Matched.Entries {
				ansMap.Set(me.Key, map[string]any{
					"confidence": me.Value.Confidence,
					"pack":       me.Value.Pack,
					"answers":    sanitizeAuditAnswers(me.Value.Answers, includeText),
				})
			}
			entry.Answers = ansMap
		}

	default:
		entry.Pack = auditPackOutcome(req.Pack, req.PackSpec)
	}

	s.emitAudit(entry)
}

func (s *Service) recordWhatIfAudit(
	ctx context.Context,
	req WhatIfRequest,
	mediaCol *auditMediaCollector,
	res WhatIfResult,
	retErr error,
	started time.Time,
) {
	if s == nil || s.Audit == nil {
		return
	}
	includeText := s.Audit.IncludeText()
	var scInputs []media.Input
	if req.Scenarios != nil {
		for _, se := range req.Scenarios.Entries {
			scInputs = append(scInputs, se.Value.Media...)
		}
	}
	statePayload := map[string]any{
		"scenarios": req.Scenarios,
	}
	if req.HasBaseState {
		statePayload["base_state"] = req.BaseState
	}

	entry := audit.Entry{
		TraceID:     auditTraceID(ctx),
		Op:          "what_if",
		Caller:      CallerFromContext(ctx),
		Pack:        res.Pack,
		Model:       req.Model,
		StateSHA256: audit.HashJSON(statePayload),
		MediaSHA256: mediaCol.snapshot(scInputs),
		LatencyMS:   math.Round(float64(time.Since(started).Microseconds())/10.0) / 100.0,
	}
	if entry.Pack == nil {
		entry.Pack = auditPackOutcome(req.Pack, req.PackSpec)
	}
	if includeText {
		entry.State = statePayload
	}
	if req.Scenarios != nil {
		entry.ItemCount = req.Scenarios.Len()
	}
	if retErr != nil {
		entry.Error = s.Cfg.SanitizeErrorWith(retErr, UpstreamAPIKeyFromContext(ctx))
	} else {
		if res.Model != "" {
			entry.Model = res.Model
		}
		entry.Tier = res.Tier
		u := res.Usage
		entry.Usage = &u
		if res.Meta.LatencyMS > 0 {
			entry.LatencyMS = res.Meta.LatencyMS
		}
		summary := make(map[string]any)
		if res.Baseline != nil {
			summary["baseline"] = map[string]any{
				"pack":    res.Baseline.Pack,
				"answers": sanitizeAuditAnswers(res.Baseline.Answers, includeText),
			}
		}
		if res.Scenarios != nil {
			scMap := wire.NewOrderedMap[any]()
			for _, se := range res.Scenarios.Entries {
				scMap.Set(se.Key, map[string]any{
					"pack":    se.Value.Pack,
					"answers": sanitizeAuditAnswers(se.Value.Answers, includeText),
				})
			}
			summary["scenarios"] = scMap
		}
		entry.Answers = summary
	}
	s.emitAudit(entry)
}

func (s *Service) recordRerankAudit(
	ctx context.Context,
	query string,
	docs []string,
	model string,
	resolvedTier string,
	reply wire.RerankReply,
	retErr error,
	started time.Time,
) {
	if s == nil || s.Audit == nil {
		return
	}
	includeText := s.Audit.IncludeText()
	tier := reply.Tier
	if tier == "" {
		tier = resolvedTier
	}
	m := reply.Model
	if m == "" {
		m = model
	}
	entry := audit.Entry{
		TraceID: auditTraceID(ctx),
		Op:      "rerank",
		Caller:  CallerFromContext(ctx),
		Model:   m,
		Tier:    tier,
		Wire:    reply.Meta.Wire,
		StateSHA256: audit.HashJSON(map[string]any{
			"query":     query,
			"documents": docs,
		}),
		ItemCount: len(docs),
		CacheHit:  reply.Meta.CacheHit,
		LatencyMS: math.Round(float64(time.Since(started).Microseconds())/10.0) / 100.0,
	}
	if includeText {
		entry.Query = query
		entry.Documents = slices.Clone(docs)
	}
	if retErr != nil {
		entry.Error = s.Cfg.SanitizeErrorWith(retErr, UpstreamAPIKeyFromContext(ctx))
	} else {
		u := reply.Usage
		entry.Usage = &u
		if reply.Meta.LatencyMS > 0 {
			entry.LatencyMS = reply.Meta.LatencyMS
		}
		entry.Answers = sanitizeAuditRerankResults(reply.Results, includeText)
	}
	s.emitAudit(entry)
}
