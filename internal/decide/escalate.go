package decide

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/wire"
)

type escalationPlan struct {
	hasTarget   bool
	target      config.ResolvedTarget
	minMargin   *float64
	skipWarning string
}

func (s *Service) resolveEscalationPlan(ctx context.Context, initialTarget config.ResolvedTarget, escalateOpt *bool, hasAV bool) (escalationPlan, error) {
	if escalateOpt != nil && !*escalateOpt {
		return escalationPlan{}, nil
	}
	if initialTarget.Tier == "" {
		if escalateOpt != nil && *escalateOpt {
			return escalationPlan{}, errors.New("escalate=true requires a tier-resolved model")
		}
		return escalationPlan{}, nil
	}

	desired := initialTarget.EscalateTo
	if desired == "" && escalateOpt != nil && *escalateOpt {
		if initialTarget.Tier != "fast" {
			return escalationPlan{}, fmt.Errorf("escalate=true requires tiers.%s.escalate_to", initialTarget.Tier)
		}
		if !s.Cfg.HasTier("accurate") {
			return escalationPlan{}, errors.New("escalate=true requires tiers.fast.escalate_to or tiers.accurate")
		}
		desired = "accurate"
	}
	if desired == "" || desired == initialTarget.Tier {
		return escalationPlan{}, nil
	}

	if hasAV && desired != "omni" {
		return escalationPlan{
			minMargin:   initialTarget.EscalateMinMargin,
			skipWarning: "escalation_skipped:modality_mismatch",
		}, nil
	}

	if !slices.Contains(config.TierOrder, desired) {
		return escalationPlan{}, fmt.Errorf("escalation target %q must be a tier (fast, accurate, or omni)", desired)
	}
	if !s.Cfg.HasTier(desired) {
		return escalationPlan{}, fmt.Errorf("escalation target tier %q has no model configured", desired)
	}

	escTarget, err := s.resolveTarget(ctx, desired, hasAV)
	if err != nil {
		return escalationPlan{}, err
	}

	if UpstreamAPIKeyFromContext(ctx) != "" && escTarget.BaseURL != s.Cfg.BaseURL && strings.TrimSpace(escTarget.APIKey) == "" {
		return escalationPlan{
			minMargin:   initialTarget.EscalateMinMargin,
			skipWarning: "escalation_skipped:cross_origin_no_key",
		}, nil
	}

	return escalationPlan{
		hasTarget: true,
		target:    escTarget,
		minMargin: initialTarget.EscalateMinMargin,
	}, nil
}

func collectRetryQuestions(qs *wire.OrderedMap[wire.Question], answers *wire.OrderedMap[EnrichedAnswer], minMargin *float64) *wire.OrderedMap[wire.Question] {
	retry := wire.NewOrderedMap[wire.Question]()
	if qs == nil || answers == nil {
		return retry
	}
	for _, entry := range qs.Entries {
		ans, ok := answers.Get(entry.Key)
		if !ok || ans.Refused || ans.Skipped {
			continue
		}
		shouldRetry := ans.Uncertain || (ans.Type == "noul" && ans.Noul != nil && *ans.Noul == 0.5)
		if !shouldRetry && ans.Type == "choice" && minMargin != nil && ans.Top2Margin != nil && *ans.Top2Margin < *minMargin {
			shouldRetry = true
		}
		if shouldRetry {
			retry.Set(entry.Key, entry.Value)
		}
	}
	return retry
}

func (s *Service) applyEscalation(
	ctx context.Context,
	plan escalationPlan,
	ask wire.Ask,
	reqMinConf *float64,
	res DecideResult,
	started time.Time,
	checkAnswers *wire.OrderedMap[EnrichedAnswer],
) (DecideResult, bool, error) {
	if checkAnswers == nil {
		checkAnswers = res.Answers
	}
	retryQs := collectRetryQuestions(ask.Questions, checkAnswers, plan.minMargin)
	if retryQs.Len() == 0 {
		return res, false, nil
	}
	if plan.skipWarning != "" {
		if !slices.Contains(res.Meta.Warnings, plan.skipWarning) {
			res.Meta.Warnings = append(res.Meta.Warnings, plan.skipWarning)
		}
		return res, false, nil
	}
	if !plan.hasTarget {
		return res, false, nil
	}

	subAsk := ask
	subAsk.Model = plan.target.Model
	subAsk.Questions = retryQs

	subReply, err := s.Wire.Decide(ctx, plan.target, subAsk)
	if err != nil {
		return res, false, err
	}

	escMinConf := plan.target.MinConfidence
	if reqMinConf != nil {
		escMinConf = *reqMinConf
	}
	subEnriched := EnrichReply(subReply, retryQs, escMinConf)

	initialTier := res.Tier
	for _, e := range subEnriched.Entries {
		ans := e.Value
		ans.EscalatedFrom = initialTier
		res.Answers.Set(e.Key, ans)
	}

	mergedUsage := wire.Usage{
		InputTokens:  res.Usage.InputTokens + subReply.Usage.InputTokens,
		OutputTokens: res.Usage.OutputTokens + subReply.Usage.OutputTokens,
		TotalTokens:  res.Usage.TotalTokens + subReply.Usage.TotalTokens,
	}.Normalized()

	res.Calibrated = res.Calibrated && subReply.Meta.Calibrated
	res.Meta.Calibrated = res.Calibrated
	res.Meta.CacheHit = res.Meta.CacheHit && subReply.Meta.CacheHit
	res.Meta.Escalated = true
	res.Meta.InitialTier = initialTier
	res.Meta.EscalatedQuestions = retryQs.Keys()
	res.Meta.Wire = subReply.Meta.Wire
	res.Meta.Endpoint = subReply.Meta.Endpoint
	if subReply.Meta.RequestID != "" {
		res.Meta.RequestID = subReply.Meta.RequestID
	}
	for _, w := range subReply.Meta.Warnings {
		res.Meta.Warnings = appendUniqueString(res.Meta.Warnings, w)
	}
	for _, df := range subReply.Meta.DroppedFields {
		res.Meta.DroppedFields = appendUniqueString(res.Meta.DroppedFields, df)
	}
	res.Meta.LatencyMS = round2MS(time.Since(started))

	escModel := subReply.Model
	if escModel == "" {
		escModel = plan.target.Model
	}
	res.Model = escModel
	res.Tier = plan.target.Tier
	res.Usage = mergedUsage
	return res, true, nil
}

func appendUniqueString(dst []string, val string) []string {
	if val == "" || slices.Contains(dst, val) {
		return dst
	}
	return append(dst, val)
}

func round2MS(d time.Duration) float64 {
	ms := float64(d.Microseconds()) / 1000.0
	return float64(int64(ms*100+0.5)) / 100
}
