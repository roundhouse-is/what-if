package decide

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/roundhouse-is/what-if/internal/audit"
	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/media"
	"github.com/roundhouse-is/what-if/internal/pack"
	"github.com/roundhouse-is/what-if/internal/telemetry"
	"github.com/roundhouse-is/what-if/internal/wire"
)

type upstreamAPIKeyContextKey struct{}

// WithUpstreamAPIKey returns a child context carrying a caller-supplied upstream API key.
func WithUpstreamAPIKey(ctx context.Context, apiKey string) context.Context {
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return ctx
	}
	return context.WithValue(ctx, upstreamAPIKeyContextKey{}, key)
}

// UpstreamAPIKeyFromContext returns any caller-supplied upstream API key bound to ctx.
func UpstreamAPIKeyFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(upstreamAPIKeyContextKey{}).(string)
	return v
}

// Service orchestrates validation, media loading, tier resolution, wire calls, and enrichment.
type Service struct {
	Cfg             config.Config
	Loader          media.Loader
	Wire            *wire.Client
	FFmpegAvailable bool
	Packs           *pack.Registry
	Metrics         *telemetry.Registry
	Tracer          *telemetry.Tracer
	Audit           *audit.Ledger
}

// NewService constructs a Service wired with default media loader and HTTP client from cfg.
func NewService(cfg config.Config) *Service {
	allowedMods := cfg.EffectiveMediaModalities()
	ffBin := strings.TrimSpace(cfg.FFmpegPath)
	if ffBin == "" {
		ffBin = "ffmpeg"
	}
	_, ffErr := exec.LookPath(ffBin)

	var remote *media.RemoteFetcher
	if cfg.AllowRemoteMedia {
		remote = &media.RemoteFetcher{
			AllowHosts:        cfg.RemoteMediaAllowHosts,
			Timeout:           cfg.RemoteMediaTimeout.Duration,
			AllowedModalities: allowedMods,
		}
	}
	svc := &Service{
		Cfg:             cfg,
		FFmpegAvailable: ffErr == nil,
		Loader: media.Loader{
			Roots:             cfg.MediaRoots,
			DisableLocal:      !cfg.LocalMediaEnabled(),
			AllowedModalities: allowedMods,
			MaxBytes:          cfg.MaxMediaBytes,
			MaxTotalBytes:     cfg.MaxTotalMediaBytes,
			MaxCount:          cfg.MaxMediaCount,
			Remote:            remote,
			Transcoder: media.FFmpegTranscoder{
				Binary:  cfg.FFmpegPath,
				Timeout: cfg.FFmpegTimeout.Duration,
			},
		},
		Wire:    wire.NewClient(cfg.Timeout.Duration),
		Packs:   pack.EmptyRegistry(),
		Metrics: telemetry.NewRegistry(),
	}
	svc.bindWireObserver()
	return svc
}

// InitPacks loads decision packs from configured directories into s.Packs.
func (s *Service) InitPacks() error {
	reg, err := pack.LoadDirs(s.Cfg.EffectivePackDirs(), s.Cfg.EnableSpans)
	if err != nil {
		return err
	}
	s.Packs = reg
	return nil
}

// InitUploadStore initializes the ephemeral media upload store when enable_media_upload is enabled.
func (s *Service) InitUploadStore() error {
	if !s.Cfg.EnableMediaUpload || s.Loader.Uploads != nil {
		return nil
	}
	store, err := media.NewUploadStore(media.UploadStoreConfig{
		Dir:               s.Cfg.MediaUploadDir,
		TTL:               s.Cfg.MediaUploadTTL.Duration,
		MaxTotalBytes:     s.Cfg.MediaUploadMaxTotalBytes,
		MaxCount:          s.Cfg.MediaUploadMaxCount,
		AllowedModalities: s.Cfg.EffectiveMediaModalities(),
	})
	if err != nil {
		return err
	}
	s.Loader.Uploads = store
	return nil
}

// InitWireStorage initializes VCR cassette recording/replay or the local wire cache.
func (s *Service) InitWireStorage() error {
	if s.Wire == nil {
		return nil
	}
	switch {
	case strings.TrimSpace(s.Cfg.RecordPath) != "":
		return s.Wire.EnableRecord(s.Cfg.RecordPath)
	case strings.TrimSpace(s.Cfg.ReplayPath) != "":
		return s.Wire.EnableReplay(s.Cfg.ReplayPath)
	case s.Cfg.Cache.Enabled && !s.Cfg.NoCache:
		return s.Wire.EnableCache(s.Cfg.Cache.Dir, s.Cfg.Cache.TTL.Duration, s.Cfg.Cache.MaxBytes)
	default:
		return nil
	}
}

