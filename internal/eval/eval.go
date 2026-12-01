package eval

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/roundhouse-is/what-if/internal/decide"
	"github.com/roundhouse-is/what-if/internal/media"
	"github.com/roundhouse-is/what-if/internal/pack"
	"github.com/roundhouse-is/what-if/internal/wire"
)

const (
	scannerInitBytes = 64 * 1024
	scannerMaxBytes  = 4 << 20 // 4 MiB per JSONL row
)

// DefaultThresholds defines the confidence cutoffs swept on the selective curve.
var DefaultThresholds = []float64{0.0, 0.5, 0.6, 0.7, 0.75, 0.8, 0.85, 0.9, 0.95}

// Case represents one labeled row in a golden JSONL dataset.
type Case struct {
	ID       string         `json:"id"`
	State    any            `json:"state,omitempty"`
	HasState bool           `json:"-"`
	Media    []media.Input  `json:"media,omitempty"`
	Expected map[string]any `json:"expected"`
}

// UnmarshalJSON parses a dataset Case while distinguishing explicit null/omitted state
// and preserving exact numeric formats in expected.
func (c *Case) UnmarshalJSON(data []byte) error {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err != nil {
		return err
	}
	if rawMap == nil {
		return errors.New("dataset row must be a JSON object")
	}
	for k := range rawMap {
		switch k {
		case "id", "state", "media", "expected":
		default:
			return fmt.Errorf("unknown field %q in dataset row", k)
		}
	}

	var parsed Case
	if rawID, ok := rawMap["id"]; ok && !isJSONNull(rawID) {
		if err := json.Unmarshal(rawID, &parsed.ID); err != nil {
			return fmt.Errorf("invalid id: %w", err)
		}
		parsed.ID = strings.TrimSpace(parsed.ID)
	}
	if rawState, ok := rawMap["state"]; ok && !isJSONNull(rawState) {
		var s any
		if err := json.Unmarshal(rawState, &s); err != nil {
			return fmt.Errorf("invalid state: %w", err)
		}
		parsed.State = s
		parsed.HasState = true
	}
	if rawMedia, ok := rawMap["media"]; ok && !isJSONNull(rawMedia) {
		if err := json.Unmarshal(rawMedia, &parsed.Media); err != nil {
			return fmt.Errorf("invalid media: %w", err)
		}
	}
	if rawExp, ok := rawMap["expected"]; ok && !isJSONNull(rawExp) {
		dec := json.NewDecoder(bytes.NewReader(rawExp))
		dec.UseNumber()
		if err := dec.Decode(&parsed.Expected); err != nil {
			return fmt.Errorf("invalid expected map: %w", err)
		}
	}
	if len(parsed.Expected) == 0 {
		return errors.New("dataset case expected map must not be empty")
	}
	*c = parsed
	return nil
}

func isJSONNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

// Options configures a golden-set evaluation run.
type Options struct {
	PackSpec       *pack.Pack
	Questions      *wire.OrderedMap[wire.Question]
	Model          string
	MinConfidence  *float64
	Escalate       *bool
	Thresholds     []float64
	Bins           int
	TargetAccuracy float64
	MaxECE         *float64
	MaxBrier       *float64
	MinCoverage    *float64
	Parallel       int
}

// QuestionReport holds per-question calibration metrics.
type QuestionReport struct {
	ID      string  `json:"id"`
	Type    string  `json:"type"`
	Metrics Metrics `json:"metrics"`
}

// GateStatus captures CI calibration/coverage gate evaluation results.
type GateStatus struct {
	Passed             bool     `json:"passed"`
	OperatingThreshold float64  `json:"operating_threshold"`
	OperatingCoverage  float64  `json:"operating_coverage"`
	Failures           []string `json:"failures,omitempty"`
}

