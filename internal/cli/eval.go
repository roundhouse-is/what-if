package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/roundhouse-is/what-if/internal/eval"
)

func newEvalCmd(flags *PersistentFlags) *cobra.Command {
	var datasetPath string
	var packRef string
	var qf questionFlags
	var ef escalateFlags
	var thresholdsSpec string
	var bins int
	var targetAccuracy float64
	var minConf float64
	var maxECE float64
	var maxBrier float64
	var minCoverage float64
	var parallel int
	var jsonOut bool

	cmd := &cobra.Command{
		Use:   "eval",
		Short: "Evaluate empirical calibration, Brier score, and confidence cutoffs on a JSONL dataset",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(datasetPath) == "" {
				return errors.New("--dataset is required")
			}
			svc, err := loadService(flags)
			if err != nil {
				return err
			}
			defer func() { _ = svc.Close() }()

			p, qs, _, err := resolveCLIPack(svc.Packs, packRef, qf)
			if err != nil {
				return err
			}
			escOpt, err := ef.resolve()
			if err != nil {
				return err
			}
			thresholds, err := parseFloatCSV(thresholdsSpec)
			if err != nil {
				return fmt.Errorf("--thresholds: %w", err)
			}

			opts := eval.Options{
				PackSpec:       p,
				Questions:      qs,
				Model:          flags.Model,
				Escalate:       escOpt,
				Thresholds:     thresholds,
				Bins:           bins,
				TargetAccuracy: targetAccuracy,
				Parallel:       parallel,
			}
			if cmd.Flags().Changed("min-confidence") {
				v := minConf
				opts.MinConfidence = &v
			}
			if cmd.Flags().Changed("max-ece") {
				v := maxECE
				opts.MaxECE = &v
			}
			if cmd.Flags().Changed("max-brier") {
				v := maxBrier
				opts.MaxBrier = &v
			}
			if cmd.Flags().Changed("min-coverage") {
				v := minCoverage
				opts.MinCoverage = &v
			}

			var r io.Reader
			if datasetPath == "-" {
				r = cmd.InOrStdin()
			} else {
				f, err := os.Open(datasetPath)
				if err != nil {
					return fmt.Errorf("open dataset %q: %w", datasetPath, err)
				}
				defer func() { _ = f.Close() }()
				r = f
			}

			report, err := eval.Run(cmd.Context(), svc, r, opts)
			if err != nil {
				return err
			}

			if jsonOut {
				if err := writeJSON(cmd.OutOrStdout(), report); err != nil {
					return err
				}
			} else {
				renderEvalTable(cmd.OutOrStdout(), report)
			}

			if !report.Gates.Passed {
				return &ExitError{
					Code: 2,
					Err:  errors.New(strings.Join(report.Gates.Failures, "; ")),
				}
			}
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVar(&datasetPath, "dataset", "", "Path to labeled JSONL evaluation dataset (or '-' for stdin)")
	f.StringVar(&packRef, "pack", "", "Named decision pack or path to .toml/.json pack file")
	addQuestionFlags(cmd, &qf)
	addEscalateFlags(cmd, &ef)
	f.StringVar(&thresholdsSpec, "thresholds", "0.0,0.5,0.6,0.7,0.75,0.8,0.85,0.9,0.95", "Comma-separated min_confidence thresholds to sweep")
	f.IntVar(&bins, "bins", 10, "Number of calibration bins (>= 1)")
	f.Float64Var(&targetAccuracy, "target-accuracy", 0.95, "Target selective accuracy for recommended min_confidence")
	f.Float64Var(&minConf, "min-confidence", 0, "Operating min_confidence threshold [0, 1]")
	f.Float64Var(&maxECE, "max-ece", 0, "Fail with exit code 2 if Expected Calibration Error exceeds limit")
	f.Float64Var(&maxBrier, "max-brier", 0, "Fail with exit code 2 if Brier score exceeds limit")
	f.Float64Var(&minCoverage, "min-coverage", 0, "Fail with exit code 2 if coverage at operating threshold falls below limit")
	f.IntVar(&parallel, "parallel", 0, "Max concurrent evaluations (defaults to max_parallel config)")
	f.BoolVar(&jsonOut, "json", false, "Emit JSON output")
	return cmd
}

func parseFloatCSV(spec string) ([]float64, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return nil, errors.New("value must not be empty")
	}
	parts := strings.Split(trimmed, ",")
	out := make([]float64, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, errors.New("contains empty threshold entry")
		}
		v, err := strconv.ParseFloat(p, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid threshold %q: %w", p, err)
		}
		out = append(out, v)
	}
	return out, nil
}

