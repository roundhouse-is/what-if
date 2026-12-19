package decide

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/roundhouse-is/what-if/internal/media"
	"github.com/roundhouse-is/what-if/internal/pack"
	"github.com/roundhouse-is/what-if/internal/telemetry"
	"github.com/roundhouse-is/what-if/internal/wire"
)

const (
	MinWhatIfScenarios = 2
	MaxWhatIfScenarios = 16
)

// ScenarioInput defines one candidate mutation or full state for what_if comparison.
type ScenarioInput struct {
	State    any           `json:"state,omitempty"`
	HasState bool          `json:"-"`
	Patch    any           `json:"patch,omitempty"`
	HasPatch bool          `json:"-"`
	Media    []media.Input `json:"media,omitempty"`
	Model    string        `json:"model,omitempty"`
}

// UnmarshalJSON tracks explicit presence of state and patch fields (including null).
func (s *ScenarioInput) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	for k := range raw {
		switch k {
		case "state", "patch", "media", "model":
		default:
			return fmt.Errorf("unknown scenario field %q", k)
		}
	}
	if v, ok := raw["state"]; ok {
		s.HasState = true
		if err := json.Unmarshal(v, &s.State); err != nil {
			return err
		}
	}
	if v, ok := raw["patch"]; ok {
		s.HasPatch = true
		if err := json.Unmarshal(v, &s.Patch); err != nil {
			return err
		}
	}
	if v, ok := raw["media"]; ok {
		if err := json.Unmarshal(v, &s.Media); err != nil {
			return err
		}
	}
	if v, ok := raw["model"]; ok {
		if err := json.Unmarshal(v, &s.Model); err != nil {
			return err
		}
	}
	return nil
}

// WhatIfRequest compares 2 to 16 scenarios against one shared question rubric.
type WhatIfRequest struct {
	BaseState       any
	HasBaseState    bool
	IncludeBaseline *bool
	Scenarios       *wire.OrderedMap[ScenarioInput]
	Questions       *wire.OrderedMap[wire.Question]
	Pack            string
	PackSpec        *pack.Pack
	Model           string
	MinConfidence   *float64
	Escalate        *bool
}

// ScenarioResult holds the evaluated decision output for one scenario.
type ScenarioResult struct {
	Model          string                           `json:"model"`
	Tier           string                           `json:"tier,omitempty"`
	Calibrated     bool                             `json:"calibrated"`
	UncertainCount int                              `json:"uncertain_count"`
	Pack           *pack.Outcome                    `json:"pack,omitempty"`
	Answers        *wire.OrderedMap[EnrichedAnswer] `json:"answers"`
	Usage          wire.Usage                       `json:"usage"`
	Warnings       []string                         `json:"warnings,omitempty"`
}

// QuestionComparison summarizes cross-scenario divergence for one question.
type QuestionComparison struct {
	Type          string                    `json:"type"`
	Min           *float64                  `json:"min,omitempty"`
	Max           *float64                  `json:"max,omitempty"`
	MaxDelta      *float64                  `json:"max_delta,omitempty"`
	Ranking       []string                  `json:"ranking,omitempty"`
	Picks         *wire.OrderedMap[string]  `json:"picks,omitempty"`
	Flipped       *bool                     `json:"flipped,omitempty"`
	MinMargin     *float64                  `json:"min_margin,omitempty"`
	BaselineValue *float64                  `json:"baseline_value,omitempty"`
	BaselinePick  string                    `json:"baseline_pick,omitempty"`
	DeltasVsBase  *wire.OrderedMap[float64] `json:"deltas_vs_base,omitempty"`
	FlipsVsBase   []string                  `json:"flips_vs_base,omitempty"`
}

// ScenarioSensitivity ranks how strongly one scenario shifts answers relative to baseline.
type ScenarioSensitivity struct {
	Scenario     string   `json:"scenario"`
	MaxLeverage  float64  `json:"max_leverage"`
	MeanLeverage float64  `json:"mean_leverage"`
	FlipCount    int      `json:"flip_count"`
	FlippedQs    []string `json:"flipped_questions,omitempty"`
}

