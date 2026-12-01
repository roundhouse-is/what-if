package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/decide"
	"github.com/roundhouse-is/what-if/internal/pack"
	"github.com/roundhouse-is/what-if/internal/wire"
)

// ExitError pairs an error with an explicit process exit code (e.g. 2 for uncertain).
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("exit status %d", e.Code)
}

func (e *ExitError) Unwrap() error { return e.Err }

// PersistentFlags are inherited across all what-if subcommands.
type PersistentFlags struct {
	Config     string
	BaseURL    string
	Wire       string
	Model      string
	MediaRoots []string
	Record     string
	Replay     string
	NoCache    bool
	lastCfg    config.Config
}

// NewRootCmd builds the root Cobra command tree.
func NewRootCmd() *cobra.Command {
	cmd, _ := newRootWithFlags()
	return cmd
}

func newRootWithFlags() (*cobra.Command, *PersistentFlags) {
	flags := &PersistentFlags{}

	root := &cobra.Command{
		Use:           "what-if",
		Short:         "Omni-modal decision MCP server and CLI",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRun: func(cmd *cobra.Command, _ []string) {
			c := cmd.Context()
			if c == nil {
				c = context.Background()
			}
			if decide.CallerFromContext(c) == "" {
				cmd.SetContext(decide.WithCaller(c, "cli"))
			}
		},
	}

	pf := root.PersistentFlags()
	pf.StringVar(&flags.Config, "config", "", "Explicit TOML config file path")
	pf.StringVar(&flags.BaseURL, "base-url", "", "Override upstream endpoint base URL")
	pf.StringVar(&flags.Wire, "wire", "", "Override wire (auto, systemone, openai, openrouter, liquid)")
	pf.StringVar(&flags.Model, "model", "", "Override model ID or semantic tier")
	pf.StringSliceVar(&flags.MediaRoots, "media-root", nil, "Allowed media root directory (repeatable)")
	pf.StringVar(&flags.Record, "record", "", "Record upstream wire replies to JSONL cassette")
	pf.StringVar(&flags.Replay, "replay", "", "Replay wire replies deterministically offline from JSONL cassette")
	pf.BoolVar(&flags.NoCache, "no-cache", false, "Bypass local disk response cache for this run")

	root.AddCommand(
		newMCPCmd(flags),
		newServeCmd(flags),
		newAskCmd(flags),
		newCompareCmd(flags),
		newFilterCmd(flags),
		newEvalCmd(flags),
		newLintCmd(flags),
		newRerankCmd(flags),
		newModelsCmd(flags),
		newDoctorCmd(flags),
		newInitCmd(flags),
		newVersionCmd(),
	)

	return root, flags
}

// Execute runs the CLI with ctx and returns the POSIX exit code.
func Execute(ctx context.Context) int {
	root, flags := newRootWithFlags()
	if err := root.ExecuteContext(ctx); err != nil {
		var exitErr *ExitError
		if errors.As(err, &exitErr) {
			if exitErr.Err != nil {
				fmt.Fprintln(os.Stderr, "error:", flags.lastCfg.SanitizeError(exitErr.Err))
			}
			if exitErr.Code != 0 {
				return exitErr.Code
			}
			return 1
		}
		fmt.Fprintln(os.Stderr, "error:", flags.lastCfg.SanitizeError(err))
		return 1
	}
	return 0
}

func loadConfig(flags *PersistentFlags) (config.Config, error) {
	cfg, err := config.Load(flags.Config)
	if err != nil {
		return config.Config{}, err
	}
	applyPersistentOverrides(&cfg, flags)
	flags.lastCfg = cfg
	if err := cfg.Validate(); err != nil {
		return config.Config{}, err
	}
	return cfg, nil
}

func applyPersistentOverrides(cfg *config.Config, flags *PersistentFlags) {
	if flags.BaseURL != "" {
		cfg.BaseURL = strings.TrimSpace(flags.BaseURL)
	}
	if flags.Wire != "" {
		cfg.Wire = strings.ToLower(strings.TrimSpace(flags.Wire))
	}
	if flags.Model != "" {
		cfg.ModelOverride = strings.TrimSpace(flags.Model)
	}
	if len(flags.MediaRoots) > 0 {
		cfg.MediaRoots = append([]string(nil), flags.MediaRoots...)
	}
	rec := strings.TrimSpace(flags.Record)
	rep := strings.TrimSpace(flags.Replay)
	switch {
	case rec != "" && rep != "":
		cfg.RecordPath = rec
		cfg.ReplayPath = rep
	case rec != "":
		cfg.RecordPath = rec
		cfg.ReplayPath = ""
	case rep != "":
		cfg.ReplayPath = rep
		cfg.RecordPath = ""
	}
	if flags.NoCache {
		cfg.NoCache = true
	}
}

