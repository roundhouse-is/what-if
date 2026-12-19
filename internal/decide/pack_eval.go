package decide

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/media"
	"github.com/roundhouse-is/what-if/internal/pack"
	"github.com/roundhouse-is/what-if/internal/wire"
)

type resolvedPackRun struct {
	spec      *pack.Pack
	questions *wire.OrderedMap[wire.Question]
	model     string
	minConf   *float64
	escalate  *bool
}

func (s *Service) resolvePackSetup(
	packName string,
	packSpec *pack.Pack,
	adHocQuestions *wire.OrderedMap[wire.Question],
	reqModel string,
	reqMinConf *float64,
	reqEscalate *bool,
) (resolvedPackRun, error) {
	p := packSpec
	name := strings.TrimSpace(packName)
	if p == nil && name != "" {
		if s.Packs == nil {
			return resolvedPackRun{}, fmt.Errorf("decision pack %q is not loaded", name)
		}
		found, ok := s.Packs.Get(name)
		if !ok {
			return resolvedPackRun{}, fmt.Errorf("decision pack %q not found", name)
		}
		p = found
	}

	if s.Cfg.LockPacks && p == nil {
		return resolvedPackRun{}, errors.New("pack is required because lock_packs is enabled; ad-hoc questions are disabled")
	}

	if p != nil && adHocQuestions != nil && adHocQuestions.Len() > 0 {
		return resolvedPackRun{}, errors.New("cannot combine pack with ad-hoc questions")
	}

	if p == nil {
		return resolvedPackRun{
			questions: adHocQuestions,
			model:     reqModel,
			minConf:   reqMinConf,
			escalate:  reqEscalate,
		}, nil
	}

	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = p.Model
	}
	minConf := reqMinConf
	if minConf == nil && p.MinConfidence != nil {
		v := *p.MinConfidence
		minConf = &v
	}

	return resolvedPackRun{
		spec:      p,
		questions: p.WireQuestions(),
		model:     model,
		minConf:   minConf,
		escalate:  reqEscalate,
	}, nil
}

func applyPackTargetOverrides(target *config.ResolvedTarget, p *pack.Pack, escOpt *bool) {
	if p == nil || p.EscalateTo == "" || target.Tier == "" {
		return
	}
	if escOpt != nil && !*escOpt {
		return
	}
	target.EscalateTo = p.EscalateTo
}

func effectiveTargetMinConfidence(targetMin float64, reqMin *float64) float64 {
	if reqMin != nil {
		return *reqMin
	}
	return targetMin
}

func cloneEnrichedAnswers(src *wire.OrderedMap[EnrichedAnswer]) *wire.OrderedMap[EnrichedAnswer] {
	if src == nil {
		return nil
	}
	dst := wire.NewOrderedMap[EnrichedAnswer]()
	for _, entry := range src.Entries {
		dst.Set(entry.Key, entry.Value)
	}
	return dst
}

func toAnswerViews(answers *wire.OrderedMap[EnrichedAnswer]) map[string]pack.AnswerView {
	views := make(map[string]pack.AnswerView)
	if answers == nil {
		return views
	}
	for _, entry := range answers.Entries {
		a := entry.Value
		views[entry.Key] = pack.AnswerView{
			Type:       a.Type,
			Noul:       a.Noul,
			Choice:     a.Choice,
			Score:      a.Score,
			Confidence: a.Confidence,
			Top2Margin: a.Top2Margin,
			Uncertain:  a.Uncertain,
			Refused:    a.Refused,
			Skipped:    a.Skipped,
		}
	}
	return views
}

func applyPackWhenMask(p *pack.Pack, answers *wire.OrderedMap[EnrichedAnswer]) map[string]pack.AnswerView {
	views := toAnswerViews(answers)
	if p == nil || answers == nil {
		return views
	}
	masked := pack.ApplyWhenMask(p, views)
	for qid, reason := range masked {
		pq, _ := p.Questions.Get(qid)
		answers.Set(qid, EnrichedAnswer{
			Type:          pq.Question.Type,
			Skipped:       true,
			SkippedReason: reason,
			Uncertain:     false,
		})
	}
	return views
}

func applyPackMaskAndVerdict(p *pack.Pack, res *DecideResult) {
	if p == nil || res == nil {
		return
	}
	views := applyPackWhenMask(p, res.Answers)
	verdict := pack.EvaluatePassIf(p, views)
	res.Pack = &pack.Outcome{
		Name:    p.Name,
		Version: p.Version,
		SHA256:  p.SHA256,
		Verdict: verdict,
	}
}