// Close releases background and file resources held by s.
func (s *Service) Close() error {
	var errs []error
	if s.Loader.Uploads != nil {
		if err := s.Loader.Uploads.Close(); err != nil {
			errs = append(errs, err)
		}
		s.Loader.Uploads = nil
	}
	if s.Wire != nil {
		if err := s.Wire.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if s.Tracer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if err := s.Tracer.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
		cancel()
	}
	if s.Audit != nil {
		if err := s.Audit.Close(); err != nil {
			errs = append(errs, err)
		}
		s.Audit = nil
	}
	return errors.Join(errs...)
}

// DecideRequest covers single-state and batch-items decision evaluation.
type DecideRequest struct {
	State         any
	HasState      bool
	Media         []media.Input
	Items         *wire.OrderedMap[any]
	Pack          string
	PackSpec      *pack.Pack
	Questions     *wire.OrderedMap[wire.Question]
	Filter        string
	Model         string
	MinConfidence *float64
	Escalate      *bool
	CacheKey      string
}

// DecideResult is returned for single-state evaluations.
type DecideResult struct {
	Model      string                           `json:"model"`
	Tier       string                           `json:"tier,omitempty"`
	Calibrated bool                             `json:"calibrated"`
	Pack       *pack.Outcome                    `json:"pack,omitempty"`
	Answers    *wire.OrderedMap[EnrichedAnswer] `json:"answers"`
	Usage      wire.Usage                       `json:"usage"`
	Meta       wire.ReplyMeta                   `json:"meta"`
}

// BatchMeta summarizes aggregated batch item execution.
type BatchMeta struct {
	Model          string   `json:"model"`
	Tier           string   `json:"tier,omitempty"`
	ItemCount      int      `json:"item_count"`
	FailedCount    int      `json:"failed_count"`
	EscalatedCount int      `json:"escalated_count,omitempty"`
	Warnings       []string `json:"warnings,omitempty"`
	InputTokens    int64    `json:"input_tokens"`
	OutputTokens   int64    `json:"output_tokens"`
	TotalTokens    int64    `json:"total_tokens"`
	LatencyMS      float64  `json:"latency_ms"`
}

// FilteredItem holds compact per-item output when batch filter mode is active.
type FilteredItem struct {
	Confidence float64                          `json:"confidence"`
	Pack       *pack.Outcome                    `json:"pack,omitempty"`
	Answers    *wire.OrderedMap[EnrichedAnswer] `json:"answers"`
}

// BatchDecideResult is returned when items are supplied.
type BatchDecideResult struct {
	Model        string                         `json:"model"`
	Tier         string                         `json:"tier,omitempty"`
	Calibrated   bool                           `json:"calibrated"`
	Filter       string                         `json:"filter,omitempty"`
	Results      *wire.OrderedMap[DecideResult] `json:"results,omitempty"`
	Matched      *wire.OrderedMap[FilteredItem] `json:"matched,omitempty"`
	UncertainIDs *[]string                      `json:"uncertain_ids,omitempty"`
	DroppedCount *int                           `json:"dropped_count,omitempty"`
	Errors       *wire.OrderedMap[string]       `json:"errors,omitempty"`
	Usage        wire.Usage                     `json:"usage"`
	Meta         BatchMeta                      `json:"meta"`
}

