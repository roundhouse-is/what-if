package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/abn/what-if-mcp/internal/config"
	"github.com/abn/what-if-mcp/internal/decide"
)

// DoctorCheck reports the status of one runtime dependency or setting.
type DoctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

// DoctorReport summarizes environment health without exposing secrets.
type DoctorReport struct {
	OK     bool           `json:"ok"`
	Config map[string]any `json:"config,omitempty"`
	Checks []DoctorCheck  `json:"checks"`
}

func newDoctorCmd(flags *PersistentFlags) *cobra.Command {
	var jsonOut bool

	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Validate config, media roots, ffmpeg, and upstream connectivity",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			report := runDoctor(cmd.Context(), flags)
			if jsonOut {
				if err := writeJSON(cmd.OutOrStdout(), report); err != nil {
					return err
				}
			} else {
				tw := newTabWriter(cmd.OutOrStdout())
				fmt.Fprintln(tw, "CHECK\tSTATUS\tDETAIL")
				for _, c := range report.Checks {
					fmt.Fprintf(tw, "%s\t%s\t%s\n", c.Name, c.Status, c.Detail)
				}
				_ = tw.Flush()
			}
			if !report.OK {
				return &ExitError{Code: 1, Err: errors.New("doctor checks reported failures")}
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&jsonOut, "json", false, "Emit JSON output")
	return cmd
}

func runDoctor(ctx context.Context, flags *PersistentFlags) DoctorReport {
	report := DoctorReport{OK: true}

	cfg, err := config.Load(flags.Config)
	if err != nil {
		report.OK = false
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "config",
			Status: "fail",
			Detail: err.Error(),
		})
		return report
	}
	applyPersistentOverrides(&cfg, flags)
	if err := cfg.Validate(); err != nil {
		report.OK = false
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "config",
			Status: "fail",
			Detail: err.Error(),
		})
		return report
	}
	report.Config = cfg.Redacted()

	cfgSrc := cfg.ConfigPath
	if cfgSrc == "" {
		cfgSrc = "defaults/env"
	}
	report.Checks = append(report.Checks, DoctorCheck{
		Name:   "config",
		Status: "ok",
		Detail: fmt.Sprintf("source=%s wire=%s base_url=%s", cfgSrc, cfg.Wire, cfg.BaseURL),
	})

	if cfg.APIKey != "" {
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "api_key",
			Status: "ok",
			Detail: "configured (redacted)",
		})
	} else {
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "api_key",
			Status: "warn",
			Detail: "not set (sending unauthenticated upstream requests)",
		})
	}

	rootsOK := true
	for _, root := range cfg.MediaRoots {
		info, statErr := os.Stat(root)
		if statErr != nil || !info.IsDir() {
			rootsOK = false
			report.OK = false
			report.Checks = append(report.Checks, DoctorCheck{
				Name:   "media_roots",
				Status: "fail",
				Detail: fmt.Sprintf("unusable root %q", root),
			})
			break
		}
	}
	if rootsOK {
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "media_roots",
			Status: "ok",
			Detail: fmt.Sprintf("%d root(s) verified", len(cfg.MediaRoots)),
		})
	}

	ffBin := cfg.FFmpegPath
	if ffBin == "" {
		ffBin = "ffmpeg"
	}
	if resolved, lookErr := resolveBinary(ffBin); lookErr != nil {
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "ffmpeg",
			Status: "warn",
			Detail: "not found (WAV audio and images work; MP3/FLAC/OGG transcoding disabled)",
		})
	} else {
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "ffmpeg",
			Status: "ok",
			Detail: resolved,
		})
	}

	svc := decide.NewService(cfg)
	probeCtx, cancel := context.WithTimeout(ctx, min(cfg.Timeout.Duration, 5*time.Second))
	defer cancel()
	models, err := svc.Wire.ListModels(probeCtx, cfg.BaseURL, cfg.APIKey)
	if err != nil {
		report.OK = false
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "upstream",
			Status: "fail",
			Detail: fmt.Sprintf("%s unreachable: %s", cfg.BaseURL, cfg.SanitizeError(err)),
		})
	} else {
		report.Checks = append(report.Checks, DoctorCheck{
			Name:   "upstream",
			Status: "ok",
			Detail: fmt.Sprintf("%s reachable (%d decision model(s))", cfg.BaseURL, len(models)),
		})
	}

	return report
}

func resolveBinary(bin string) (string, error) {
	if filepath.IsAbs(bin) {
		info, err := os.Stat(bin)
		if err != nil || info.IsDir() {
			return "", errors.New("not executable")
		}
		return bin, nil
	}
	return exec.LookPath(bin)
}