func (s *Service) decideBatchFunnel(
	ctx context.Context,
	req DecideRequest,
	p *pack.Pack,
	parts []media.Part,
	target config.ResolvedTarget,
	plan escalationPlan,
	minConf float64,
) (BatchDecideResult, error) {
	hasAV := hasAudioOrVideo(parts)
	s1Qs := p.Stage1Questions()
	s2Qs := p.Stage2Questions()

	s1QuorumName, s1QuorumCfg, s1IsQuorum, s1QErr := s.Cfg.ParseQuorumTarget(req.Model)
	if s1QErr != nil {
		return BatchDecideResult{}, s1QErr
	}

	var (
		s2QuorumName string
		s2QuorumCfg  config.QuorumConfig
		s2IsQuorum   bool
		stage2Target = target
		stage2Plan   escalationPlan
	)
	if trimmedS2 := strings.TrimSpace(p.Stage2Model); trimmedS2 != "" {
		qName2, qc2, isQ2, qErr2 := s.Cfg.ParseQuorumTarget(trimmedS2)
		if qErr2 != nil {
			return BatchDecideResult{}, fmt.Errorf("pack %q stage2_model %q: %w", p.Name, p.Stage2Model, qErr2)
		}
		if isQ2 {
			if req.Escalate != nil && *req.Escalate {
				return BatchDecideResult{}, fmt.Errorf("pack %q stage2_model %q: escalate=true is not supported with quorum targets", p.Name, p.Stage2Model)
			}
			s2QuorumName = qName2
			s2QuorumCfg = qc2
			s2IsQuorum = true
			stage2Target = config.ResolvedTarget{
				Model: config.QuorumPrefix + qName2,
				Tier:  "quorum",
				Wire:  "quorum",
			}
		} else {
			t2, err := s.resolveTarget(ctx, trimmedS2, hasAV)
			if err != nil {
				return BatchDecideResult{}, fmt.Errorf("pack %q stage2_model %q: %w", p.Name, p.Stage2Model, err)
			}
			applyPackTargetOverrides(&t2, p, req.Escalate)
			stage2Target = t2
			stage2Plan, err = s.resolveEscalationPlan(ctx, stage2Target, req.Escalate, hasAV)
			if err != nil {
				return BatchDecideResult{}, err
			}
		}
	} else {
		s2QuorumName = s1QuorumName
		s2QuorumCfg = s1QuorumCfg
		s2IsQuorum = s1IsQuorum
		if !s2IsQuorum {
			var err error
			stage2Plan, err = s.resolveEscalationPlan(ctx, stage2Target, req.Escalate, hasAV)
			if err != nil {
				return BatchDecideResult{}, err
			}
		}
	}
	stage2MinConf := effectiveTargetMinConfidence(stage2Target.MinConfidence, req.MinConfidence)

	maxWidth := 1
	if s1IsQuorum && len(s1QuorumCfg.Members) > maxWidth {
		maxWidth = len(s1QuorumCfg.Members)
	}
	if s2IsQuorum && len(s2QuorumCfg.Members) > maxWidth {
		maxWidth = len(s2QuorumCfg.Members)
	}

	started := time.Now()
	n := req.Items.Len()
	itemRes := make([]*DecideResult, n)
	itemAsks := make([]wire.Ask, n)
	itemStarts := make([]time.Time, n)
	itemErrs := make([]error, n)

	outerLimit := max(1, s.Cfg.MaxParallel/maxWidth)
	maxPar := min(outerLimit, n)
	if maxPar < 1 {
		maxPar = 1
	}
	sem := make(chan struct{}, maxPar)

	// Stage 1: evaluate stage 1 gate questions across all N items.
	var s1WG sync.WaitGroup
	for i, entry := range req.Items.Entries {
		s1WG.Add(1)
		go func(idx int, rec any) {
			defer s1WG.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				itemErrs[idx] = ctx.Err()
				return
			}

			itemStarts[idx] = time.Now()
			ask := wire.Ask{
				Model:     target.Model,
				State:     buildBatchItemState(req, rec),
				HasState:  true,
				Media:     parts,
				Questions: s1Qs,
				CacheKey:  req.CacheKey,
			}
			itemAsks[idx] = ask
			if s1IsQuorum {
				qRes, qErr := s.decideQuorumSingle(ctx, s1QuorumName, s1QuorumCfg, ask, req.MinConfidence, req.Escalate)
				if qErr != nil {
					itemErrs[idx] = qErr
					return
				}
				itemRes[idx] = &qRes
				return
			}
			reply, rerr := s.Wire.Decide(ctx, target, ask)
			if rerr != nil {
				itemErrs[idx] = rerr
				return
			}
			itemRes[idx] = &DecideResult{
				Model:      firstNonEmptyString(reply.Model, target.Model),
				Tier:       target.Tier,
				Calibrated: reply.Meta.Calibrated,
				Answers:    EnrichReply(reply, s1Qs, minConf),
				Usage:      reply.Usage,
				Meta:       reply.Meta,
			}
		}(i, entry.Value)
	}
	s1WG.Wait()
	if err := ctx.Err(); err != nil {
		return BatchDecideResult{}, err
	}

	var skippedEscalation atomic.Bool
	var s1EscRetry []int
	if plan.hasTarget || plan.skipWarning != "" {
		for i := range req.Items.Entries {
			if itemErrs[i] != nil || itemRes[i] == nil {
				continue
			}
			escMask := cloneEnrichedAnswers(itemRes[i].Answers)
			applyPackWhenMask(p, escMask)
			if collectRetryQuestions(s1Qs, escMask, plan.minMargin).Len() > 0 {
				s1EscRetry = append(s1EscRetry, i)
			}
		}
		if plan.skipWarning != "" && len(s1EscRetry) > 0 {
			skippedEscalation.Store(true)
			for _, idx := range s1EscRetry {
				if !slices.Contains(itemRes[idx].Meta.Warnings, plan.skipWarning) {
					itemRes[idx].Meta.Warnings = append(itemRes[idx].Meta.Warnings, plan.skipWarning)
				}
			}
		} else if plan.hasTarget && len(s1EscRetry) > 0 {
			var escWG sync.WaitGroup
			for _, idx := range s1EscRetry {
				escWG.Add(1)
				go func(itemIdx int) {
					defer escWG.Done()
					select {
					case sem <- struct{}{}:
						defer func() { <-sem }()
					case <-ctx.Done():
						itemErrs[itemIdx] = ctx.Err()
						itemRes[itemIdx] = nil
						return
					}
					escMask := cloneEnrichedAnswers(itemRes[itemIdx].Answers)
					applyPackWhenMask(p, escMask)
					updated, _, eerr := s.applyEscalation(ctx, plan, itemAsks[itemIdx], req.MinConfidence, *itemRes[itemIdx], itemStarts[itemIdx], escMask)
					if eerr != nil {
						itemErrs[itemIdx] = eerr
						itemRes[itemIdx] = nil
						return
					}
					itemRes[itemIdx] = &updated
				}(idx)
			}
			escWG.Wait()
			if err := ctx.Err(); err != nil {
				return BatchDecideResult{}, err
			}
		}
	}

	// Gate stage 2 eligibility per item using stage 1 masked answers.
	var stage2Idxs []int
	for i := range req.Items.Entries {
		if itemErrs[i] != nil || itemRes[i] == nil {
			continue
		}
		s1Check := cloneEnrichedAnswers(itemRes[i].Answers)
		views := applyPackWhenMask(p, s1Check)
		if pack.NeedsStage2(p, views) {
			stage2Idxs = append(stage2Idxs, i)
		}
	}

	// Stage 2: evaluate stage 2 questions ONLY for stage-1 passing items.
	if len(stage2Idxs) > 0 {
		s2Res := make([]*DecideResult, len(stage2Idxs))
		s2Errs := make([]error, len(stage2Idxs))
		var s2WG sync.WaitGroup
		for pos, idx := range stage2Idxs {
			s2WG.Add(1)
			go func(slicePos, itemIdx int, rec any) {
				defer s2WG.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					s2Errs[slicePos] = ctx.Err()
					return
				}

				s2Started := time.Now()
				ask2 := wire.Ask{
					Model:     stage2Target.Model,
					State:     buildBatchItemState(req, rec),
					HasState:  true,
					Media:     parts,
					Questions: s2Qs,
					CacheKey:  req.CacheKey,
				}
				if s2IsQuorum {
					qRes2, qErr2 := s.decideQuorumSingle(ctx, s2QuorumName, s2QuorumCfg, ask2, req.MinConfidence, req.Escalate)
					if qErr2 != nil {
						s2Errs[slicePos] = qErr2
						return
					}
					s2Res[slicePos] = &qRes2
					return
				}
				reply2, rerr := s.Wire.Decide(ctx, stage2Target, ask2)
				if rerr != nil {
					s2Errs[slicePos] = rerr
					return
				}
				res2 := DecideResult{
					Model:      firstNonEmptyString(reply2.Model, stage2Target.Model),
					Tier:       stage2Target.Tier,
					Calibrated: reply2.Meta.Calibrated,
					Answers:    EnrichReply(reply2, s2Qs, stage2MinConf),
					Usage:      reply2.Usage,
					Meta:       reply2.Meta,
				}
				if stage2Plan.hasTarget || stage2Plan.skipWarning != "" {
					combinedMask := cloneEnrichedAnswers(itemRes[itemIdx].Answers)
					if combinedMask == nil {
						combinedMask = wire.NewOrderedMap[EnrichedAnswer]()
					}
					for _, e := range res2.Answers.Entries {
						combinedMask.Set(e.Key, e.Value)
					}
					applyPackWhenMask(p, combinedMask)
					if stage2Plan.skipWarning != "" {
						if collectRetryQuestions(s2Qs, combinedMask, stage2Plan.minMargin).Len() > 0 {
							skippedEscalation.Store(true)
							if !slices.Contains(res2.Meta.Warnings, stage2Plan.skipWarning) {
								res2.Meta.Warnings = append(res2.Meta.Warnings, stage2Plan.skipWarning)
							}
						}
					} else {
						updated2, _, eerr := s.applyEscalation(ctx, stage2Plan, ask2, req.MinConfidence, res2, s2Started, combinedMask)
						if eerr != nil {
							s2Errs[slicePos] = eerr
							return
						}
						res2 = updated2
					}
				}
				s2Res[slicePos] = &res2
			}(pos, idx, req.Items.Entries[idx].Value)
		}
		s2WG.Wait()
		if err := ctx.Err(); err != nil {
			return BatchDecideResult{}, err
		}

		for pos, idx := range stage2Idxs {
			if s2Errs[pos] != nil {
				itemErrs[idx] = s2Errs[pos]
				itemRes[idx] = nil
				continue
			}
			if s2Res[pos] != nil && itemRes[idx] != nil {
				mergeStage2IntoItem(p, itemRes[idx], s2Res[pos])
			}
		}
	}

	// Ensure canonical question ordering, mask inapplicable questions, and compute pack verdicts.
	escalatedCount := 0
	for i := range req.Items.Entries {
		if itemErrs[i] != nil || itemRes[i] == nil {
			continue
		}
		ensurePackAnswerOrder(p, itemRes[i])
		applyPackMaskAndVerdict(p, itemRes[i])
		if itemRes[i].Meta.Escalated {
			escalatedCount++
		}
		itemRes[i].Meta.LatencyMS = math.Round(float64(time.Since(itemStarts[i]).Microseconds())/10.0) / 100.0
	}

	return s.buildBatchResultFromItems(ctx, req, p, target, n, started, escalatedCount, skippedEscalation.Load(), firstNonEmptyString(plan.skipWarning, stage2Plan.skipWarning), itemRes, itemErrs)
}