// WhatIfMeta holds aggregate run metadata for a what_if matrix call.
type WhatIfMeta struct {
	ScenarioCount int     `json:"scenario_count"`
	LatencyMS     float64 `json:"latency_ms"`
}

// WhatIfResult is the structured counterfactual comparison output.
type WhatIfResult struct {
	Model       string                               `json:"model"`
	Tier        string                               `json:"tier,omitempty"`
	Pack        *pack.Outcome                        `json:"pack,omitempty"`
	Baseline    *ScenarioResult                      `json:"baseline,omitempty"`
	Scenarios   *wire.OrderedMap[ScenarioResult]     `json:"scenarios"`
	Comparison  *wire.OrderedMap[QuestionComparison] `json:"comparison"`
	Sensitivity []ScenarioSensitivity                `json:"sensitivity,omitempty"`
	Usage       wire.Usage                           `json:"usage"`
	Meta        WhatIfMeta                           `json:"meta"`
}

// WhatIf evaluates 2 to 16 scenarios in bounded parallel and builds delta/flip comparisons.
func (s *Service) WhatIf(ctx context.Context, req WhatIfRequest) (resOut WhatIfResult, retErr error) {
	started := time.Now()
	resolvedPack := req.PackSpec
	var mediaCol *auditMediaCollector
	if s.Audit != nil {
		ctx, mediaCol = withAuditMediaCollector(ctx)
	}
	ctx, endSpan := s.startOpSpan(ctx, "what_if", telemetry.SpanKindServer)
	defer func() {
		scCount := 0
		if req.Scenarios != nil {
			scCount = req.Scenarios.Len()
		}
		tierLabel := resOut.Tier
		if resOut.Baseline != nil && resOut.Baseline.Answers != nil {
			s.recordAnswersMetrics(resOut.Baseline.Tier, resOut.Baseline.Answers)
		}
		if resOut.Scenarios != nil {
			for _, e := range resOut.Scenarios.Entries {
				scTier := e.Value.Tier
				if scTier == "" {
					scTier = tierLabel
				}
				s.recordAnswersMetrics(scTier, e.Value.Answers)
			}
		}
		if s.Metrics != nil {
			s.Metrics.RecordRequest("what_if", tierLabel, retErr)
		}
		auditReq := req
		auditReq.PackSpec = resolvedPack
		s.recordWhatIfAudit(ctx, auditReq, mediaCol, resOut, retErr, started)
		endSpan(tierLabel, resOut.Model, resolvePackLabel(req.Pack, resolvedPack), scCount, false, retErr)
	}()

	if req.MinConfidence != nil && (*req.MinConfidence < 0 || *req.MinConfidence > 1) {
		return WhatIfResult{}, fmt.Errorf("min_confidence must be in [0, 1], got %g", *req.MinConfidence)
	}
	packRun, err := s.resolvePackSetup(req.Pack, req.PackSpec, req.Questions, req.Model, req.MinConfidence, req.Escalate)
	if err != nil {
		return WhatIfResult{}, err
	}
	resolvedPack = packRun.spec
	if err := ValidateQuestions(s.Cfg, packRun.questions); err != nil {
		return WhatIfResult{}, err
	}
	if req.Scenarios == nil || req.Scenarios.Len() < MinWhatIfScenarios || req.Scenarios.Len() > MaxWhatIfScenarios {
		n := req.Scenarios.Len()
		return WhatIfResult{}, fmt.Errorf("what_if requires %d to %d scenarios, got %d", MinWhatIfScenarios, MaxWhatIfScenarios, n)
	}

	evalBaseline := false
	if req.IncludeBaseline != nil {
		if *req.IncludeBaseline && (!req.HasBaseState || req.BaseState == nil) {
			return WhatIfResult{}, errors.New("include_baseline=true requires a non-null base_state")
		}
		evalBaseline = *req.IncludeBaseline
	} else if req.HasBaseState && req.BaseState != nil && anyScenarioHasPatch(req.Scenarios) {
		evalBaseline = true
	}

	n := req.Scenarios.Len()
	results := make([]ScenarioResult, n)
	errs := make([]error, n)
	var baseResult *ScenarioResult
	var baseErr error

	totalJobs := n
	if evalBaseline {
		totalJobs++
	}
	maxWidth := s.quorumWidth(packRun.model)
	for _, entry := range req.Scenarios.Entries {
		if w := s.quorumWidth(entry.Value.Model); w > maxWidth {
			maxWidth = w
		}
	}
	outerLimit := max(1, s.Cfg.MaxParallel/maxWidth)
	maxPar := min(outerLimit, totalJobs)
	if maxPar < 1 {
		maxPar = 1
	}
	sem := make(chan struct{}, maxPar)
	var wg sync.WaitGroup

	makeDecideReq := func(state any, hasState bool, scMedia []media.Input, scModel string) DecideRequest {
		m := scModel
		if m == "" {
			m = packRun.model
		}
		return DecideRequest{
			State:         state,
			HasState:      hasState,
			Media:         scMedia,
			PackSpec:      packRun.spec,
			Questions:     packRun.questions,
			Model:         m,
			MinConfidence: packRun.minConf,
			Escalate:      packRun.escalate,
		}
	}

	fanCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	if evalBaseline {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-fanCtx.Done():
				baseErr = fanCtx.Err()
				return
			}
			res, err := s.decideSingle(fanCtx, makeDecideReq(cloneJSON(req.BaseState), true, nil, ""))
			if err != nil {
				baseErr = fmt.Errorf("baseline: %w", err)
				cancel()
				return
			}
			sr := toScenarioResult(res)
			baseResult = &sr
		}()
	}

	for i, entry := range req.Scenarios.Entries {
		wg.Add(1)
		go func(idx int, key string, sc ScenarioInput) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-fanCtx.Done():
				errs[idx] = fanCtx.Err()
				return
			}

			state, hasState, err := resolveScenarioState(req.BaseState, req.HasBaseState, sc)
			if err != nil {
				errs[idx] = fmt.Errorf("scenario %q: %w", key, err)
				cancel()
				return
			}
			res, err := s.decideSingle(fanCtx, makeDecideReq(state, hasState, sc.Media, sc.Model))
			if err != nil {
				errs[idx] = fmt.Errorf("scenario %q: %w", key, err)
				cancel()
				return
			}
			results[idx] = toScenarioResult(res)
		}(i, entry.Key, entry.Value)
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return WhatIfResult{}, err
	}
	var fallbackErr error
	if baseErr != nil {
		if !errors.Is(baseErr, context.Canceled) {
			return WhatIfResult{}, baseErr
		}
		fallbackErr = baseErr
	}
	for _, err := range errs {
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				return WhatIfResult{}, err
			}
			if fallbackErr == nil {
				fallbackErr = err
			}
		}
	}
	if fallbackErr != nil {
		return WhatIfResult{}, fallbackErr
	}

	outScenarios := wire.NewOrderedMap[ScenarioResult]()
	var totalUsage wire.Usage
	models := make([]string, 0, n+1)
	tiers := make([]string, 0, n+1)
	if baseResult != nil {
		totalUsage.InputTokens += baseResult.Usage.InputTokens
		totalUsage.OutputTokens += baseResult.Usage.OutputTokens
		totalUsage.TotalTokens += baseResult.Usage.TotalTokens
		models = appendUniqueNonEmpty(models, baseResult.Model)
		tiers = appendUniqueNonEmpty(tiers, baseResult.Tier)
	}
	for i, entry := range req.Scenarios.Entries {
		outScenarios.Set(entry.Key, results[i])
		totalUsage.InputTokens += results[i].Usage.InputTokens
		totalUsage.OutputTokens += results[i].Usage.OutputTokens
		totalUsage.TotalTokens += results[i].Usage.TotalTokens
		models = appendUniqueNonEmpty(models, results[i].Model)
		tiers = appendUniqueNonEmpty(tiers, results[i].Tier)
	}
	totalUsage = totalUsage.Normalized()

	comp := buildComparison(packRun.questions, outScenarios, baseResult)
	sens := buildSensitivity(packRun.questions, outScenarios, baseResult)
	latency := float64(time.Since(started).Microseconds()) / 1000.0
	return WhatIfResult{
		Model:       strings.Join(models, ","),
		Tier:        strings.Join(tiers, ","),
		Pack:        packRun.spec.OutcomeHeader(),
		Baseline:    baseResult,
		Scenarios:   outScenarios,
		Comparison:  comp,
		Sensitivity: sens,
		Usage:       totalUsage,
		Meta: WhatIfMeta{
			ScenarioCount: n,
			LatencyMS:     math.Round(latency*100) / 100,
		},
	}, nil
}

