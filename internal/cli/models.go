package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

func newModelsCmd(flags *PersistentFlags) *cobra.Command {
	var jsonOut bool
	var noUpstream bool

	cmd := &cobra.Command{
		Use:   "models",
		Short: "Show configured tiers and live upstream models",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, err := loadService(flags)
			if err != nil {
				return err
			}
			defer func() { _ = svc.Close() }()
			res, err := svc.ListDeciders(cmd.Context(), !noUpstream)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), res)
			}

			out := cmd.OutOrStdout()
			tw := newTabWriter(out)
			_, _ = fmt.Fprintln(tw, "TIER\tMODEL\tWIRE\tMIN_CONFIDENCE")
			for _, t := range res.Tiers {
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%.2f\n", t.Name, t.Model, t.Wire, t.MinConfidence)
			}
			_ = tw.Flush()

			if len(res.Quorums) > 0 {
				_, _ = fmt.Fprintln(out, "\nQUORUMS:")
				qtw := newTabWriter(out)
				_, _ = fmt.Fprintln(qtw, "TARGET\tMEMBERS\tAGREEMENT\tMAX_JSD\tCALIBRATED")
				for _, q := range res.Quorums {
					_, _ = fmt.Fprintf(qtw, "%s\t%s\t%s\t%.2f\t%t\n", q.Target, strings.Join(q.Members, ","), q.MinAgreement, q.MaxJSD, q.RequireCalibrated)
				}
				_ = qtw.Flush()
			}

			if len(res.Packs) > 0 {
				_, _ = fmt.Fprintln(out, "\nDECISION PACKS:")
				ptw := newTabWriter(out)
				_, _ = fmt.Fprintln(ptw, "NAME\tVERSION\tQUESTIONS\tPASS_IF\tMODEL")
				for _, p := range res.Packs {
					passIf := "no"
					if p.HasPassIf {
						passIf = "yes"
					}
					pm := "-"
					if p.Model != "" {
						pm = p.Model
					}
					_, _ = fmt.Fprintf(ptw, "%s\t%s\t%d\t%s\t%s\n", p.Name, p.Version, p.QuestionCount, passIf, pm)
				}
				_ = ptw.Flush()
			}
			if res.LockPacks {
				_, _ = fmt.Fprintln(out, "\npacks: locked (ad-hoc questions disabled)")
			}

			if res.Media.Enabled {
				_, _ = fmt.Fprintf(out, "\nmedia: modalities=%s transports=%s ffmpeg=%t\n",
					strings.Join(res.Media.Modalities, ","),
					strings.Join(res.Media.Transports, ","),
					res.Media.FFmpegAvailable,
				)
			} else {
				_, _ = fmt.Fprintln(out, "\nmedia: disabled (text-only)")
			}

			if res.UpstreamOK && len(res.Models) > 0 {
				_, _ = fmt.Fprintln(out, "\nUPSTREAM DECISION MODELS:")
				mw := newTabWriter(out)
				_, _ = fmt.Fprintln(mw, "ID\tOWNED_BY\tMODALITIES")
				for _, m := range res.Models {
					mods := "-"
					if len(m.Modalities) > 0 {
						mods = fmt.Sprintf("%v", m.Modalities)
					}
					_, _ = fmt.Fprintf(mw, "%s\t%s\t%s\n", m.ID, m.OwnedBy, mods)
				}
				_ = mw.Flush()
			} else if res.Note != "" {
				_, _ = fmt.Fprintf(out, "\nnote: %s\n", res.Note)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&jsonOut, "json", false, "Emit JSON output")
	cmd.Flags().BoolVar(&noUpstream, "no-upstream", false, "Skip upstream model catalog query")
	return cmd
}