func renderEvalTable(out io.Writer, rep eval.Report) {
	model := rep.Model
	if model == "" {
		model = "-"
	}
	tier := rep.Tier
	if tier == "" {
		tier = "-"
	}
	_, _ = fmt.Fprintf(
		out,
		"model=%s  tier=%s  calibrated=%t  cases=%d  samples=%d  accuracy=%.4f  ece=%.4f  ace=%.4f  brier=%.4f  log_loss=%.4f  aurc=%.4f  latency=%.1fms\n",
		model, tier, rep.Calibrated, rep.Cases, rep.Samples,
		rep.Overall.Accuracy, rep.Overall.ECE, rep.Overall.ACE, rep.Overall.Brier, rep.Overall.LogLoss, rep.Overall.AURC, rep.LatencyMS,
	)
	if rep.Pack != nil {
		_, _ = fmt.Fprintf(out, "pack=%s  version=%s\n", rep.Pack.Name, rep.Pack.Version)
	}

	if len(rep.Questions) > 1 {
		_, _ = fmt.Fprintln(out)
		qtw := newTabWriter(out)
		_, _ = fmt.Fprintln(qtw, "QUESTION\tTYPE\tSAMPLES\tACCURACY\tECE\tBRIER\tLOG_LOSS")
		for _, q := range rep.Questions {
			_, _ = fmt.Fprintf(qtw, "%s\t%s\t%d\t%.4f\t%.4f\t%.4f\t%.4f\n",
				q.ID, q.Type, q.Metrics.Scored, q.Metrics.Accuracy, q.Metrics.ECE, q.Metrics.Brier, q.Metrics.LogLoss)
		}
		_ = qtw.Flush()
	}

	_, _ = fmt.Fprintln(out)
	ctw := newTabWriter(out)
	_, _ = fmt.Fprintln(ctw, "THRESHOLD\tCOVERAGE\tSELECTIVE_ACC\tANSWERED\tABSTAINED")
	for _, pt := range rep.Overall.Curve {
		accStr := "-"
		if pt.SelectiveAccuracy != nil {
			accStr = fmt.Sprintf("%.4f", *pt.SelectiveAccuracy)
		}
		_, _ = fmt.Fprintf(ctw, "%.2f\t%.4f\t%s\t%d\t%d\n", pt.Threshold, pt.Coverage, accStr, pt.Answered, pt.Abstained)
	}
	_ = ctw.Flush()

	if rep.Overall.RecommendedMinConfidence != nil {
		hintTier := rep.Tier
		if hintTier == "" {
			hintTier = "fast"
		}
		_, _ = fmt.Fprintf(out, "\nrecommended operating point (target_accuracy >= %.2f):\n[tiers.%s]\nmin_confidence = %.2f\n",
			rep.TargetAccuracy, hintTier, *rep.Overall.RecommendedMinConfidence)
	} else {
		_, _ = fmt.Fprintf(out, "\nrecommended operating point: none achieved target_accuracy >= %.2f with coverage > 0\n", rep.TargetAccuracy)
	}

	if rep.Gates.Passed {
		_, _ = fmt.Fprintln(out, "gates: PASS")
	} else {
		_, _ = fmt.Fprintf(out, "gates: FAIL (%s)\n", strings.Join(rep.Gates.Failures, "; "))
	}
}
