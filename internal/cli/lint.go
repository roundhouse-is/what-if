package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/roundhouse-is/what-if/internal/lint"
	"github.com/roundhouse-is/what-if/internal/pack"
)

func newLintCmd(flags *PersistentFlags) *cobra.Command {
	var packRef string
	var qf questionFlags
	var ef escalateFlags
	var semantic bool
	var minConf float64
	var strict bool
	var jsonOut bool

	cmd := &cobra.Command{
		Use:   "lint",
		Short: "Check question schemas against question-design best practices",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			escOpt, err := ef.resolve()
			if err != nil {
				return err
			}
			var minConfPtr *float64
			if cmd.Flags().Changed("min-confidence") {
				if minConf < 0 || minConf > 1 {
					return fmt.Errorf("min-confidence must be in [0, 1], got %g", minConf)
				}
				v := minConf
				minConfPtr = &v
			}

			cfg, err := loadConfig(flags)
			if err != nil {
				return err
			}
			var reg *pack.Registry
			if strings.TrimSpace(packRef) != "" {
				reg, err = pack.LoadDirs(cfg.EffectivePackDirs(), true)
				if err != nil {
					return err
				}
			}
			p, qs, hasSpans, err := resolveCLIPack(reg, packRef, qf)
			if err != nil {
				return err
			}
			if hasSpans {
				cfg.EnableSpans = true
			}
			effModel := flags.Model
			if p != nil {
				qs = p.WireQuestions()
				if effModel == "" && p.Model != "" {
					effModel = p.Model
				}
				if minConfPtr == nil && p.MinConfidence != nil {
					v := *p.MinConfidence
					minConfPtr = &v
				}
			}

			effectiveMinConf := cfg.MinConfidence
			if target, terr := cfg.ResolveTarget(effModel, false); terr == nil {
				effectiveMinConf = target.MinConfidence
			}
			if minConfPtr != nil {
				effectiveMinConf = *minConfPtr
			}

			findings := lint.LintStatic(cfg, qs, effectiveMinConf)

			if semantic {
				staticRep := lint.BuildReport(qs.Len(), findings, strict, semantic)
				if staticRep.Errors > 0 {
					if jsonOut {
						if werr := writeJSON(cmd.OutOrStdout(), staticRep); werr != nil {
							return werr
						}
					} else {
						renderLintTable(cmd.OutOrStdout(), staticRep)
					}
					return &ExitError{Code: 2, Err: fmt.Errorf("question lint failed (%d error(s), %d warning(s))", staticRep.Errors, staticRep.Warnings)}
				}

				svc, err := loadService(flags)
				if err != nil {
					return err
				}
				defer func() { _ = svc.Close() }()
				if hasSpans {
					svc.Cfg.EnableSpans = true
				}
				semFindings, err := lint.LintSemantic(cmd.Context(), svc, qs, effModel, minConfPtr, escOpt)
				if err != nil {
					return err
				}
				findings = append(findings, semFindings...)
			}

			rep := lint.BuildReport(qs.Len(), findings, strict, semantic)
			if jsonOut {
				if err := writeJSON(cmd.OutOrStdout(), rep); err != nil {
					return err
				}
			} else {
				renderLintTable(cmd.OutOrStdout(), rep)
			}

			if !rep.OK {
				return &ExitError{
					Code: 2,
					Err:  fmt.Errorf("question lint failed (%d error(s), %d warning(s))", rep.Errors, rep.Warnings),
				}
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&packRef, "pack", "", "Named decision pack or path to .toml/.json pack file")
	addQuestionFlags(cmd, &qf)
	addEscalateFlags(cmd, &ef)
	f := cmd.Flags()
	f.BoolVar(&semantic, "semantic", false, "Run opt-in model-backed checks (S001-S003) for compound or overlapping questions")
	f.Float64Var(&minConf, "min-confidence", 0, "Override min_confidence floor when checking gates and semantic checks")
	f.BoolVar(&strict, "strict", false, "Treat warnings (Q002-Q007, S001-S003) as exit code 2 failures")
	f.BoolVar(&jsonOut, "json", false, "Emit JSON output")
	return cmd
}

func renderLintTable(out io.Writer, rep lint.Report) {
	status := "PASS"
	if !rep.OK {
		status = "FAIL"
	}
	_, _ = fmt.Fprintf(out, "status=%s  questions=%d  errors=%d  warnings=%d  infos=%d  strict=%t  semantic=%t\n",
		status, rep.Questions, rep.Errors, rep.Warnings, rep.Infos, rep.Strict, rep.Semantic)
	if len(rep.Findings) == 0 {
		return
	}
	_, _ = fmt.Fprintln(out)
	tw := newTabWriter(out)
	_, _ = fmt.Fprintln(tw, "RULE\tSEVERITY\tQUESTION\tSOURCE\tMESSAGE")
	for _, f := range rep.Findings {
		qid := f.QuestionID
		if qid == "" {
			qid = "-"
		}
		msg := f.Message
		if f.Suggestion != "" {
			msg += " (suggestion: " + f.Suggestion + ")"
		}
		if f.Confidence != nil {
			msg += fmt.Sprintf(" [conf=%.2f]", *f.Confidence)
		}
		msg = strings.ReplaceAll(msg, "\t", " ")
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", f.RuleID, f.Severity, qid, f.Source, msg)
	}
	_ = tw.Flush()
}