func anyScenarioHasPatch(scenarios *wire.OrderedMap[ScenarioInput]) bool {
	if scenarios == nil {
		return false
	}
	for _, e := range scenarios.Entries {
		if e.Value.HasPatch {
			return true
		}
	}
	return false
}

func toScenarioResult(res DecideResult) ScenarioResult {
	uncertainCount := 0
	if res.Answers != nil {
		for _, a := range res.Answers.Entries {
			if a.Value.Uncertain {
				uncertainCount++
			}
		}
	}
	return ScenarioResult{
		Model:          res.Model,
		Tier:           res.Tier,
		Calibrated:     res.Calibrated,
		UncertainCount: uncertainCount,
		Pack:           res.Pack,
		Answers:        res.Answers,
		Usage:          res.Usage,
		Warnings:       res.Meta.Warnings,
	}
}

func appendUniqueNonEmpty(dst []string, val string) []string {
	val = strings.TrimSpace(val)
	if val == "" {
		return dst
	}
	for _, existing := range dst {
		if existing == val {
			return dst
		}
	}
	return append(dst, val)
}

func resolveScenarioState(base any, hasBase bool, sc ScenarioInput) (any, bool, error) {
	if sc.HasState && sc.HasPatch {
		return nil, false, errors.New("scenario cannot set both state and patch")
	}
	if sc.HasState {
		return sc.State, sc.State != nil || hasBase, nil
	}
	if sc.HasPatch {
		merged := mergeJSON(base, sc.Patch)
		return merged, merged != nil, nil
	}
	if hasBase {
		return cloneJSON(base), base != nil, nil
	}
	return nil, false, nil
}