// Report summarizes an end-to-end calibration evaluation run.
type Report struct {
	Model          string           `json:"model"`
	Tier           string           `json:"tier,omitempty"`
	Pack           *pack.Summary    `json:"pack,omitempty"`
	Calibrated     bool             `json:"calibrated"`
	Cases          int              `json:"cases"`
	Samples        int              `json:"samples"`
	TargetAccuracy float64          `json:"target_accuracy"`
	Bins           int              `json:"bins"`
	Overall        Metrics          `json:"overall"`
	Questions      []QuestionReport `json:"questions"`
	Gates          GateStatus       `json:"gates"`
	Usage          wire.Usage       `json:"usage"`
	LatencyMS      float64          `json:"latency_ms"`
}

type evalJob struct {
	row Case
}

type evalResult struct {
	samples    []Sample
	model      string
	tier       string
	calibrated bool
	usage      wire.Usage
	err        error
}

// Run streams JSONL dataset cases through svc and computes calibration metrics and CI gates.
func Run(ctx context.Context, svc *decide.Service, r io.Reader, opts Options) (Report, error) {
	if svc == nil {
		return Report{}, errors.New("decide service is nil")
	}
	if svc.Cfg.LockPacks && opts.PackSpec == nil {
		return Report{}, errors.New("pack is required because lock_packs is enabled; ad-hoc questions are disabled")
	}
	effectiveQs := opts.Questions
	if opts.PackSpec != nil {
		if opts.Questions != nil && opts.Questions.Len() > 0 {
			return Report{}, errors.New("cannot combine pack with ad-hoc questions")
		}
		effectiveQs = opts.PackSpec.WireQuestions()
	}
	if effectiveQs != nil {
		for _, entry := range effectiveQs.Entries {
			if entry.Value.Type == "span" {
				return Report{}, fmt.Errorf("what-if eval supports noul, choice, and score questions; got span (%q)", entry.Key)
			}
		}
	}
	if err := decide.ValidateQuestions(svc.Cfg, effectiveQs); err != nil {
		return Report{}, err
	}
	if opts.MinConfidence != nil && (*opts.MinConfidence < 0 || *opts.MinConfidence > 1) {
		return Report{}, fmt.Errorf("min-confidence must be in [0, 1], got %g", *opts.MinConfidence)
	}
	bins := opts.Bins
	if bins == 0 {
		bins = 10
	}
	if bins < 1 {
		return Report{}, fmt.Errorf("bins must be >= 1, got %d", bins)
	}
	targetAcc := opts.TargetAccuracy
	if targetAcc == 0 {
		targetAcc = 0.95
	}
	if targetAcc <= 0 || targetAcc > 1 {
		return Report{}, fmt.Errorf("target-accuracy must be in (0, 1], got %g", targetAcc)
	}
	if opts.MaxECE != nil && (*opts.MaxECE < 0 || *opts.MaxECE > 1) {
		return Report{}, fmt.Errorf("max-ece must be in [0, 1], got %g", *opts.MaxECE)
	}
	if opts.MaxBrier != nil && (*opts.MaxBrier < 0 || *opts.MaxBrier > 2) {
		return Report{}, fmt.Errorf("max-brier must be in [0, 2], got %g", *opts.MaxBrier)
	}
	if opts.MinCoverage != nil && (*opts.MinCoverage < 0 || *opts.MinCoverage > 1) {
		return Report{}, fmt.Errorf("min-coverage must be in [0, 1], got %g", *opts.MinCoverage)
	}
	thresholds := opts.Thresholds
	if len(thresholds) == 0 {
		thresholds = slices.Clone(DefaultThresholds)
	}
	for _, th := range thresholds {
		if th < 0 || th > 1 {
			return Report{}, fmt.Errorf("threshold %g must be in [0, 1]", th)
		}
	}

	parallel := opts.Parallel
	if parallel <= 0 {
		parallel = svc.Cfg.MaxParallel
	}
	if parallel < 1 {
		parallel = 1
	}

	started := time.Now()
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan evalJob, 2*parallel)
	results := make(chan evalResult, 2*parallel)
	readerDone := make(chan error, 1)

	go func() {
		var rerr error
		defer func() {
			close(jobs)
			readerDone <- rerr
		}()

		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, scannerInitBytes), scannerMaxBytes)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := strings.TrimSpace(strings.TrimSuffix(scanner.Text(), "\r"))
			if line == "" {
				continue
			}
			var c Case
			if err := json.Unmarshal([]byte(line), &c); err != nil {
				rerr = fmt.Errorf("dataset line %d: %w", lineNo, err)
				cancel()
				return
			}
			if c.ID == "" {
				c.ID = fmt.Sprintf("row-%d", lineNo)
			}
			if !c.HasState && len(c.Media) == 0 {
				rerr = fmt.Errorf("dataset line %d (case %q): either state or media must be provided", lineNo, c.ID)
				cancel()
				return
			}
			for _, entry := range effectiveQs.Entries {
				if exp, ok := c.Expected[entry.Key]; ok {
					if err := ValidateExpected(entry.Key, entry.Value, exp); err != nil {
						rerr = fmt.Errorf("dataset line %d (case %q): %w", lineNo, c.ID, err)
						cancel()
						return
					}
				}
			}

			select {
			case jobs <- evalJob{row: c}:
			case <-runCtx.Done():
				return
			}
		}
		if err := scanner.Err(); err != nil {
			rerr = fmt.Errorf("read dataset: %w", err)
			cancel()
		}
	}()

	var workersWG sync.WaitGroup
	for range parallel {
		workersWG.Add(1)
		go func() {
			defer workersWG.Done()
			for {
				var job evalJob
				var ok bool
				select {
				case job, ok = <-jobs:
					if !ok {
						return
					}
				case <-runCtx.Done():
					return
				}

				res := evaluateCase(runCtx, svc, job.row, opts)
				results <- res
				if res.err != nil {
					cancel()
				}
			}
		}()
	}

	go func() {
		workersWG.Wait()
		close(results)
	}()

	var (
		allSamples  []Sample
		byQuestion  = make(map[string][]Sample, effectiveQs.Len())
		caseCount   int
		firstErr    error
		model       string
		tier        string
		calibrated  = true
		totalUsage  wire.Usage
		sawResponse bool
	)

	for r := range results {
		if r.err != nil {
			if firstErr == nil || (errors.Is(firstErr, context.Canceled) && !errors.Is(r.err, context.Canceled)) {
				firstErr = r.err
			}
			continue
		}
		if firstErr != nil {
			continue
		}
		caseCount++
		sawResponse = true
		if model == "" && r.model != "" {
			model = r.model
		}
		if tier == "" && r.tier != "" {
			tier = r.tier
		}
		if !r.calibrated {
			calibrated = false
		}
		totalUsage.InputTokens += r.usage.InputTokens
		totalUsage.OutputTokens += r.usage.OutputTokens
		totalUsage.TotalTokens += r.usage.TotalTokens

		allSamples = append(allSamples, r.samples...)
		for _, s := range r.samples {
			byQuestion[s.QuestionID] = append(byQuestion[s.QuestionID], s)
		}
	}

	if rerr := <-readerDone; rerr != nil && (firstErr == nil || errors.Is(firstErr, context.Canceled)) {
		firstErr = rerr
	}
	if firstErr != nil {
		return Report{}, firstErr
	}
	if len(allSamples) == 0 {
		return Report{}, errors.New("no dataset cases matched any evaluated question ID")
	}

	overall := ComputeMetrics(allSamples, thresholds, bins, targetAcc)
	qReports := make([]QuestionReport, 0, effectiveQs.Len())
	for _, entry := range effectiveQs.Entries {
		qSamples := byQuestion[entry.Key]
		if len(qSamples) == 0 {
			continue
		}
		qReports = append(qReports, QuestionReport{
			ID:      entry.Key,
			Type:    entry.Value.Type,
			Metrics: ComputeMetrics(qSamples, thresholds, bins, targetAcc),
		})
	}

	gates := evaluateGates(svc, opts, targetAcc, overall, allSamples)
	totalUsage = totalUsage.Normalized()
	if !sawResponse {
		calibrated = false
	}

	var packSummary *pack.Summary
	if opts.PackSpec != nil {
		sum := opts.PackSpec.Summary()
		packSummary = &sum
	}

	return Report{
		Model:          model,
		Tier:           tier,
		Pack:           packSummary,
		Calibrated:     calibrated,
		Cases:          caseCount,
		Samples:        len(allSamples),
		TargetAccuracy: targetAcc,
		Bins:           bins,
		Overall:        overall,
		Questions:      qReports,
		Gates:          gates,
		Usage:          totalUsage,
		LatencyMS:      math.Round(float64(time.Since(started).Microseconds())/10.0) / 100.0,
	}, nil
}