// Decide evaluates either one state (+ optional media) or a batch of items.
// Returned bool is true when batch items mode ran.
func (s *Service) Decide(ctx context.Context, req DecideRequest) (singleOut *DecideResult, batchOut *BatchDecideResult, retErr error) {
	isBatch := req.Items != nil && req.Items.Len() > 0
	opName := "decide"
	if isBatch {
		opName = "decide_batch"
	}
	started := time.Now()
	resolvedPack := req.PackSpec
	var mediaCol *auditMediaCollector
	if s.Audit != nil {
		ctx, mediaCol = withAuditMediaCollector(ctx)
	}
	ctx, endSpan := s.startOpSpan(ctx, opName, telemetry.SpanKindServer)
	defer func() {
		var (
			tierLabel string
			modelName string
			escalated bool
			itemsN    int
		)
		switch {
		case batchOut != nil:
			tierLabel = batchOut.Tier
			modelName = batchOut.Model
			escalated = batchOut.Meta.EscalatedCount > 0
			itemsN = batchOut.Meta.ItemCount
			if batchOut.Results != nil {
				for _, entry := range batchOut.Results.Entries {
					itemTier := entry.Value.Tier
					if itemTier == "" {
						itemTier = tierLabel
					}
					s.recordAnswersMetrics(itemTier, entry.Value.Answers)
				}
			}
			if batchOut.Matched != nil {
				for _, entry := range batchOut.Matched.Entries {
					s.recordAnswersMetrics(tierLabel, entry.Value.Answers)
				}
			}
		case singleOut != nil:
			tierLabel = singleOut.Tier
			modelName = singleOut.Model
			escalated = singleOut.Meta.Escalated
			s.recordAnswersMetrics(tierLabel, singleOut.Answers)
		}
		if s.Metrics != nil {
			s.Metrics.RecordRequest(opName, tierLabel, retErr)
		}
		auditReq := req
		auditReq.PackSpec = resolvedPack
		s.recordDecideAudit(ctx, opName, auditReq, mediaCol, singleOut, batchOut, retErr, started)
		endSpan(tierLabel, modelName, resolvePackLabel(req.Pack, resolvedPack), itemsN, escalated, retErr)
	}()

	if req.MinConfidence != nil && (*req.MinConfidence < 0 || *req.MinConfidence > 1) {
		return nil, nil, fmt.Errorf("min_confidence must be in [0, 1], got %g", *req.MinConfidence)
	}

	packRun, err := s.resolvePackSetup(req.Pack, req.PackSpec, req.Questions, req.Model, req.MinConfidence, req.Escalate)
	if err != nil {
		return nil, nil, err
	}
	resolvedPack = packRun.spec
	effReq := req
	effReq.PackSpec = packRun.spec
	effReq.Questions = packRun.questions
	effReq.Model = packRun.model
	effReq.MinConfidence = packRun.minConf
	effReq.Escalate = packRun.escalate

	if err := ValidateQuestions(s.Cfg, effReq.Questions); err != nil {
		return nil, nil, err
	}

	filterMode := strings.ToLower(strings.TrimSpace(effReq.Filter))
	if filterMode != "" {
		if filterMode != "all" && filterMode != "any" {
			return nil, nil, fmt.Errorf("filter must be \"all\" or \"any\", got %q", effReq.Filter)
		}
		if effReq.Items == nil || effReq.Items.Len() == 0 {
			return nil, nil, errors.New("filter requires a non-empty items map")
		}
		if countNoulQuestions(effReq.Questions) == 0 {
			return nil, nil, fmt.Errorf("filter mode %q requires at least one noul question", filterMode)
		}
	}
	effReq.Filter = filterMode

	if isBatch {
		batch, err := s.decideBatch(ctx, effReq)
		if err != nil {
			return nil, nil, err
		}
		return nil, &batch, nil
	}

	res, err := s.decideSingle(ctx, effReq)
	if err != nil {
		return nil, nil, err
	}
	return &res, nil, nil
}

func mediaDisabledError(cfg config.Config) error {
	if len(cfg.EffectiveMediaModalities()) == 0 {
		return errors.New("media inputs are disabled (media_modalities is empty)")
	}
	return errors.New("media inputs are disabled (no media transports enabled)")
}

