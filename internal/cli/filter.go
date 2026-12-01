package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/roundhouse-is/what-if/internal/decide"
	"github.com/roundhouse-is/what-if/internal/pack"
	"github.com/roundhouse-is/what-if/internal/wire"
)

type filterOpts struct {
	mode         string
	inputFormat  string
	field        string
	pack         *pack.Pack
	contextVal   any
	hasContext   bool
	minConf      *float64
	escalate     *bool
	invertMatch  bool
	onUncertain  string
	annotate     bool
	keepOrder    bool
	parallel     int
	maxLineBytes int
}

type filterJob struct {
	seq      int64
	rawLine  string
	origItem any
	evalItem any
}

type filterResult struct {
	seq       int64
	rawLine   string
	origItem  any
	outcome   decide.FilterOutcome
	conf      float64
	uncertain bool
	pack      *pack.Outcome
	answers   *wire.OrderedMap[decide.EnrichedAnswer]
	err       error
}

type annotatedLine struct {
	Item       any                                     `json:"item"`
	Confidence float64                                 `json:"confidence"`
	Uncertain  bool                                    `json:"uncertain,omitempty"`
	Pack       *pack.Outcome                           `json:"pack,omitempty"`
	Answers    *wire.OrderedMap[decide.EnrichedAnswer] `json:"answers"`
}

