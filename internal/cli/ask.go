package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/roundhouse-is/what-if/internal/decide"
	"github.com/roundhouse-is/what-if/internal/media"
)

func newAskCmd(flags *PersistentFlags) *cobra.Command {
	var stateSpec string
	var mediaPaths []string
	var packRef string
	var qf questionFlags
	var ef escalateFlags
	var minConf float64
	var failUncertain bool
	var failVerdict bool
	var jsonOut bool

	cmd := &cobra.Command{
		Use:   "ask",
		Short: "Evaluate one state and optional media files",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, err := loadService(flags)
			if err != nil {
				return err
			}
			defer func() { _ = svc.Close() }()
			stateVal, hasState, err := parseStateSpec(cmd.InOrStdin(), stateSpec, cmd.Flags().Changed("state"))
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

			mediaInputs := make([]media.Input, 0, len(mediaPaths))
			for _, mp := range mediaPaths {
				mp = strings.TrimSpace(mp)
				if mp != "" {
					mediaInputs = append(mediaInputs, media.Input{Path: mp})
				}
			}

			req := decide.DecideRequest{
				State:     stateVal,
				HasState:  hasState,
				Media:     mediaInputs,
				PackSpec:  p,
				Questions: qs,
				Model:     flags.Model,
				Escalate:  escOpt,
			}
			if cmd.Flags().Changed("min-confidence") {
				req.MinConfidence = &minConf
			}

			single, _, err := svc.Decide(cmd.Context(), req)
			if err != nil {
				return err
			}

			if jsonOut {
				if err := writeJSON(cmd.OutOrStdout(), single); err != nil {
					return err
				}
			} else {
				renderAskTable(cmd, single)
				if stateStr, ok := stateVal.(string); ok {
					renderSpanHighlights(cmd.OutOrStdout(), stateStr, single.Answers, shouldUseColor(cmd.OutOrStdout()))
				}
			}

			if failVerdict && single.Pack != nil {
				switch single.Pack.Verdict {
				case "fail":
					return &ExitError{Code: 1, Err: fmt.Errorf("pack %q verdict: fail", single.Pack.Name)}
				case "uncertain":
					return &ExitError{Code: 2, Err: fmt.Errorf("pack %q verdict: uncertain", single.Pack.Name)}
				}
			}
			if failUncertain && hasUncertainAnswer(single) {
				return &ExitError{Code: 2, Err: errors.New("one or more answers fell below min_confidence")}
			}
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVar(&stateSpec, "state", "", "Input state string, JSON, @filepath, or '-' for stdin")
	f.StringArrayVar(&mediaPaths, "media", nil, "Local image, audio, video, or document path (repeatable)")
	f.StringVar(&packRef, "pack", "", "Named decision pack or path to .toml/.json pack file")
	addQuestionFlags(cmd, &qf)
	addEscalateFlags(cmd, &ef)
	f.Float64Var(&minConf, "min-confidence", 0, "Override abstention confidence threshold [0, 1]")
	f.BoolVar(&failUncertain, "fail-uncertain", false, "Exit with code 2 if any answer has uncertain=true")
	f.BoolVar(&failVerdict, "fail-verdict", false, "Exit with code 1 on pack fail verdict or 2 on uncertain verdict")
	f.BoolVar(&jsonOut, "json", false, "Emit JSON output")
	return cmd
}

func renderAskTable(cmd *cobra.Command, res *decide.DecideResult) {
	out := cmd.OutOrStdout()
	tier := res.Tier
	if tier == "" {
		tier = "-"
	}
	_, _ = fmt.Fprintf(out, "model=%s  tier=%s  calibrated=%t  tokens=%d  latency=%.1fms\n", res.Model, tier, res.Calibrated, res.Usage.TotalTokens, res.Meta.LatencyMS)
	if res.Pack != nil {
		verdict := res.Pack.Verdict
		if verdict == "" {
			verdict = "-"
		}
		_, _ = fmt.Fprintf(out, "pack=%s  version=%s  verdict=%s\n", res.Pack.Name, res.Pack.Version, verdict)
	}
	if res.Meta.Quorum != "" {
		_, _ = fmt.Fprintf(out, "quorum=%s  members=%d\n", res.Meta.Quorum, len(res.Meta.QuorumVotes))
	}
	tw := newTabWriter(out)
	_, _ = fmt.Fprintln(tw, "ID\tTYPE\tANSWER\tCONFIDENCE\tUNCERTAIN")
	for _, e := range res.Answers.Entries {
		a := e.Value
		conf := "-"
		if a.Confidence != nil {
			conf = fmt.Sprintf("%.3f", *a.Confidence)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%t\n", e.Key, a.Type, formatAnswerSummary(a), conf, a.Uncertain)
	}
	_ = tw.Flush()
}

func hasUncertainAnswer(res *decide.DecideResult) bool {
	if res == nil || res.Answers == nil {
		return false
	}
	for _, e := range res.Answers.Entries {
		if e.Value.Uncertain {
			return true
		}
	}
	return false
}