func loadService(flags *PersistentFlags) (*decide.Service, error) {
	cfg, err := loadConfig(flags)
	if err != nil {
		return nil, err
	}
	svc := decide.NewService(cfg)
	if err := svc.InitWireStorage(); err != nil {
		_ = svc.Close()
		return nil, err
	}
	if err := svc.InitPacks(); err != nil {
		_ = svc.Close()
		return nil, err
	}
	if err := svc.InitObservability(); err != nil {
		_ = svc.Close()
		return nil, err
	}
	return svc, nil
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func newTabWriter(w io.Writer) *tabwriter.Writer {
	return tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
}

// parseStateSpec parses literal values, @filepath references, or "-" for stdin.
func parseStateSpec(in io.Reader, spec string, provided bool) (any, bool, error) {
	if !provided {
		return nil, false, nil
	}
	spec = strings.TrimSpace(spec)
	var raw string
	switch {
	case spec == "-":
		b, err := io.ReadAll(in)
		if err != nil {
			return nil, false, fmt.Errorf("read stdin state: %w", err)
		}
		raw = strings.TrimSpace(string(b))
	case strings.HasPrefix(spec, "@"):
		path := strings.TrimSpace(strings.TrimPrefix(spec, "@"))
		if path == "" {
			return nil, false, errors.New("empty @file path")
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, false, fmt.Errorf("read state file %q: %w", path, err)
		}
		raw = strings.TrimSpace(string(b))
	default:
		raw = spec
	}

	if raw == "" {
		return "", true, nil
	}
	if looksJSONLiteral(raw) {
		var val any
		if err := json.Unmarshal([]byte(raw), &val); err == nil {
			return val, true, nil
		} else if raw[0] == '{' || raw[0] == '[' {
			return nil, false, fmt.Errorf("invalid JSON state: %w", err)
		}
	}
	return raw, true, nil
}

func looksJSONLiteral(s string) bool {
	if s == "" {
		return false
	}
	switch s[0] {
	case '{', '[', '"':
		return true
	}
	if s == "true" || s == "false" || s == "null" {
		return true
	}
	return (s[0] >= '0' && s[0] <= '9') || s[0] == '-'
}

type escalateFlags struct {
	Escalate   bool
	NoEscalate bool
}

func addEscalateFlags(cmd *cobra.Command, ef *escalateFlags) {
	f := cmd.Flags()
	f.BoolVar(&ef.Escalate, "escalate", false, "Escalate uncertain answers to accurate tier (or tier escalate_to)")
	f.BoolVar(&ef.NoEscalate, "no-escalate", false, "Disable configured tier escalation")
}

func (ef escalateFlags) resolve() (*bool, error) {
	if ef.Escalate && ef.NoEscalate {
		return nil, errors.New("cannot combine --escalate and --no-escalate")
	}
	if ef.Escalate {
		v := true
		return &v, nil
	}
	if ef.NoEscalate {
		v := false
		return &v, nil
	}
	return nil, nil
}

type questionFlags struct {
	Noul          []string
	Choice        []string
	Score         []string
	Span          []string
	QuestionsFile string
}

func addQuestionFlags(cmd *cobra.Command, qf *questionFlags) {
	f := cmd.Flags()
	f.StringArrayVar(&qf.Noul, "noul", nil, "Yes/no question: id=instructions (repeatable)")
	f.StringArrayVar(&qf.Choice, "choice", nil, "Choice question: id=instructions|opt1,opt2 (repeatable)")
	f.StringArrayVar(&qf.Score, "score", nil, "Score question: id=instructions|low,mid,high (repeatable)")
	f.StringArrayVar(&qf.Span, "span", nil, "Span question: id=instructions|label1[:desc],label2 (repeatable)")
	f.StringVar(&qf.QuestionsFile, "questions-file", "", "JSON file mapping question IDs to schemas")
}

func (qf questionFlags) build() (*wire.OrderedMap[wire.Question], error) {
	qs := wire.NewOrderedMap[wire.Question]()
	if qf.QuestionsFile != "" {
		b, err := os.ReadFile(qf.QuestionsFile)
		if err != nil {
			return nil, fmt.Errorf("read questions file %q: %w", qf.QuestionsFile, err)
		}
		var loaded wire.OrderedMap[wire.Question]
		if err := json.Unmarshal(b, &loaded); err != nil {
			return nil, fmt.Errorf("parse questions file %q: %w", qf.QuestionsFile, err)
		}
		for _, e := range loaded.Entries {
			qs.Set(e.Key, e.Value)
		}
	}

	for _, spec := range qf.Noul {
		id, body, err := splitIDSpec(spec)
		if err != nil {
			return nil, fmt.Errorf("--noul %q: %w", spec, err)
		}
		qs.Set(id, wire.Question{
			Type:         "noul",
			Instructions: body,
		})
	}

	for _, spec := range qf.Choice {
		id, instr, list, err := splitCriteriaSpec(spec, 2)
		if err != nil {
			return nil, fmt.Errorf("--choice %q: %w", spec, err)
		}
		crit, err := parseKeyDescCriteria(list, "--choice", spec)
		if err != nil {
			return nil, err
		}
		qs.Set(id, wire.Question{
			Type:           "choice",
			Instructions:   instr,
			ChoiceCriteria: crit,
		})
	}

	for _, spec := range qf.Score {
		id, instr, list, err := splitCriteriaSpec(spec, 2)
		if err != nil {
			return nil, fmt.Errorf("--score %q: %w", spec, err)
		}
		qs.Set(id, wire.Question{
			Type:          "score",
			Instructions:  instr,
			ScoreCriteria: list,
		})
	}

	for _, spec := range qf.Span {
		id, instr, list, err := splitCriteriaSpec(spec, 1)
		if err != nil {
			return nil, fmt.Errorf("--span %q: %w", spec, err)
		}
		crit, err := parseKeyDescCriteria(list, "--span", spec)
		if err != nil {
			return nil, err
		}
		qs.Set(id, wire.Question{
			Type:         "span",
			Instructions: instr,
			SpanCriteria: crit,
		})
	}

	return qs, nil
}

func parseKeyDescCriteria(list []string, flagName, spec string) (*wire.OrderedMap[any], error) {
	crit := wire.NewOrderedMap[any]()
	for _, opt := range list {
		key, desc, hasDesc := strings.Cut(opt, ":")
		key = strings.TrimSpace(key)
		desc = strings.TrimSpace(desc)
		if key == "" {
			return nil, fmt.Errorf("%s %q: empty option key", flagName, spec)
		}
		if hasDesc && desc != "" {
			crit.Set(key, desc)
		} else {
			crit.Set(key, nil)
		}
	}
	return crit, nil
}

func splitIDSpec(spec string) (string, string, error) {
	id, body, ok := strings.Cut(spec, "=")
	id = strings.TrimSpace(id)
	body = strings.TrimSpace(body)
	if !ok || id == "" || body == "" {
		return "", "", errors.New("expected format id=value")
	}
	return id, body, nil
}

func splitCriteriaSpec(spec string, minItems int) (string, string, []string, error) {
	id, rest, err := splitIDSpec(spec)
	if err != nil {
		return "", "", nil, err
	}
	instr := id
	rawOpts := rest
	if left, right, ok := strings.Cut(rest, "|"); ok {
		instr = strings.TrimSpace(left)
		rawOpts = strings.TrimSpace(right)
		if instr == "" {
			instr = id
		}
	}
	parts := strings.Split(rawOpts, ",")
	opts := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			opts = append(opts, p)
		}
	}
	if len(opts) < minItems {
		return "", "", nil, fmt.Errorf("expected at least %d comma-separated criteria value(s)", minItems)
	}
	return id, instr, opts, nil
}

