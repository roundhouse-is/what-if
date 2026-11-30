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
	var scenarioSpecs []string
	var qf questionFlags
	var ef escalateFlags
	var minConf float64
	var failUncertain bool
	var jsonOut bool

	cmd := &cobra.Command{
		Use:   "compare",
		Short: "Compare 2 to 16 counterfactual scenarios",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, err := loadService(flags)
			if err != nil {
				return err
			}
			baseVal, hasBase, err := parseStateSpec(cmd.InOrStdin(), baseStateSpec, cmd.Flags().Changed("base-state"))
			if err != nil {
				return err
			}
			scenarios, err := parseScenarioSpecs(cmd, scenarioSpecs)
			if err != nil {
				return err
			}
			qs, err := qf.build()
			if err != nil {
				return err
			}
			escOpt, err := ef.resolve()
			if err != nil {
				return err
			}

			req := decide.WhatIfRequest{
				BaseState:    baseVal,
				HasBaseState: hasBase,
				Scenarios:    scenarios,
				Questions:    qs,
				Model:        flags.Model,
				Escalate:     escOpt,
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

			if failUncertain && anyUncertainScenario(res) {
				return &ExitError{Code: 2, Err: errors.New("one or more scenario answers fell below min_confidence")}
			}
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVar(&baseStateSpec, "base-state", "", "Shared baseline state string, JSON, @filepath, or '-' for stdin")
	f.StringArrayVar(&scenarioSpecs, "scenario", nil, "Candidate scenario: name=@file or name=value (repeatable, 2..16)")
	addQuestionFlags(cmd, &qf)
	addEscalateFlags(cmd, &ef)
	f.Float64Var(&minConf, "min-confidence", 0, "Override abstention confidence threshold [0, 1]")
	f.BoolVar(&failUncertain, "fail-uncertain", false, "Exit with code 2 if any answer has uncertain=true")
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
	tw := newTabWriter(out)
	_, _ = fmt.Fprintln(tw, "QUESTION\tTYPE\tSUMMARY\tDETAIL")
	for _, e := range res.Comparison.Entries {
		c := e.Value
		switch c.Type {
		case "choice":
			picks := make([]string, 0)
			if c.Picks != nil {
				for _, pe := range c.Picks.Entries {
					picks = append(picks, pe.Key+"="+pe.Value)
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
		default:
			delta := "-"
			if c.MaxDelta != nil {
				delta = fmt.Sprintf("max_delta=%.3f", *c.MaxDelta)
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\trank=[%s]\t%s\n", e.Key, c.Type, strings.Join(c.Ranking, " > "), delta)
		}
	}
	_ = tw.Flush()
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