func (s *Service) decideSingle(ctx context.Context, req DecideRequest) (DecideResult, error) {
	if !req.HasState && len(req.Media) == 0 {
		if s.Cfg.MediaEnabled() {
			return DecideResult{}, errors.New("either state, media, or items must be provided")
		}
		return DecideResult{}, errors.New("either state or items must be provided")
	}

	var parts []media.Part
	if len(req.Media) > 0 {
		if !s.Cfg.MediaEnabled() {
			return DecideResult{}, mediaDisabledError(s.Cfg)
		}
		var err error
		parts, err = s.Loader.LoadAll(ctx, req.Media)
		if err != nil {
			return DecideResult{}, err
		}
		addAuditMediaHashes(ctx, parts)
	}

	hasAV := hasAudioOrVideo(parts)
	qName, qc, isQuorum, qErr := s.Cfg.ParseQuorumTarget(req.Model)
	if qErr != nil {
		return DecideResult{}, qErr
	}
	if isQuorum {
		ask := wire.Ask{
			Model:     config.QuorumPrefix + qName,
			State:     req.State,
			HasState:  req.HasState,
			Media:     parts,
			Questions: req.Questions,
			CacheKey:  req.CacheKey,
		}
		res, err := s.decideQuorumSingle(ctx, qName, qc, ask, req.MinConfidence, req.Escalate)
		if err != nil {
			return DecideResult{}, err
		}
		if req.PackSpec != nil {
			applyPackMaskAndVerdict(req.PackSpec, &res)
		}
		return res, nil
	}

	target, err := s.resolveTarget(ctx, req.Model, hasAV)
	if err != nil {
		return DecideResult{}, err
	}
	applyPackTargetOverrides(&target, req.PackSpec, req.Escalate)
	plan, err := s.resolveEscalationPlan(ctx, target, req.Escalate, hasAV)
	if err != nil {
		return DecideResult{}, err
	}

	started := time.Now()
	ask := wire.Ask{
		Model:     target.Model,
		State:     req.State,
		HasState:  req.HasState,
		Media:     parts,
		Questions: req.Questions,
		CacheKey:  req.CacheKey,
	}
	reply, err := s.Wire.Decide(ctx, target, ask)
	if err != nil {
		return DecideResult{}, err
	}

	minConf := effectiveTargetMinConfidence(target.MinConfidence, req.MinConfidence)

	enriched := EnrichReply(reply, req.Questions, minConf)
	answeredModel := reply.Model
	if answeredModel == "" {
		answeredModel = target.Model
	}
	res := DecideResult{
		Model:      answeredModel,
		Tier:       target.Tier,
		Calibrated: reply.Meta.Calibrated,
		Answers:    enriched,
		Usage:      reply.Usage,
		Meta:       reply.Meta,
	}
	escMask := res.Answers
	if req.PackSpec != nil {
		escMask = cloneEnrichedAnswers(res.Answers)
		applyPackWhenMask(req.PackSpec, escMask)
	}
	res, _, err = s.applyEscalation(ctx, plan, ask, req.MinConfidence, res, started, escMask)
	if err != nil {
		return DecideResult{}, err
	}
	if req.PackSpec != nil {
		applyPackMaskAndVerdict(req.PackSpec, &res)
	}
	return res, nil
}