func newFilterCmd(flags *PersistentFlags) *cobra.Command {
	var packRef string
	var qf questionFlags
	var ef escalateFlags
	var mode string
	var inputFormat string
	var field string
	var contextSpec string
	var minConf float64
	var invertMatch bool
	var onUncertain string
	var annotate bool
	var keepOrder bool
	var parallel int
	var maxLineBytes int

	cmd := &cobra.Command{
		Use:   "filter",
		Short: "Stream and filter stdin lines or JSONL records by calibrated predicates",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts, qs, svc, err := buildFilterConfig(cmd, flags, packRef, &qf, &ef, mode, inputFormat, field, contextSpec, minConf, invertMatch, onUncertain, annotate, keepOrder, parallel, maxLineBytes)
			if err != nil {
				return &ExitError{Code: 2, Err: err}
			}
			defer func() { _ = svc.Close() }()
			emitted, runErr := runFilterStream(cmd.Context(), svc, qs, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr(), opts)
			if runErr != nil {
				return &ExitError{Code: 2, Err: runErr}
			}
			if emitted == 0 {
				return &ExitError{Code: 1}
			}
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVar(&packRef, "pack", "", "Named decision pack or path to .toml/.json pack file")
	addQuestionFlags(cmd, &qf)
	addEscalateFlags(cmd, &ef)
	f.StringVar(&mode, "mode", "all", "Kleene predicate mode over noul questions: all or any")
	f.StringVar(&inputFormat, "input-format", "auto", "Input line parsing mode: auto, lines, or jsonl")
	f.StringVar(&field, "field", "", "Dot-separated JSON field path to evaluate on JSONL records")
	f.StringVar(&contextSpec, "context", "", "Shared context string, JSON, or @filepath alongside each item")
	f.Float64Var(&minConf, "min-confidence", 0, "Override abstention confidence threshold [0, 1]")
	f.BoolVarP(&invertMatch, "invert-match", "v", false, "Emit confident non-matches instead of matches")
	f.StringVar(&onUncertain, "on-uncertain", "drop", "Action on uncertain items: drop, keep, stderr, or fail")
	f.BoolVar(&annotate, "annotate", false, "Emit JSONL objects with item, confidence, and answers")
	f.BoolVar(&keepOrder, "keep-order", true, "Preserve input line ordering in output")
	f.IntVar(&parallel, "parallel", 0, "Max concurrent requests (defaults to max_parallel config)")
	f.IntVar(&maxLineBytes, "max-line-bytes", 1<<20, "Maximum input line length in bytes")
	return cmd
}

func buildFilterConfig(
	cmd *cobra.Command,
	flags *PersistentFlags,
	packRef string,
	qf *questionFlags,
	ef *escalateFlags,
	mode, inputFormat, field, contextSpec string,
	minConf float64,
	invertMatch bool,
	onUncertain string,
	annotate, keepOrder bool,
	parallel, maxLineBytes int,
) (filterOpts, *wire.OrderedMap[wire.Question], *decide.Service, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "all" && mode != "any" {
		return filterOpts{}, nil, nil, fmt.Errorf("invalid --mode %q: expected all or any", mode)
	}
	inputFormat = strings.ToLower(strings.TrimSpace(inputFormat))
	switch inputFormat {
	case "auto", "lines", "jsonl":
	default:
		return filterOpts{}, nil, nil, fmt.Errorf("invalid --input-format %q: expected auto, lines, or jsonl", inputFormat)
	}
	onUncertain = strings.ToLower(strings.TrimSpace(onUncertain))
	switch onUncertain {
	case "drop", "keep", "stderr", "fail":
	default:
		return filterOpts{}, nil, nil, fmt.Errorf("invalid --on-uncertain %q: expected drop, keep, stderr, or fail", onUncertain)
	}
	if parallel < 0 {
		return filterOpts{}, nil, nil, fmt.Errorf("--parallel must be >= 0, got %d", parallel)
	}
	if maxLineBytes <= 0 {
		return filterOpts{}, nil, nil, fmt.Errorf("--max-line-bytes must be > 0, got %d", maxLineBytes)
	}
	if strings.TrimSpace(contextSpec) == "-" {
		return filterOpts{}, nil, nil, errors.New("--context cannot read '-' while stdin carries the stream")
	}

	svc, err := loadService(flags)
	if err != nil {
		return filterOpts{}, nil, nil, err
	}
	success := false
	defer func() {
		if !success {
			_ = svc.Close()
		}
	}()
	p, qs, hasSpans, err := resolveCLIPack(svc.Packs, packRef, *qf)
	if err != nil {
		return filterOpts{}, nil, nil, err
	}
	if svc.Cfg.LockPacks && p == nil {
		return filterOpts{}, nil, nil, errors.New("pack is required because lock_packs is enabled; ad-hoc questions are disabled")
	}
	if hasSpans {
		svc.Cfg.EnableSpans = true
	}
	effectiveQs := qs
	if p != nil {
		effectiveQs = p.WireQuestions()
	}
	if err := decide.ValidateQuestions(svc.Cfg, effectiveQs); err != nil {
		return filterOpts{}, nil, nil, err
	}
	if p == nil || strings.TrimSpace(p.PassIf) == "" {
		if decide.CountNoulQuestions(effectiveQs) == 0 {
			return filterOpts{}, nil, nil, errors.New("filter requires at least one noul question")
		}
	}
	escOpt, err := ef.resolve()
	if err != nil {
		return filterOpts{}, nil, nil, err
	}
	ctxVal, hasCtx, err := parseStateSpec(nil, contextSpec, cmd.Flags().Changed("context"))
	if err != nil {
		return filterOpts{}, nil, nil, err
	}
	var minConfPtr *float64
	if cmd.Flags().Changed("min-confidence") {
		if minConf < 0 || minConf > 1 {
			return filterOpts{}, nil, nil, fmt.Errorf("min-confidence must be in [0, 1], got %g", minConf)
		}
		minConfPtr = &minConf
	}

	if parallel == 0 {
		parallel = svc.Cfg.MaxParallel
	}
	if parallel < 1 {
		parallel = 1
	}

	success = true
	return filterOpts{
		mode:         mode,
		inputFormat:  inputFormat,
		field:        strings.TrimSpace(field),
		pack:         p,
		contextVal:   ctxVal,
		hasContext:   hasCtx,
		minConf:      minConfPtr,
		escalate:     escOpt,
		invertMatch:  invertMatch,
		onUncertain:  onUncertain,
		annotate:     annotate,
		keepOrder:    keepOrder,
		parallel:     parallel,
		maxLineBytes: maxLineBytes,
	}, qs, svc, nil
}

func runFilterStream(
	ctx context.Context,
	svc *decide.Service,
	qs *wire.OrderedMap[wire.Question],
	in io.Reader,
	out, errOut io.Writer,
	opts filterOpts,
) (int64, error) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	maxInFlight := 2 * opts.parallel
	inFlight := make(chan struct{}, maxInFlight)
	jobs := make(chan filterJob, maxInFlight)
	results := make(chan filterResult, maxInFlight)

	readerDone := make(chan error, 1)
	go func() {
		var rerr error
		defer func() {
			close(jobs)
			readerDone <- rerr
		}()

		scanner := bufio.NewScanner(in)
		bufSize := min(64*1024, opts.maxLineBytes)
		scanner.Buffer(make([]byte, 0, bufSize), opts.maxLineBytes)

		var seq int64
		lineNum := 0
		for scanner.Scan() {
			lineNum++
			rawLine := strings.TrimSuffix(scanner.Text(), "\r")
			if strings.TrimSpace(rawLine) == "" {
				continue
			}
			origItem, evalItem, err := parseFilterLine(rawLine, lineNum, opts.inputFormat, opts.field)
			if err != nil {
				rerr = err
				cancel()
				return
			}

			select {
			case inFlight <- struct{}{}:
			case <-runCtx.Done():
				return
			}
			select {
			case jobs <- filterJob{seq: seq, rawLine: rawLine, origItem: origItem, evalItem: evalItem}:
				seq++
			case <-runCtx.Done():
				return
			}
		}
		if err := scanner.Err(); err != nil {
			rerr = fmt.Errorf("read stdin: %w", err)
			cancel()
		}
	}()

	var workersWG sync.WaitGroup
	for range opts.parallel {
		workersWG.Add(1)
		go func() {
			defer workersWG.Done()
			for {
				var job filterJob
				var ok bool
				select {
				case job, ok = <-jobs:
					if !ok {
						return
					}
				case <-runCtx.Done():
					return
				}

				stateVal := job.evalItem
				if opts.hasContext {
					stateVal = map[string]any{
						"item":    job.evalItem,
						"context": opts.contextVal,
					}
				}
				single, _, err := svc.Decide(runCtx, decide.DecideRequest{
					State:         stateVal,
					HasState:      true,
					PackSpec:      opts.pack,
					Questions:     qs,
					Model:         svc.Cfg.ModelOverride,
					MinConfidence: opts.minConf,
					Escalate:      opts.escalate,
				})
				res := filterResult{
					seq:      job.seq,
					rawLine:  job.rawLine,
					origItem: job.origItem,
				}
				if err != nil {
					res.err = err
				} else {
					res.pack = single.Pack
					res.answers = single.Answers
					effQs := qs
					if opts.pack != nil {
						effQs = opts.pack.WireQuestions()
					}
					if opts.pack != nil && strings.TrimSpace(opts.pack.PassIf) != "" {
						verdict := ""
						if single.Pack != nil {
							verdict = single.Pack.Verdict
						}
						switch verdict {
						case "pass":
							res.outcome = decide.FilterMatch
						case "uncertain":
							res.outcome = decide.FilterUncertain
						default:
							res.outcome = decide.FilterDrop
						}
						res.conf = packFilterConfidence(single.Answers)
						if opts.invertMatch {
							switch res.outcome {
							case decide.FilterMatch:
								res.outcome = decide.FilterDrop
							case decide.FilterDrop:
								res.outcome = decide.FilterMatch
							}
						}
					} else {
						res.outcome, res.conf = decide.EvaluateFilterItem(effQs, single.Answers, opts.mode)
						if opts.invertMatch {
							switch res.outcome {
							case decide.FilterMatch:
								res.outcome = decide.FilterDrop
							case decide.FilterDrop:
								res.outcome = decide.FilterMatch
								res.conf = dropConfidence(effQs, single.Answers, opts.mode)
							}
						}
					}
					res.uncertain = res.outcome == decide.FilterUncertain
				}

				select {
				case results <- res:
				case <-runCtx.Done():
					return
				}
			}
		}()
	}

	go func() {
		workersWG.Wait()
		close(results)
	}()

	var emitted int64
	var firstErr error
	pending := make(map[int64]filterResult)
	var nextSeq int64

	handleResult := func(r filterResult) error {
		defer func() {
			select {
			case <-inFlight:
			default:
			}
		}()
		if r.err != nil {
			return r.err
		}
		switch r.outcome {
		case decide.FilterMatch:
			if err := writeFilterRecord(out, r, opts.annotate); err != nil {
				return err
			}
			emitted++
		case decide.FilterUncertain:
			switch opts.onUncertain {
			case "keep":
				if err := writeFilterRecord(out, r, opts.annotate); err != nil {
					return err
				}
				emitted++
			case "stderr":
				if err := writeFilterRecord(errOut, r, opts.annotate); err != nil {
					return err
				}
			case "fail":
				return fmt.Errorf("uncertain verdict for stream item %d", r.seq+1)
			}
		}
		return nil
	}

	for r := range results {
		if firstErr != nil {
			continue
		}
		if !opts.keepOrder {
			if err := handleResult(r); err != nil {
				firstErr = err
				cancel()
			}
			continue
		}
		pending[r.seq] = r
		for {
			next, ok := pending[nextSeq]
			if !ok {
				break
			}
			delete(pending, nextSeq)
			nextSeq++
			if err := handleResult(next); err != nil {
				firstErr = err
				cancel()
				break
			}
		}
	}

	var rerr error
	if firstErr == nil && ctx.Err() == nil {
		select {
		case rerr = <-readerDone:
		case <-ctx.Done():
			rerr = ctx.Err()
		}
	} else {
		select {
		case rerr = <-readerDone:
		default:
		}
	}
	if rerr != nil && (firstErr == nil || errors.Is(firstErr, context.Canceled)) {
		return emitted, rerr
	}
	if firstErr != nil {
		return emitted, firstErr
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return emitted, ctxErr
	}
	return emitted, nil
}