func evaluateCase(ctx context.Context, svc *decide.Service, c Case, opts Options) evalResult {
	req := decide.DecideRequest{
		State:         c.State,
		HasState:      c.HasState,
		Media:         c.Media,
		Model:         opts.Model,
		MinConfidence: opts.MinConfidence,
		Escalate:      opts.Escalate,
	}
	qs := opts.Questions
	if opts.PackSpec != nil {
		req.PackSpec = opts.PackSpec
		qs = opts.PackSpec.WireQuestions()
	} else {
		req.Questions = opts.Questions
	}
	single, _, err := svc.Decide(ctx, req)
	if err != nil {
		return evalResult{err: fmt.Errorf("case %q: %w", c.ID, err)}
	}

	var samples []Sample
	for _, entry := range qs.Entries {
		exp, ok := c.Expected[entry.Key]
		if !ok {
			continue
		}
		ans, ansOK := single.Answers.Get(entry.Key)
		if !ansOK {
			return evalResult{err: fmt.Errorf("case %q: upstream reply missing answer for question %q", c.ID, entry.Key)}
		}
		if ans.Skipped {
			continue
		}
		s, err := ExtractSample(c.ID, entry.Key, entry.Value, ans, exp)
		if err != nil {
			return evalResult{err: err}
		}
		samples = append(samples, s)
	}

	return evalResult{
		samples:    samples,
		model:      single.Model,
		tier:       single.Tier,
		calibrated: single.Calibrated,
		usage:      single.Usage,
	}
}