func (s *Service) decideBatch(ctx context.Context, req DecideRequest) (BatchDecideResult, error) {
	n := req.Items.Len()
	if n > s.Cfg.MaxItems {
		return BatchDecideResult{}, fmt.Errorf("too many items (%d > max_items %d)", n, s.Cfg.MaxItems)
	}

	// Preload any shared context media once before fan-out.
	var parts []media.Part
	if len(req.Media) > 0 {
		if !s.Cfg.MediaEnabled() {
			return BatchDecideResult{}, mediaDisabledError(s.Cfg)
		}
		var err error
		parts, err = s.Loader.LoadAll(ctx, req.Media)
		if err != nil {
			return BatchDecideResult{}, err
		}
		addAuditMediaHashes(ctx, parts)
	}

	hasAV := hasAudioOrVideo(parts)
	qName, qc, isQuorum, qErr := s.Cfg.ParseQuorumTarget(req.Model)
	if qErr != nil {
		return BatchDecideResult{}, qErr
	}
	if isQuorum && req.Escalate != nil && *req.Escalate {
		return BatchDecideResult{}, fmt.Errorf("escalate=true is not supported with quorum target %q", config.QuorumPrefix+qName)
	}

	var (
		target config.ResolvedTarget
		plan   escalationPlan
	)
	if isQuorum {
		target = config.ResolvedTarget{
			Model: config.QuorumPrefix + qName,
			Tier:  "quorum",
			Wire:  "quorum",
		}
	} else {
		var err error
		target, err = s.resolveTarget(ctx, req.Model, hasAV)
		if err != nil {
			return BatchDecideResult{}, err
		}
		applyPackTargetOverrides(&target, req.PackSpec, req.Escalate)
		plan, err = s.resolveEscalationPlan(ctx, target, req.Escalate, hasAV)
		if err != nil {
			return BatchDecideResult{}, err
		}
	}
	minConf := effectiveTargetMinConfidence(target.MinConfidence, req.MinConfidence)

	if req.PackSpec != nil && req.PackSpec.HasStage2() {
		return s.decideBatchFunnel(ctx, req, req.PackSpec, parts, target, plan, minConf)
	}

	started := time.Now()
	itemRes := make([]*DecideResult, n)
	itemAsks := make([]wire.Ask, n)
	itemStarts := make([]time.Time, n)
	itemErrs := make([]error, n)

	outerLimit := s.Cfg.MaxParallel
	if isQuorum {
		outerLimit = max(1, s.Cfg.MaxParallel/len(qc.Members))
	}
	maxPar := min(outerLimit, n)
	if maxPar < 1 {
		maxPar = 1
	}
	sem := make(chan struct{}, maxPar)
	var wg sync.WaitGroup

	for i, entry := range req.Items.Entries {
		wg.Add(1)
		go func(idx int, key string, rec any) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				itemErrs[idx] = ctx.Err()
				return
			}

			itemStarts[idx] = time.Now()
			statePayload := map[string]any{"item": rec}
			if req.HasState && req.State != nil {
				statePayload["context"] = req.State
			}
			ask := wire.Ask{
				Model:     target.Model,
				State:     statePayload,
				HasState:  true,
				Media:     parts,
				Questions: req.Questions,
				CacheKey:  req.CacheKey,
			}
			itemAsks[idx] = ask
			if isQuorum {
				qRes, qErr := s.decideQuorumSingle(ctx, qName, qc, ask, req.MinConfidence, req.Escalate)
				if qErr != nil {
					itemErrs[idx] = qErr
					return
				}
				itemRes[idx] = &qRes
				return
			}
			reply, rerr := s.Wire.Decide(ctx, target, ask)
			if rerr != nil {
				itemErrs[idx] = rerr
				return
			}
			answeredModel := reply.Model
			if answeredModel == "" {
				answeredModel = target.Model
			}
			itemRes[idx] = &DecideResult{
				Model:      answeredModel,
				Tier:       target.Tier,
				Calibrated: reply.Meta.Calibrated,
				Answers:    EnrichReply(reply, req.Questions, minConf),
				Usage:      reply.Usage,
				Meta:       reply.Meta,
			}
		}(i, entry.Key, entry.Value)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return BatchDecideResult{}, err
	}

	var escalatedCount atomic.Int64
	skippedEscalation := false
	if plan.hasTarget || plan.skipWarning != "" {
		var retryIdxs []int
		for i := range req.Items.Entries {
			if itemErrs[i] != nil || itemRes[i] == nil {
				continue
			}
			escMask := itemRes[i].Answers
			if req.PackSpec != nil {
				escMask = cloneEnrichedAnswers(itemRes[i].Answers)
				applyPackWhenMask(req.PackSpec, escMask)
			}
			if req.Filter != "" {
				outcome, _ := EvaluateFilterItem(req.Questions, escMask, req.Filter)
				if outcome != FilterUncertain {
					continue
				}
			}
			if collectRetryQuestions(req.Questions, escMask, plan.minMargin).Len() > 0 {
				retryIdxs = append(retryIdxs, i)
			}
		}

		if plan.skipWarning != "" && len(retryIdxs) > 0 {
			skippedEscalation = true
			for _, idx := range retryIdxs {
				if !slices.Contains(itemRes[idx].Meta.Warnings, plan.skipWarning) {
					itemRes[idx].Meta.Warnings = append(itemRes[idx].Meta.Warnings, plan.skipWarning)
				}
			}
		} else if plan.hasTarget && len(retryIdxs) > 0 {
			var escWG sync.WaitGroup
			for _, idx := range retryIdxs {
				escWG.Add(1)
				go func(itemIdx int) {
					defer escWG.Done()
					select {
					case sem <- struct{}{}:
						defer func() { <-sem }()
					case <-ctx.Done():
						itemErrs[itemIdx] = ctx.Err()
						itemRes[itemIdx] = nil
						return
					}
					escMask := itemRes[itemIdx].Answers
					if req.PackSpec != nil {
						escMask = cloneEnrichedAnswers(itemRes[itemIdx].Answers)
						applyPackWhenMask(req.PackSpec, escMask)
					}
					updated, didEsc, eerr := s.applyEscalation(ctx, plan, itemAsks[itemIdx], req.MinConfidence, *itemRes[itemIdx], itemStarts[itemIdx], escMask)
					if eerr != nil {
						itemErrs[itemIdx] = eerr
						itemRes[itemIdx] = nil
						return
					}
					itemRes[itemIdx] = &updated
					if didEsc {
						escalatedCount.Add(1)
					}
				}(idx)
			}
			escWG.Wait()
			if err := ctx.Err(); err != nil {
				return BatchDecideResult{}, err
			}
		}
	}

	return s.buildBatchResultFromItems(ctx, req, req.PackSpec, target, n, started, int(escalatedCount.Load()), skippedEscalation, plan.skipWarning, itemRes, itemErrs)
}