// mergeJSON applies an RFC 7396 style merge patch without mutating base.
func mergeJSON(base, patch any) any {
	patchMap, patchIsMap := patch.(map[string]any)
	if !patchIsMap {
		return cloneJSON(patch)
	}
	baseMap, baseIsMap := base.(map[string]any)
	out := make(map[string]any)
	if baseIsMap {
		for k, v := range baseMap {
			out[k] = cloneJSON(v)
		}
	}
	for k, pv := range patchMap {
		if pv == nil {
			delete(out, k)
			continue
		}
		if existing, exists := out[k]; exists {
			out[k] = mergeJSON(existing, pv)
		} else {
			out[k] = mergeJSON(nil, pv)
		}
	}
	return out
}

func cloneJSON(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = cloneJSON(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = cloneJSON(val)
		}
		return out
	default:
		return v
	}
}

func buildComparison(qs *wire.OrderedMap[wire.Question], scenarios *wire.OrderedMap[ScenarioResult], baseline *ScenarioResult) *wire.OrderedMap[QuestionComparison] {
	comp := wire.NewOrderedMap[QuestionComparison]()
	if qs == nil || scenarios == nil {
		return comp
	}

	for _, qEntry := range qs.Entries {
		qid := qEntry.Key
		qType := qEntry.Value.Type
		qc := QuestionComparison{Type: qType}

		var baseAns EnrichedAnswer
		var hasBase bool
		if baseline != nil && baseline.Answers != nil {
			baseAns, hasBase = baseline.Answers.Get(qid)
			if hasBase && baseAns.Skipped {
				hasBase = false
			}
		}

		switch qType {
		case "noul", "score":
			type scored struct {
				name string
				val  float64
			}
			var vals []scored
			deltas := wire.NewOrderedMap[float64]()
			var flips []string

			var rawBaseVal *float64
			if hasBase {
				if qType == "noul" && baseAns.Noul != nil {
					rawBaseVal = baseAns.Noul
					bv := round6(*baseAns.Noul)
					qc.BaselineValue = &bv
				} else if qType == "score" && baseAns.Score != nil {
					rawBaseVal = baseAns.Score
					bv := round6(*baseAns.Score)
					qc.BaselineValue = &bv
				}
			}

			for _, scEntry := range scenarios.Entries {
				ans, ok := scEntry.Value.Answers.Get(qid)
				if !ok || ans.Skipped {
					continue
				}
				var vPtr *float64
				if qType == "noul" {
					vPtr = ans.Noul
				} else {
					vPtr = ans.Score
				}
				if vPtr != nil {
					vals = append(vals, scored{name: scEntry.Key, val: *vPtr})
					if rawBaseVal != nil {
						deltas.Set(scEntry.Key, round6(*vPtr-*rawBaseVal))
					}
				}
				if qType == "noul" && hasBase && baseAns.Noul != nil && ans.Noul != nil {
					if !baseAns.Uncertain && !ans.Uncertain && ((*ans.Noul >= 0.5) != (*baseAns.Noul >= 0.5)) {
						flips = append(flips, scEntry.Key)
					}
				}
			}
			if deltas.Len() > 0 {
				qc.DeltasVsBase = deltas
			}
			if len(flips) > 0 {
				qc.FlipsVsBase = flips
			}
			if len(vals) > 0 {
				minVal, maxVal := vals[0].val, vals[0].val
				for _, item := range vals[1:] {
					if item.val < minVal {
						minVal = item.val
					}
					if item.val > maxVal {
						maxVal = item.val
					}
				}
				delta := round6(maxVal - minVal)
				qc.Min = &minVal
				qc.Max = &maxVal
				qc.MaxDelta = &delta

				sort.SliceStable(vals, func(i, j int) bool {
					return vals[i].val > vals[j].val
				})
				ranking := make([]string, len(vals))
				for i, item := range vals {
					ranking[i] = item.name
				}
				qc.Ranking = ranking
			}

		case "choice":
			picks := wire.NewOrderedMap[string]()
			distinct := make(map[string]struct{})
			deltas := wire.NewOrderedMap[float64]()
			var flips []string
			var minMargin *float64

			if hasBase {
				qc.BaselinePick = baseAns.Choice
			}
			for _, scEntry := range scenarios.Entries {
				ans, ok := scEntry.Value.Answers.Get(qid)
				if !ok || ans.Skipped {
					continue
				}
				picks.Set(scEntry.Key, ans.Choice)
				distinct[ans.Choice] = struct{}{}
				if ans.Top2Margin != nil {
					if minMargin == nil || *ans.Top2Margin < *minMargin {
						m := *ans.Top2Margin
						minMargin = &m
					}
				}
				if hasBase && !baseAns.Refused && !ans.Refused && baseAns.Choice != "" && ans.Choice != "" {
					flippedBase := ans.Choice != baseAns.Choice
					if flippedBase {
						flips = append(flips, scEntry.Key)
					}
					deltas.Set(scEntry.Key, round6(choiceShift(baseAns, ans, flippedBase)))
				}
			}
			flipped := len(distinct) > 1
			qc.Picks = picks
			qc.Flipped = &flipped
			qc.MinMargin = minMargin
			if deltas.Len() > 0 {
				qc.DeltasVsBase = deltas
			}
			if len(flips) > 0 {
				qc.FlipsVsBase = flips
			}
		}

		comp.Set(qid, qc)
	}
	return comp
}