func parseFilterLine(rawLine string, lineNum int, inputFormat, field string) (origItem, evalItem any, err error) {
	trimmed := strings.TrimSpace(rawLine)
	if inputFormat == "jsonl" || (inputFormat == "auto" && strings.HasPrefix(trimmed, "{")) {
		var obj map[string]any
		if uerr := json.Unmarshal([]byte(trimmed), &obj); uerr == nil && obj != nil {
			if field == "" {
				return obj, obj, nil
			}
			extracted, ok := extractDotField(obj, field)
			if !ok {
				return nil, nil, fmt.Errorf("line %d: field %q not found", lineNum, field)
			}
			return obj, extracted, nil
		}
		if inputFormat == "jsonl" {
			var anyVal any
			if uerr2 := json.Unmarshal([]byte(trimmed), &anyVal); uerr2 != nil {
				return nil, nil, fmt.Errorf("line %d: invalid jsonl: %w", lineNum, uerr2)
			}
			if field != "" {
				return nil, nil, fmt.Errorf("line %d: --field requires a JSON object record", lineNum)
			}
			return anyVal, anyVal, nil
		}
	}
	if field != "" {
		return nil, nil, fmt.Errorf("line %d: --field %q requires JSON object input", lineNum, field)
	}
	return rawLine, rawLine, nil
}