func (s *Service) buildBatchResultFromItems(
	ctx context.Context,
	req DecideRequest,
	p *pack.Pack,
	target config.ResolvedTarget,
	n int,
	started time.Time,
	escalatedCount int,
	skippedEscalation bool,
	skipWarning string,
	itemRes []*DecideResult,
	itemErrs []error,
) (BatchDecideResult, error) {
	outResults := wire.NewOrderedMap[DecideResult]()
	outErrors := wire.NewOrderedMap[string]()
	var inTok, outTok, totalTok int64
	lastModel := target.Model
	calibrated := true
	failed := 0

	for i, entry := range req.Items.Entries {
		if itemErrs[i] != nil {
			failed++
			outErrors.Set(entry.Key, s.Cfg.SanitizeErrorWith(itemErrs[i], UpstreamAPIKeyFromContext(ctx)))
			continue
		}
		if itemRes[i] != nil {
			res := *itemRes[i]
			if p != nil && res.Pack == nil {
				applyPackMaskAndVerdict(p, &res)
			}
			outResults.Set(entry.Key, res)
			inTok += res.Usage.InputTokens
			outTok += res.Usage.OutputTokens
			totalTok += res.Usage.TotalTokens
			if res.Model != "" && !res.Meta.Escalated {
				lastModel = res.Model
			}
			if !res.Calibrated {
				calibrated = false
			}
		}
	}

	if failed == n {
		return BatchDecideResult{}, fmt.Errorf("all %d items failed; first error: %s", n, s.Cfg.SanitizeErrorWith(itemErrs[0], UpstreamAPIKeyFromContext(ctx)))
	}

	usage := wire.Usage{
		InputTokens:  inTok,
		OutputTokens: outTok,
		TotalTokens:  totalTok,
	}.Normalized()
	latency := float64(time.Since(started).Microseconds()) / 1000.0
	meta := BatchMeta{
		Model:          lastModel,
		Tier:           target.Tier,
		ItemCount:      n,
		FailedCount:    failed,
		EscalatedCount: escalatedCount,
		InputTokens:    usage.InputTokens,
		OutputTokens:   usage.OutputTokens,
		TotalTokens:    usage.TotalTokens,
		LatencyMS:      math.Round(latency*100) / 100,
	}
	if skippedEscalation && skipWarning != "" {
		meta.Warnings = appendUniqueString(meta.Warnings, skipWarning)
	}

	if req.Filter != "" {
		matched := wire.NewOrderedMap[FilteredItem]()
		uncertainIDs := make([]string, 0)
		dropped := 0
		for _, entry := range outResults.Entries {
			outcome, conf := EvaluateFilterItem(req.Questions, entry.Value.Answers, req.Filter)
			switch outcome {
			case FilterMatch:
				matched.Set(entry.Key, FilteredItem{
					Confidence: conf,
					Pack:       entry.Value.Pack,
					Answers:    entry.Value.Answers,
				})
			case FilterUncertain:
				uncertainIDs = append(uncertainIDs, entry.Key)
			default:
				dropped++
			}
		}
		var errsField *wire.OrderedMap[string]
		if outErrors.Len() > 0 {
			errsField = outErrors
		}
		return BatchDecideResult{
			Model:        lastModel,
			Tier:         target.Tier,
			Calibrated:   calibrated,
			Filter:       req.Filter,
			Matched:      matched,
			UncertainIDs: &uncertainIDs,
			DroppedCount: &dropped,
			Errors:       errsField,
			Usage:        usage,
			Meta:         meta,
		}, nil
	}

	return BatchDecideResult{
		Model:      lastModel,
		Tier:       target.Tier,
		Calibrated: calibrated,
		Results:    outResults,
		Errors:     outErrors,
		Usage:      usage,
		Meta:       meta,
	}, nil
}

// FilterOutcome represents the Kleene 3-valued result of evaluating noul predicates.
type FilterOutcome uint8

const (
	// FilterDrop means the item confidently fails the predicate.
	FilterDrop FilterOutcome = iota
	// FilterUncertain means the item cannot be resolved confidently.
	FilterUncertain
	// FilterMatch means the item confidently satisfies the predicate.
	FilterMatch
)

// CountNoulQuestions returns the count of noul questions in qs.
func CountNoulQuestions(qs *wire.OrderedMap[wire.Question]) int {
	return countNoulQuestions(qs)
}

func countNoulQuestions(qs *wire.OrderedMap[wire.Question]) int {
	if qs == nil {
		return 0
	}
	n := 0
	for _, entry := range qs.Entries {
		if entry.Value.Type == "noul" {
			n++
		}
	}
	return n
}

