package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/roundhouse-is/what-if/internal/decide"
	"github.com/roundhouse-is/what-if/internal/wire"
)

func newCompareCmd(flags *PersistentFlags) *cobra.Command {
	var baseStateSpec string
	var includeBaseline bool
	var noBaseline bool
	var scenarioSpecs []string
	var packRef string
	var qf questionFlags
	var ef escalateFlags
	var minConf float64
	var failUncertain bool
	var failVerdict bool
	var jsonOut bool

	cmd := &cobra.Command{
		Use:   "compare",
		Short: "Compare 2 to 16 counterfactual scenarios",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if includeBaseline && noBaseline {
				return errors.New("cannot combine --include-baseline and --no-baseline")
			}
			svc, err := loadService(flags)
			if err != nil {
				return err
			}
			defer func() { _ = svc.Close() }()
			baseVal, hasBase, err := parseStateSpec(cmd.InOrStdin(), baseStateSpec, cmd.Flags().Changed("base-state"))
			if err != nil {
				return err
			}
			scenarios, err := parseScenarioSpecs(cmd, scenarioSpecs)
			if err != nil {
				return err
			}
			p, qs, hasSpans, err := resolveCLIPack(svc.Packs, packRef, qf)
			if err != nil {
				return err
			}
			if err := validatePackFailVerdict(p, failVerdict); err != nil {
				return err
			}
			if hasSpans {
				svc.Cfg.EnableSpans = true
			}
			escOpt, err := ef.resolve()
			if err != nil {
				return err
			}

			req := decide.WhatIfRequest{
				BaseState:    baseVal,
				HasBaseState: hasBase,
				Scenarios:    scenarios,
				PackSpec:     p,
				Questions:    qs,
				Model:        flags.Model,
				Escalate:     escOpt,
			}
			if includeBaseline {
				v := true
				req.IncludeBaseline = &v
			} else if noBaseline {
				v := false
				req.IncludeBaseline = &v
			}
			if cmd.Flags().Changed("min-confidence") {
				req.MinConfidence = &minConf
			}

			res, err := svc.WhatIf(cmd.Context(), req)
			if err != nil {
				return err
			}

			if jsonOut {
				if err := writeJSON(cmd.OutOrStdout(), res); err != nil {
					return err
				}
			} else {
				renderCompareTable(cmd, res)
			}

			if failVerdict {
				if err := checkCompareVerdictExit(res); err != nil {
					return err
				}
			}
			if failUncertain && anyUncertainScenario(res) {
				return &ExitError{Code: 2, Err: errors.New("one or more scenario answers fell below min_confidence")}
			}
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVar(&baseStateSpec, "base-state", "", "Shared baseline state string, JSON, @filepath, or '-' for stdin")
	f.BoolVar(&includeBaseline, "include-baseline", false, "Force evaluating base_state as a baseline anchor")
	f.BoolVar(&noBaseline, "no-baseline", false, "Skip evaluating base_state as a baseline anchor")
	f.StringArrayVar(&scenarioSpecs, "scenario", nil, "Candidate scenario: name=@file or name=value (repeatable, 2..16)")
	f.StringVar(&packRef, "pack", "", "Named decision pack or path to .toml/.json pack file")
	addQuestionFlags(cmd, &qf)
	addEscalateFlags(cmd, &ef)
	f.Float64Var(&minConf, "min-confidence", 0, "Override abstention confidence threshold [0, 1]")
	f.BoolVar(&failUncertain, "fail-uncertain", false, "Exit with code 2 if any answer has uncertain=true")
	f.BoolVar(&failVerdict, "fail-verdict", false, "Exit with code 1 if any scenario pack verdict fails or 2 if uncertain")
	f.BoolVar(&jsonOut, "json", false, "Emit JSON output")
	return cmd
}

func parseScenarioSpecs(cmd *cobra.Command, specs []string) (*wire.OrderedMap[decide.ScenarioInput], error) {
	out := wire.NewOrderedMap[decide.ScenarioInput]()
	for _, spec := range specs {
		name, valSpec, err := splitIDSpec(spec)
		if err != nil {
			return nil, fmt.Errorf("--scenario %q: %w", spec, err)
		}
		rawVal, _, err := parseStateSpec(cmd.InOrStdin(), valSpec, true)
		if err != nil {
			return nil, fmt.Errorf("--scenario %q: %w", name, err)
		}
		sc, err := coerceScenarioInput(rawVal)
		if err != nil {
			return nil, fmt.Errorf("--scenario %q: %w", name, err)
		}
		out.Set(name, sc)
	}
	return out, nil
}

func coerceScenarioInput(raw any) (decide.ScenarioInput, error) {
	m, ok := raw.(map[string]any)
	if ok && isScenarioWrapperObject(m) {
		b, err := json.Marshal(m)
		if err != nil {
			return decide.ScenarioInput{}, err
		}
		var sc decide.ScenarioInput
		if err := json.Unmarshal(b, &sc); err != nil {
			return decide.ScenarioInput{}, err
		}
		return sc, nil
	}
	return decide.ScenarioInput{
		State:    raw,
		HasState: true,
	}, nil
}

func isScenarioWrapperObject(m map[string]any) bool {
	if len(m) == 0 {
		return false
	}
	for k := range m {
		switch k {
		case "state", "patch", "media", "model":
		default:
			return false
		}
	}
	return true
}

func renderCompareTable(cmd *cobra.Command, res decide.WhatIfResult) {
	out := cmd.OutOrStdout()
	model := res.Model
	if model == "" {
		model = "-"
	}
	tier := res.Tier
	if tier == "" {
		tier = "-"
	}
	_, _ = fmt.Fprintf(out, "model=%s  tier=%s  scenarios=%d  tokens=%d  latency=%.1fms\n", model, tier, res.Meta.ScenarioCount, res.Usage.TotalTokens, res.Meta.LatencyMS)
	if res.Pack != nil {
		_, _ = fmt.Fprintf(out, "pack=%s  version=%s\n", res.Pack.Name, res.Pack.Version)
	}
	tw := newTabWriter(out)
	_, _ = fmt.Fprintln(tw, "QUESTION\tTYPE\tSUMMARY\tDETAIL")
	for _, e := range res.Comparison.Entries {
		c := e.Value
		switch c.Type {
		case "choice":
			flipSet := make(map[string]bool, len(c.FlipsVsBase))
			for _, name := range c.FlipsVsBase {
				flipSet[name] = true
			}
			picks := make([]string, 0)
			if c.BaselinePick != "" {
				picks = append(picks, "BASE="+c.BaselinePick)
			}
			if c.Picks != nil {
				for _, pe := range c.Picks.Entries {
					lbl := pe.Key + "=" + pe.Value
					if flipSet[pe.Key] {
						lbl += "[FLIP]"
					}
					picks = append(picks, lbl)
				}
			}
			flipped := false
			if c.Flipped != nil {
				flipped = *c.Flipped
			}
			margin := "-"
			if c.MinMargin != nil {
				margin = fmt.Sprintf("min_margin=%.3f", *c.MinMargin)
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\tflipped=%t %s\n", e.Key, c.Type, strings.Join(picks, ", "), flipped, margin)
		case "span":
			var counts []string
			if res.Baseline != nil && res.Baseline.Answers != nil {
				if ba, ok := res.Baseline.Answers.Get(e.Key); ok {
					counts = append(counts, fmt.Sprintf("BASE=%d", len(ba.Spans)))
				}
			}
			if res.Scenarios != nil {
				for _, se := range res.Scenarios.Entries {
					if sa, ok := se.Value.Answers.Get(e.Key); ok {
						counts = append(counts, fmt.Sprintf("%s=%d", se.Key, len(sa.Spans)))
					}
				}
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\tspans=[%s]\t-\n", e.Key, c.Type, strings.Join(counts, ", "))
		default:
			summary := fmt.Sprintf("rank=[%s]", strings.Join(c.Ranking, " > "))
			if c.BaselineValue != nil {
				summary = fmt.Sprintf("base=%.3f  %s", *c.BaselineValue, summary)
			}
			detailParts := make([]string, 0, 3)
			if c.MaxDelta != nil {
				detailParts = append(detailParts, fmt.Sprintf("max_delta=%.3f", *c.MaxDelta))
			} else {
				detailParts = append(detailParts, "-")
			}
			if c.DeltasVsBase != nil && c.DeltasVsBase.Len() > 0 {
				var ds []string
				for _, de := range c.DeltasVsBase.Entries {
					ds = append(ds, fmt.Sprintf("%s=%+.3f", de.Key, de.Value))
				}
				detailParts = append(detailParts, "delta=["+strings.Join(ds, ", ")+"]")
			}
			if len(c.FlipsVsBase) > 0 {
				detailParts = append(detailParts, "flips=["+strings.Join(c.FlipsVsBase, ",")+"]")
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", e.Key, c.Type, summary, strings.Join(detailParts, " "))
		}
	}
	_ = tw.Flush()

	if len(res.Sensitivity) > 0 {
		_, _ = fmt.Fprintln(out)
		stw := newTabWriter(out)
		_, _ = fmt.Fprintln(stw, "SENSITIVITY\tMAX_LEVERAGE\tMEAN_LEVERAGE\tFLIPS")
		for _, s := range res.Sensitivity {
			flips := fmt.Sprintf("%d", s.FlipCount)
			if len(s.FlippedQs) > 0 {
				flips = fmt.Sprintf("%d (%s)", s.FlipCount, strings.Join(s.FlippedQs, ","))
			}
			_, _ = fmt.Fprintf(stw, "%s\t%.3f\t%.3f\t%s\n", s.Scenario, s.MaxLeverage, s.MeanLeverage, flips)
		}
		_ = stw.Flush()
	}

	if res.Pack != nil && res.Scenarios != nil {
		var verdicts []string
		if res.Baseline != nil && res.Baseline.Pack != nil && res.Baseline.Pack.Verdict != "" {
			verdicts = append(verdicts, fmt.Sprintf("baseline\t%s", res.Baseline.Pack.Verdict))
		}
		for _, se := range res.Scenarios.Entries {
			if se.Value.Pack != nil && se.Value.Pack.Verdict != "" {
				verdicts = append(verdicts, fmt.Sprintf("%s\t%s", se.Key, se.Value.Pack.Verdict))
			}
		}
		if len(verdicts) > 0 {
			_, _ = fmt.Fprintln(out)
			vtw := newTabWriter(out)
			_, _ = fmt.Fprintln(vtw, "SCENARIO\tVERDICT")
			for _, line := range verdicts {
				_, _ = fmt.Fprintln(vtw, line)
			}
			_ = vtw.Flush()
		}
	}
}

func checkCompareVerdictExit(res decide.WhatIfResult) error {
	if res.Scenarios == nil {
		return nil
	}
	var failed, uncertain []string
	for _, e := range res.Scenarios.Entries {
		if e.Value.Pack == nil {
			continue
		}
		switch e.Value.Pack.Verdict {
		case "fail":
			failed = append(failed, e.Key)
		case "uncertain":
			uncertain = append(uncertain, e.Key)
		}
	}
	if len(failed) > 0 {
		return &ExitError{Code: 1, Err: fmt.Errorf("scenario pack verdict failed: %s", strings.Join(failed, ", "))}
	}
	if len(uncertain) > 0 {
		return &ExitError{Code: 2, Err: fmt.Errorf("scenario pack verdict uncertain: %s", strings.Join(uncertain, ", "))}
	}
	return nil
}

func anyUncertainScenario(res decide.WhatIfResult) bool {
	if res.Scenarios == nil {
		return false
	}
	for _, e := range res.Scenarios.Entries {
		if e.Value.UncertainCount > 0 {
			return true
		}
	}
	return false
}