func buildBatchItemState(req DecideRequest, rec any) map[string]any {
	statePayload := map[string]any{"item": rec}
	if req.HasState && req.State != nil {
		statePayload["context"] = req.State
	}
	return statePayload
}

func mergeStage2IntoItem(p *pack.Pack, dst, src *DecideResult) {
	if dst.Answers == nil {
		dst.Answers = wire.NewOrderedMap[EnrichedAnswer]()
	}
	if src.Answers != nil {
		for _, e := range src.Answers.Entries {
			dst.Answers.Set(e.Key, e.Value)
		}
	}
	ensurePackAnswerOrder(p, dst)

	dst.Usage = wire.Usage{
		InputTokens:  dst.Usage.InputTokens + src.Usage.InputTokens,
		OutputTokens: dst.Usage.OutputTokens + src.Usage.OutputTokens,
		TotalTokens:  dst.Usage.TotalTokens + src.Usage.TotalTokens,
	}.Normalized()
	dst.Calibrated = dst.Calibrated && src.Calibrated
	dst.Meta.Calibrated = dst.Calibrated
	dst.Meta.CacheHit = dst.Meta.CacheHit && src.Meta.CacheHit
	if src.Meta.Escalated {
		if !dst.Meta.Escalated {
			if dst.Meta.InitialTier == "" {
				dst.Meta.InitialTier = src.Meta.InitialTier
			}
			if src.Model != "" {
				dst.Model = src.Model
			}
			if src.Tier != "" {
				dst.Tier = src.Tier
			}
		}
		dst.Meta.Escalated = true
		dst.Meta.EscalatedQuestions = append(dst.Meta.EscalatedQuestions, src.Meta.EscalatedQuestions...)
	}
	if src.Meta.Quorum != "" {
		dst.Model = src.Model
		dst.Tier = src.Tier
		dst.Meta.Quorum = src.Meta.Quorum
		dst.Meta.QuorumVotes = src.Meta.QuorumVotes
	}
	for _, w := range src.Meta.Warnings {
		dst.Meta.Warnings = appendUniqueString(dst.Meta.Warnings, w)
	}
	for _, df := range src.Meta.DroppedFields {
		dst.Meta.DroppedFields = appendUniqueString(dst.Meta.DroppedFields, df)
	}
}

func ensurePackAnswerOrder(p *pack.Pack, res *DecideResult) {
	ordered := wire.NewOrderedMap[EnrichedAnswer]()
	for _, entry := range p.Questions.Entries {
		if res.Answers != nil {
			if a, ok := res.Answers.Get(entry.Key); ok {
				ordered.Set(entry.Key, a)
				continue
			}
		}
		ordered.Set(entry.Key, EnrichedAnswer{Type: entry.Value.Question.Type})
	}
	res.Answers = ordered
}

func firstNonEmptyString(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