// EvaluateFilterItem evaluates Kleene 3-valued conjunction ("all") or disjunction ("any")
// over noul answers in answers.
func EvaluateFilterItem(qs *wire.OrderedMap[wire.Question], answers *wire.OrderedMap[EnrichedAnswer], mode string) (FilterOutcome, float64) {
	if qs == nil {
		return FilterDrop, 0
	}
	var (
		hasFalse     bool
		hasUncertain bool
		trueCount    int
		skippedCount int
		minTrueConf  float64
		maxTrueConf  float64
	)
	for _, qEntry := range qs.Entries {
		if qEntry.Value.Type != "noul" {
			continue
		}
		ans, ok := answers.Get(qEntry.Key)
		if ok && ans.Skipped {
			skippedCount++
			continue
		}
		if !ok || ans.Refused || ans.Uncertain || ans.Noul == nil || *ans.Noul == 0.5 {
			hasUncertain = true
			continue
		}
		if *ans.Noul < 0.5 {
			hasFalse = true
			continue
		}
		conf := math.Abs(2*(*ans.Noul) - 1)
		if ans.Confidence != nil {
			conf = *ans.Confidence
		}
		if trueCount == 0 {
			minTrueConf = conf
			maxTrueConf = conf
		} else {
			if conf < minTrueConf {
				minTrueConf = conf
			}
			if conf > maxTrueConf {
				maxTrueConf = conf
			}
		}
		trueCount++
	}

	if mode == "any" {
		if trueCount > 0 {
			return FilterMatch, math.Round(maxTrueConf*1e6) / 1e6
		}
		if hasUncertain {
			return FilterUncertain, 0
		}
		return FilterDrop, 0
	}

	// Default: "all" (Kleene 3-valued conjunction).
	if hasFalse {
		return FilterDrop, 0
	}
	if hasUncertain {
		return FilterUncertain, 0
	}
	if trueCount == 0 {
		if skippedCount > 0 {
			return FilterDrop, 0
		}
		return FilterUncertain, 0
	}
	return FilterMatch, math.Round(minTrueConf*1e6) / 1e6
}

// NormalizeRerankDocuments converts string or JSON object rerank entries into canonical strings,
// preserving object key insertion order.
func NormalizeRerankDocuments(rawDocs []json.RawMessage) ([]string, error) {
	if len(rawDocs) == 0 {
		return nil, errors.New("documents must contain at least 1 entry")
	}
	docs := make([]string, 0, len(rawDocs))
	for i, raw := range rawDocs {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			return nil, fmt.Errorf("invalid documents[%d]: empty value", i)
		}
		switch trimmed[0] {
		case '"':
			var s string
			if err := json.Unmarshal(trimmed, &s); err != nil {
				return nil, fmt.Errorf("invalid documents[%d]: %w", i, err)
			}
			docs = append(docs, s)
		case '{':
			var buf bytes.Buffer
			if err := json.Compact(&buf, trimmed); err != nil {
				return nil, fmt.Errorf("invalid documents[%d]: %w", i, err)
			}
			docs = append(docs, buf.String())
		default:
			return nil, fmt.Errorf("invalid documents[%d]: each document must be a string or JSON object", i)
		}
	}
	return docs, nil
}

// Rerank ranks candidate documents against query via /v1/rerank or noul fallback.
func (s *Service) Rerank(ctx context.Context, query string, docs []string, topN *int, returnDocs bool, model string) (replyOut wire.RerankReply, retErr error) {
	started := time.Now()
	ctx, endSpan := s.startOpSpan(ctx, "rerank", telemetry.SpanKindServer)
	var resolvedTier string
	defer func() {
		tierLabel := replyOut.Tier
		if tierLabel == "" {
			tierLabel = resolvedTier
		}
		if s.Metrics != nil {
			s.Metrics.RecordRequest("rerank", tierLabel, retErr)
		}
		s.recordRerankAudit(ctx, query, docs, model, resolvedTier, replyOut, retErr, started)
		endSpan(tierLabel, replyOut.Model, "", len(docs), false, retErr)
	}()

	if query == "" {
		return wire.RerankReply{}, errors.New("query must not be empty")
	}
	if len(docs) == 0 {
		return wire.RerankReply{}, errors.New("documents must contain at least 1 entry")
	}
	if topN != nil && *topN <= 0 {
		return wire.RerankReply{}, errors.New("top_n must be >= 1")
	}
	target, err := s.resolveTarget(ctx, model, false)
	if err != nil {
		return wire.RerankReply{}, err
	}
	resolvedTier = target.Tier
	return s.Wire.Rerank(ctx, target, query, docs, topN, returnDocs)
}

func (s *Service) resolveTarget(ctx context.Context, requestedModel string, hasAudioOrVideo bool) (config.ResolvedTarget, error) {
	target, err := s.Cfg.ResolveTarget(requestedModel, hasAudioOrVideo)
	if err != nil {
		return config.ResolvedTarget{}, err
	}
	// Only override APIKey when target points to default BaseURL to prevent cross-origin credential leakage.
	if callerKey := UpstreamAPIKeyFromContext(ctx); callerKey != "" && target.BaseURL == s.Cfg.BaseURL {
		target.APIKey = callerKey
	}
	return target, nil
}