func extractDotField(obj map[string]any, dotPath string) (any, bool) {
	parts := strings.Split(dotPath, ".")
	var cur any = obj
	for _, part := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		val, exists := m[part]
		if !exists {
			return nil, false
		}
		cur = val
	}
	return cur, true
}

func writeFilterRecord(w io.Writer, r filterResult, annotate bool) error {
	if !annotate {
		_, err := fmt.Fprintln(w, r.rawLine)
		return err
	}
	b, err := json.Marshal(annotatedLine{
		Item:       r.origItem,
		Confidence: r.conf,
		Uncertain:  r.uncertain,
		Pack:       r.pack,
		Answers:    r.answers,
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(b))
	return err
}

func packFilterConfidence(answers *wire.OrderedMap[decide.EnrichedAnswer]) float64 {
	if answers == nil {
		return 0
	}
	var count int
	var minConf float64
	for _, entry := range answers.Entries {
		a := entry.Value
		if a.Skipped || a.Refused || a.Confidence == nil {
			continue
		}
		if count == 0 || *a.Confidence < minConf {
			minConf = *a.Confidence
		}
		count++
	}
	if count == 0 {
		return 0
	}
	return math.Round(minConf*1e6) / 1e6
}

func dropConfidence(qs *wire.OrderedMap[wire.Question], answers *wire.OrderedMap[decide.EnrichedAnswer], mode string) float64 {
	if qs == nil || answers == nil {
		return 0
	}
	var count int
	var minConf, maxConf float64
	for _, q := range qs.Entries {
		if q.Value.Type != "noul" {
			continue
		}
		ans, ok := answers.Get(q.Key)
		if !ok || ans.Refused || ans.Uncertain || ans.Noul == nil || *ans.Noul >= 0.5 {
			continue
		}
		conf := math.Abs(2*(*ans.Noul) - 1)
		if ans.Confidence != nil {
			conf = *ans.Confidence
		}
		if count == 0 {
			minConf = conf
			maxConf = conf
		} else {
			minConf = min(minConf, conf)
			maxConf = max(maxConf, conf)
		}
		count++
	}
	if count == 0 {
		return 0
	}
	if mode == "any" {
		// In "any" mode, dropping requires every noul question to be false.
		return math.Round(minConf*1e6) / 1e6
	}
	// In "all" mode, a single confident false drops the item.
	return math.Round(maxConf*1e6) / 1e6
}