func (qf questionFlags) hasAny() bool {
	return len(qf.Noul) > 0 || len(qf.Choice) > 0 || len(qf.Score) > 0 || len(qf.Span) > 0 || strings.TrimSpace(qf.QuestionsFile) != ""
}

func resolveCLIPack(reg *pack.Registry, packRef string, qf questionFlags) (*pack.Pack, *wire.OrderedMap[wire.Question], bool, error) {
	if strings.TrimSpace(packRef) != "" {
		if qf.hasAny() {
			return nil, nil, false, errors.New("cannot combine --pack with --noul, --choice, --score, --span, or --questions-file")
		}
		p, err := pack.Resolve(reg, packRef, true)
		if err != nil {
			return nil, nil, false, err
		}
		hasSpan := false
		for _, entry := range p.Questions.Entries {
			if entry.Value.Question.Type == "span" {
				hasSpan = true
				break
			}
		}
		return p, nil, hasSpan, nil
	}
	qs, err := qf.build()
	if err != nil {
		return nil, nil, false, err
	}
	return nil, qs, len(qf.Span) > 0, nil
}

func validatePackFailVerdict(p *pack.Pack, failVerdict bool) error {
	if !failVerdict {
		return nil
	}
	if p == nil || strings.TrimSpace(p.PassIf) == "" {
		return errors.New("--fail-verdict requires --pack pointing to a decision pack with a pass_if predicate")
	}
	return nil
}

func formatAnswerSummary(a decide.EnrichedAnswer) string {
	if a.Skipped {
		if a.SkippedReason != "" {
			return "SKIPPED (" + a.SkippedReason + ")"
		}
		return "SKIPPED"
	}
	summary := "-"
	switch a.Type {
	case "noul":
		if a.Noul != nil {
			summary = fmt.Sprintf("%t (p=%.3f)", *a.Noul >= 0.5, *a.Noul)
		}
	case "choice":
		summary = a.Choice
	case "score":
		if a.Score != nil {
			if a.Choice != "" {
				summary = fmt.Sprintf("%s (%.3f)", a.Choice, *a.Score)
			} else {
				summary = fmt.Sprintf("%.3f", *a.Score)
			}
		}
	case "span":
		summary = fmt.Sprintf("%d spans", len(a.Spans))
	}
	if a.Disagreement != nil && a.AgreementRatio != nil {
		summary += fmt.Sprintf(" [jsd=%.3f agree=%.0f%%]", *a.Disagreement, *a.AgreementRatio*100)
	}
	return summary
}