// TierView shows resolved tier configuration without secrets.
type TierView struct {
	Name              string   `json:"name"`
	Model             string   `json:"model"`
	Wire              string   `json:"wire"`
	MinConfidence     float64  `json:"min_confidence"`
	EscalateTo        string   `json:"escalate_to,omitempty"`
	EscalateMinMargin *float64 `json:"escalate_min_margin,omitempty"`
}

// MediaCapabilities reports configured media modalities, transports, and audio transcoding support.
type MediaCapabilities struct {
	Enabled         bool     `json:"enabled"`
	Modalities      []string `json:"modalities"`
	Transports      []string `json:"transports"`
	FFmpegAvailable bool     `json:"ffmpeg_available"`
}

// ListDecidersResult lists configured tiers, quorums, decision packs, media capabilities, and optional upstream decision models.
type ListDecidersResult struct {
	Tiers      []TierView        `json:"tiers"`
	Quorums    []QuorumView      `json:"quorums,omitempty"`
	LockTiers  bool              `json:"lock_tiers"`
	LockPacks  bool              `json:"lock_packs,omitempty"`
	Packs      []pack.Summary    `json:"packs,omitempty"`
	Media      MediaCapabilities `json:"media"`
	Models     []wire.ModelInfo  `json:"models,omitempty"`
	UpstreamOK bool              `json:"upstream_ok"`
	Note       string            `json:"note,omitempty"`
}

// ListDeciders returns configured tiers, quorums, loaded packs, server media capabilities, and upstream models when permitted.
func (s *Service) ListDeciders(ctx context.Context, includeUpstream bool) (ListDecidersResult, error) {
	out := ListDecidersResult{
		LockTiers: s.Cfg.LockTiers,
		LockPacks: s.Cfg.LockPacks,
		Media: MediaCapabilities{
			Enabled:         s.Cfg.MediaEnabled(),
			Modalities:      s.Cfg.EffectiveMediaModalities(),
			Transports:      s.Cfg.EffectiveMediaTransports(),
			FFmpegAvailable: s.FFmpegAvailable,
		},
	}
	if s.Packs != nil {
		out.Packs = s.Packs.Summaries()
	}
	for _, qName := range s.Cfg.ConfiguredQuorumNames() {
		qc := s.Cfg.Quorums[qName]
		minAgree := qc.MinAgreement
		if minAgree == "" {
			minAgree = config.DefaultQuorumMinAgreement
		}
		out.Quorums = append(out.Quorums, QuorumView{
			Name:              qName,
			Target:            config.QuorumPrefix + qName,
			Members:           slices.Clone(qc.Members),
			MinAgreement:      minAgree,
			MaxJSD:            qc.EffectiveMaxJSD(),
			RequireCalibrated: qc.EffectiveRequireCalibrated(),
		})
	}
	for _, name := range config.TierOrder {
		tc, ok := s.Cfg.Tiers[name]
		if !ok || tc.Model == "" {
			continue
		}
		minConf := s.Cfg.MinConfidence
		if tc.MinConfidence != nil {
			minConf = *tc.MinConfidence
		}
		w := s.Cfg.Wire
		if tc.Wire != "" {
			w = tc.Wire
		}
		out.Tiers = append(out.Tiers, TierView{
			Name:              name,
			Model:             tc.Model,
			Wire:              w,
			MinConfidence:     minConf,
			EscalateTo:        tc.EscalateTo,
			EscalateMinMargin: tc.EscalateMinMargin,
		})
	}

	if s.Cfg.LockTiers || !includeUpstream {
		if s.Cfg.LockTiers && includeUpstream {
			out.Note = "upstream catalog omitted because lock_tiers is enabled"
		}
		return out, nil
	}

	apiKey := s.Cfg.APIKey
	if callerKey := UpstreamAPIKeyFromContext(ctx); callerKey != "" {
		apiKey = callerKey
	}
	models, err := s.Wire.ListModels(ctx, s.Cfg.BaseURL, apiKey)
	if err != nil {
		out.Note = fmt.Sprintf("upstream model discovery unavailable: %s", s.Cfg.SanitizeErrorWith(err, apiKey))
		return out, nil
	}
	out.UpstreamOK = true
	out.Models = models
	return out, nil
}

func hasAudioOrVideo(parts []media.Part) bool {
	for _, p := range parts {
		if p.Kind == "audio" || p.Kind == "video" {
			return true
		}
	}
	return false
}
