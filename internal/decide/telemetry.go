package decide

import (
	"context"
	"strings"
	"time"

	"github.com/roundhouse-is/what-if/internal/audit"
	"github.com/roundhouse-is/what-if/internal/pack"
	"github.com/roundhouse-is/what-if/internal/telemetry"
	"github.com/roundhouse-is/what-if/internal/version"
	"github.com/roundhouse-is/what-if/internal/wire"
)

// InitObservability starts opt-in OTLP tracing and audit ledger sinks from cfg.
func (s *Service) InitObservability() error {
	if s == nil {
		return nil
	}
	if s.Metrics == nil {
		s.Metrics = telemetry.NewRegistry()
	}
	if s.Tracer == nil && strings.TrimSpace(s.Cfg.Telemetry.OTLPEndpoint) != "" {
		tr, err := telemetry.NewTracer(s.Cfg.Telemetry.OTLPEndpoint, version.Version, func() {
			if s.Metrics != nil {
				s.Metrics.AddOTLPDropped(1)
			}
		})
		if err != nil {
			return err
		}
		s.Tracer = tr
	}
	if s.Audit == nil && strings.TrimSpace(s.Cfg.Audit.Path) != "" {
		l, err := audit.Open(s.Cfg.Audit.Path, s.Cfg.Audit.MaxBytes, s.Cfg.Audit.IncludeText)
		if err != nil {
			return err
		}
		s.Audit = l
	}
	s.bindWireObserver()
	return nil
}

func (s *Service) bindWireObserver() {
	if s == nil || s.Wire == nil {
		return
	}
	s.Wire.Observer = &wire.ClientObserver{
		OnCacheEvent: func(event string) {
			if s.Metrics != nil {
				s.Metrics.RecordCacheEvent(event)
			}
		},
		StartUpstreamSpan: func(ctx context.Context, wireName, tier string) (context.Context, func(duration time.Duration, retries, statusCode int, err error)) {
			childCtx, endSpan := telemetry.StartChildSpan(
				ctx,
				s.Tracer,
				"upstream."+telemetry.NormalizeWireLabel(wireName),
				telemetry.SpanKindClient,
				s.Cfg.Telemetry.PropagateTraceparent,
				telemetry.StringAttr("whatif.wire", telemetry.NormalizeWireLabel(wireName)),
				telemetry.StringAttr("whatif.tier", telemetry.NormalizeTierLabel(tier)),
			)
			return childCtx, func(duration time.Duration, retries, statusCode int, err error) {
				if s.Metrics != nil {
					s.Metrics.RecordUpstream(wireName, tier, duration, retries)
				}
				errMsg := ""
				if err != nil {
					errMsg = s.Cfg.SanitizeErrorWith(err, UpstreamAPIKeyFromContext(ctx))
				}
				endSpan(
					errMsg,
					telemetry.Int64Attr("http.status_code", int64(statusCode)),
					telemetry.Int64Attr("whatif.retries", int64(retries)),
				)
			}
		},
		Traceparent: func(ctx context.Context) string {
			if !s.Cfg.Telemetry.PropagateTraceparent {
				return ""
			}
			return telemetry.TraceparentFromContext(ctx)
		},
	}
}

func (s *Service) startOpSpan(ctx context.Context, op string, kind telemetry.SpanKind) (context.Context, func(tier, model, packName string, itemCount int, escalated bool, err error)) {
	childCtx, endSpan := telemetry.StartChildSpan(
		ctx,
		s.Tracer,
		"whatif."+telemetry.NormalizeOpLabel(op),
		kind,
		s.Cfg.Telemetry.PropagateTraceparent,
		telemetry.StringAttr("whatif.op", telemetry.NormalizeOpLabel(op)),
	)
	return childCtx, func(tier, model, packName string, itemCount int, escalated bool, err error) {
		errMsg := ""
		if err != nil {
			errMsg = s.Cfg.SanitizeErrorWith(err, UpstreamAPIKeyFromContext(ctx))
		}
		attrs := make([]telemetry.SpanAttr, 0, 5)
		attrs = append(attrs, telemetry.StringAttr("whatif.tier", telemetry.NormalizeTierLabel(tier)))
		if model != "" {
			attrs = append(attrs, telemetry.StringAttr("whatif.model", model))
		}
		if packName != "" {
			attrs = append(attrs, telemetry.StringAttr("whatif.pack", packName))
		}
		if itemCount > 0 {
			attrs = append(attrs, telemetry.Int64Attr("whatif.item_count", int64(itemCount)))
		}
		if escalated {
			attrs = append(attrs, telemetry.BoolAttr("whatif.escalated", true))
		}
		endSpan(errMsg, attrs...)
	}
}

func (s *Service) recordAnswersMetrics(tier string, answers *wire.OrderedMap[EnrichedAnswer]) {
	if s == nil || s.Metrics == nil || answers == nil {
		return
	}
	for _, entry := range answers.Entries {
		a := entry.Value
		outcome := "confident"
		switch {
		case a.Skipped:
			outcome = "skipped"
		case a.Refused:
			outcome = "refused"
		case a.Uncertain:
			outcome = "uncertain"
		}
		s.Metrics.RecordAnswer(tier, outcome, a.Confidence, a.Top2Margin)
	}
}

func resolvePackLabel(packName string, spec *pack.Pack) string {
	if spec != nil && spec.Name != "" {
		return spec.Name
	}
	return strings.TrimSpace(packName)
}