func evaluateGates(svc *decide.Service, opts Options, targetAcc float64, overall Metrics, samples []Sample) GateStatus {
	var tierMin float64
	model := opts.Model
	if model == "" && opts.PackSpec != nil {
		model = opts.PackSpec.Model
	}
	if target, err := svc.Cfg.ResolveTarget(model, false); err == nil {
		tierMin = target.MinConfidence
	}

	opThreshold := 0.0
	opCoverage := 0.0
	hasOp := false
	switch {
	case opts.MinConfidence != nil:
		opThreshold = *opts.MinConfidence
		hasOp = true
	case opts.PackSpec != nil && opts.PackSpec.MinConfidence != nil:
		opThreshold = *opts.PackSpec.MinConfidence
		hasOp = true
	case tierMin > 0:
		opThreshold = tierMin
		hasOp = true
	case overall.RecommendedMinConfidence != nil:
		opThreshold = *overall.RecommendedMinConfidence
		hasOp = true
	}
	if hasOp {
		opCoverage = evaluateThreshold(samples, opThreshold).Coverage
	}

	status := GateStatus{
		Passed:             true,
		OperatingThreshold: opThreshold,
		OperatingCoverage:  opCoverage,
	}
	if opts.MaxECE != nil && overall.ECE > *opts.MaxECE {
		status.Passed = false
		status.Failures = append(status.Failures, fmt.Sprintf("ece %.4f exceeds max-ece %.4f", overall.ECE, *opts.MaxECE))
	}
	if opts.MaxBrier != nil && overall.Brier > *opts.MaxBrier {
		status.Passed = false
		status.Failures = append(status.Failures, fmt.Sprintf("brier %.4f exceeds max-brier %.4f", overall.Brier, *opts.MaxBrier))
	}
	if opts.MinCoverage != nil && opCoverage < *opts.MinCoverage {
		status.Passed = false
		if !hasOp {
			status.Failures = append(status.Failures, fmt.Sprintf("no threshold met target-accuracy %.2f for min-coverage %.4f", targetAcc, *opts.MinCoverage))
		} else {
			status.Failures = append(status.Failures, fmt.Sprintf("coverage %.4f at threshold %.2f below min-coverage %.4f", opCoverage, opThreshold, *opts.MinCoverage))
		}
	}
	return status
}