func buildSensitivity(qs *wire.OrderedMap[wire.Question], scenarios *wire.OrderedMap[ScenarioResult], baseline *ScenarioResult) []ScenarioSensitivity {
	if baseline == nil || baseline.Answers == nil || qs == nil || qs.Len() == 0 || scenarios == nil || scenarios.Len() == 0 {
		return nil
	}

	out := make([]ScenarioSensitivity, 0, scenarios.Len())
	for _, scEntry := range scenarios.Entries {
		var maxLev, sumLev float64
		var compared int
		var flippedQs []string

		for _, qEntry := range qs.Entries {
			qid := qEntry.Key
			q := qEntry.Value
			baseAns, okBase := baseline.Answers.Get(qid)
			scAns, okSc := scEntry.Value.Answers.Get(qid)
			if !okBase || !okSc || baseAns.Skipped || scAns.Skipped {
				continue
			}

			var lev float64
			var valid bool
			switch q.Type {
			case "noul":
				if baseAns.Noul != nil && scAns.Noul != nil {
					lev = math.Abs(*scAns.Noul - *baseAns.Noul)
					if lev > 1 {
						lev = 1
					}
					valid = true
					if !baseAns.Uncertain && !scAns.Uncertain && ((*scAns.Noul >= 0.5) != (*baseAns.Noul >= 0.5)) {
						flippedQs = append(flippedQs, qid)
					}
				}
			case "score":
				if baseAns.Score != nil && scAns.Score != nil {
					denom := float64(max(1, len(q.ScoreCriteria)-1))
					lev = math.Abs(*scAns.Score-*baseAns.Score) / denom
					if lev > 1 {
						lev = 1
					}
					valid = true
				}
			case "choice":
				if !baseAns.Refused && !scAns.Refused && baseAns.Choice != "" && scAns.Choice != "" {
					flippedBase := scAns.Choice != baseAns.Choice
					if flippedBase {
						flippedQs = append(flippedQs, qid)
					}
					lev = choiceShift(baseAns, scAns, flippedBase)
					valid = true
				}
			}
			if !valid {
				continue
			}
			compared++
			sumLev += lev
			if lev > maxLev {
				maxLev = lev
			}
		}

		meanLev := 0.0
		if compared > 0 {
			meanLev = sumLev / float64(compared)
		}
		out = append(out, ScenarioSensitivity{
			Scenario:     scEntry.Key,
			MaxLeverage:  round6(maxLev),
			MeanLeverage: round6(meanLev),
			FlipCount:    len(flippedQs),
			FlippedQs:    flippedQs,
		})
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].MaxLeverage != out[j].MaxLeverage {
			return out[i].MaxLeverage > out[j].MaxLeverage
		}
		if out[i].MeanLeverage != out[j].MeanLeverage {
			return out[i].MeanLeverage > out[j].MeanLeverage
		}
		return out[i].FlipCount > out[j].FlipCount
	})
	return out
}

func choiceShift(baseAns, scAns EnrichedAnswer, flippedBase bool) float64 {
	if baseAns.Probabilities != nil && scAns.Probabilities != nil &&
		baseAns.Probabilities.Len() > 0 && scAns.Probabilities.Len() > 0 {
		sumAbs := 0.0
		seen := make(map[string]struct{}, baseAns.Probabilities.Len()+scAns.Probabilities.Len())
		for _, e := range baseAns.Probabilities.Entries {
			seen[e.Key] = struct{}{}
			pSc, _ := scAns.Probabilities.Get(e.Key)
			sumAbs += math.Abs(pSc - e.Value)
		}
		for _, e := range scAns.Probabilities.Entries {
			if _, ok := seen[e.Key]; ok {
				continue
			}
			sumAbs += math.Abs(e.Value)
		}
		tvd := 0.5 * sumAbs
		if tvd > 1 {
			return 1
		}
		return tvd
	}
	if flippedBase {
		return 1
	}
	return 0
}

func round6(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}
