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
	BaseState     any
	HasBaseState  bool
	Scenarios     *wire.OrderedMap[ScenarioInput]
	Questions     *wire.OrderedMap[wire.Question]
	Model         string
	MinConfidence *float64
	Escalate      *bool
}

// ScenarioResult holds the evaluated decision output for one scenario.
type ScenarioResult struct {
	Model          string                           `json:"model"`
	Tier           string                           `json:"tier,omitempty"`
	Calibrated     bool                             `json:"calibrated"`
	UncertainCount int                              `json:"uncertain_count"`
	Answers        *wire.OrderedMap[EnrichedAnswer] `json:"answers"`
	Usage          wire.Usage                       `json:"usage"`
	Warnings       []string                         `json:"warnings,omitempty"`
}

// QuestionComparison summarizes cross-scenario divergence for one question.
type QuestionComparison struct {
	Type      string                   `json:"type"`
	Min       *float64                 `json:"min,omitempty"`
	Max       *float64                 `json:"max,omitempty"`
	MaxDelta  *float64                 `json:"max_delta,omitempty"`
	Ranking   []string                 `json:"ranking,omitempty"`
	Picks     *wire.OrderedMap[string] `json:"picks,omitempty"`
	Flipped   *bool                    `json:"flipped,omitempty"`
	MinMargin *float64                 `json:"min_margin,omitempty"`
}

// WhatIfMeta holds aggregate run metadata for a what_if matrix call.
type WhatIfMeta struct {
	ScenarioCount int     `json:"scenario_count"`
	LatencyMS     float64 `json:"latency_ms"`
}

// WhatIfResult is the structured counterfactual comparison output.
type WhatIfResult struct {
	Model      string                               `json:"model"`
	Tier       string                               `json:"tier,omitempty"`
	Scenarios  *wire.OrderedMap[ScenarioResult]     `json:"scenarios"`
	Comparison *wire.OrderedMap[QuestionComparison] `json:"comparison"`
	Usage      wire.Usage                           `json:"usage"`
	Meta       WhatIfMeta                           `json:"meta"`
}

// WhatIf evaluates 2 to 16 scenarios in bounded parallel and builds delta/flip comparisons.
func (s *Service) WhatIf(ctx context.Context, req WhatIfRequest) (WhatIfResult, error) {
	if req.MinConfidence != nil && (*req.MinConfidence < 0 || *req.MinConfidence > 1) {
		return WhatIfResult{}, fmt.Errorf("min_confidence must be in [0, 1], got %g", *req.MinConfidence)
	}
	if err := ValidateQuestions(s.Cfg, req.Questions); err != nil {
		return WhatIfResult{}, err
	}
	if req.Scenarios == nil || req.Scenarios.Len() < MinWhatIfScenarios || req.Scenarios.Len() > MaxWhatIfScenarios {
		n := req.Scenarios.Len()
		return WhatIfResult{}, fmt.Errorf("what_if requires %d to %d scenarios, got %d", MinWhatIfScenarios, MaxWhatIfScenarios, n)
	}

	started := time.Now()
	n := req.Scenarios.Len()
	results := make([]ScenarioResult, n)
	errs := make([]error, n)

	maxPar := min(s.Cfg.MaxParallel, n)
	if maxPar < 1 {
		maxPar = 1
	}
	sem := make(chan struct{}, maxPar)
	var wg sync.WaitGroup

	for i, entry := range req.Scenarios.Entries {
		wg.Add(1)
		go func(idx int, key string, sc ScenarioInput) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				errs[idx] = ctx.Err()
				return
			}

			state, hasState, err := resolveScenarioState(req.BaseState, req.HasBaseState, sc)
			if err != nil {
				errs[idx] = fmt.Errorf("scenario %q: %w", key, err)
				return
			}
			model := sc.Model
			if model == "" {
				model = req.Model
			}
			res, err := s.decideSingle(ctx, DecideRequest{
				State:         state,
				HasState:      hasState,
				Media:         sc.Media,
				Questions:     req.Questions,
				Model:         model,
				MinConfidence: req.MinConfidence,
				Escalate:      req.Escalate,
			})
			if err != nil {
				errs[idx] = fmt.Errorf("scenario %q: %w", key, err)
				return
			}
			uncertainCount := 0
			if res.Answers != nil {
				for _, a := range res.Answers.Entries {
					if a.Value.Uncertain {
						uncertainCount++
					}
				}
			}
			results[idx] = ScenarioResult{
				Model:          res.Model,
				Tier:           res.Tier,
				Calibrated:     res.Calibrated,
				UncertainCount: uncertainCount,
				Answers:        res.Answers,
				Usage:          res.Usage,
				Warnings:       res.Meta.Warnings,
			}
		}(i, entry.Key, entry.Value)
	}
	wg.Wait()

	for _, err := range errs {
		if err != nil {
			return WhatIfResult{}, err
		}
	}

	outScenarios := wire.NewOrderedMap[ScenarioResult]()
	var totalUsage wire.Usage
	models := make([]string, 0, n)
	tiers := make([]string, 0, n)
	for i, entry := range req.Scenarios.Entries {
		outScenarios.Set(entry.Key, results[i])
		totalUsage.InputTokens += results[i].Usage.InputTokens
		totalUsage.OutputTokens += results[i].Usage.OutputTokens
		totalUsage.TotalTokens += results[i].Usage.TotalTokens
		models = appendUniqueNonEmpty(models, results[i].Model)
		tiers = appendUniqueNonEmpty(tiers, results[i].Tier)
	}
	totalUsage = totalUsage.Normalized()

	comp := buildComparison(req.Questions, outScenarios)
	latency := float64(time.Since(started).Microseconds()) / 1000.0
	return WhatIfResult{
		Model:      strings.Join(models, ","),
		Tier:       strings.Join(tiers, ","),
		Scenarios:  outScenarios,
		Comparison: comp,
		Usage:      totalUsage,
		Meta: WhatIfMeta{
			ScenarioCount: n,
			LatencyMS:     math.Round(latency*100) / 100,
		},
	}, nil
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

func buildComparison(qs *wire.OrderedMap[wire.Question], scenarios *wire.OrderedMap[ScenarioResult]) *wire.OrderedMap[QuestionComparison] {
	comp := wire.NewOrderedMap[QuestionComparison]()
	if qs == nil || scenarios == nil {
		return comp
	}

	for _, qEntry := range qs.Entries {
		qid := qEntry.Key
		qType := qEntry.Value.Type
		qc := QuestionComparison{Type: qType}

		switch qType {
		case "noul", "score":
			type scored struct {
				name string
				val  float64
			}
			var vals []scored
			for _, scEntry := range scenarios.Entries {
				ans, ok := scEntry.Value.Answers.Get(qid)
				if !ok {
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
				}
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
				delta := math.Round((maxVal-minVal)*1e6) / 1e6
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
			var minMargin *float64
			for _, scEntry := range scenarios.Entries {
				ans, ok := scEntry.Value.Answers.Get(qid)
				if !ok {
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
			}
			flipped := len(distinct) > 1
			qc.Picks = picks
			qc.Flipped = &flipped
			qc.MinMargin = minMargin
		}

		comp.Set(qid, qc)
	}
	return comp
}
