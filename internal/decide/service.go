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

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/media"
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
	return &Service{
		Cfg:             cfg,
		FFmpegAvailable: ffErr == nil,
		Loader: media.Loader{
			Roots:             cfg.MediaRoots,
			DisableLocal:      !cfg.LocalMediaEnabled(),
			AllowedModalities: allowedMods,
			MaxBytes:          cfg.MaxMediaBytes,
			MaxCount:          cfg.MaxMediaCount,
			Remote:            remote,
			Transcoder: media.FFmpegTranscoder{
				Binary:  cfg.FFmpegPath,
				Timeout: cfg.FFmpegTimeout.Duration,
			},
		},
		Wire: wire.NewClient(cfg.Timeout.Duration),
	}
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
	return errors.Join(errs...)
}

// DecideRequest covers single-state and batch-items decision evaluation.
type DecideRequest struct {
	State         any
	HasState      bool
	Media         []media.Input
	Items         *wire.OrderedMap[any]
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
func (s *Service) Decide(ctx context.Context, req DecideRequest) (*DecideResult, *BatchDecideResult, error) {
	if req.MinConfidence != nil && (*req.MinConfidence < 0 || *req.MinConfidence > 1) {
		return nil, nil, fmt.Errorf("min_confidence must be in [0, 1], got %g", *req.MinConfidence)
	}
	if err := ValidateQuestions(s.Cfg, req.Questions); err != nil {
		return nil, nil, err
	}

	filterMode := strings.ToLower(strings.TrimSpace(req.Filter))
	if filterMode != "" {
		if filterMode != "all" && filterMode != "any" {
			return nil, nil, fmt.Errorf("filter must be \"all\" or \"any\", got %q", req.Filter)
		}
		if req.Items == nil || req.Items.Len() == 0 {
			return nil, nil, errors.New("filter requires a non-empty items map")
		}
		if countNoulQuestions(req.Questions) == 0 {
			return nil, nil, fmt.Errorf("filter mode %q requires at least one noul question", filterMode)
		}
	}
	req.Filter = filterMode

	if req.Items != nil && req.Items.Len() > 0 {
		batch, err := s.decideBatch(ctx, req)
		return nil, &batch, err
	}

	res, err := s.decideSingle(ctx, req)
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
	}

	hasAV := hasAudioOrVideo(parts)
	target, err := s.resolveTarget(ctx, req.Model, hasAV)
	if err != nil {
		return DecideResult{}, err
	}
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

	minConf := target.MinConfidence
	if req.MinConfidence != nil {
		minConf = *req.MinConfidence
	}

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
	res, _, err = s.applyEscalation(ctx, plan, ask, req.MinConfidence, res, started)
	if err != nil {
		return DecideResult{}, err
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
	}

	hasAV := hasAudioOrVideo(parts)
	target, err := s.resolveTarget(ctx, req.Model, hasAV)
	if err != nil {
		return BatchDecideResult{}, err
	}
	plan, err := s.resolveEscalationPlan(ctx, target, req.Escalate, hasAV)
	if err != nil {
		return BatchDecideResult{}, err
	}
	minConf := target.MinConfidence
	if req.MinConfidence != nil {
		minConf = *req.MinConfidence
	}

	started := time.Now()
	itemRes := make([]*DecideResult, n)
	itemAsks := make([]wire.Ask, n)
	itemStarts := make([]time.Time, n)
	itemErrs := make([]error, n)

	maxPar := min(s.Cfg.MaxParallel, n)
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

	var escalatedCount atomic.Int64
	skippedEscalation := false
	if plan.hasTarget || plan.skipWarning != "" {
		var retryIdxs []int
		for i := range req.Items.Entries {
			if itemErrs[i] != nil || itemRes[i] == nil {
				continue
			}
			if req.Filter != "" {
				outcome, _ := EvaluateFilterItem(req.Questions, itemRes[i].Answers, req.Filter)
				if outcome != FilterUncertain {
					continue
				}
			}
			if collectRetryQuestions(req.Questions, itemRes[i].Answers, plan.minMargin).Len() > 0 {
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
					updated, didEsc, eerr := s.applyEscalation(ctx, plan, itemAsks[itemIdx], req.MinConfidence, *itemRes[itemIdx], itemStarts[itemIdx])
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
		}
	}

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
		EscalatedCount: int(escalatedCount.Load()),
		InputTokens:    usage.InputTokens,
		OutputTokens:   usage.OutputTokens,
		TotalTokens:    usage.TotalTokens,
		LatencyMS:      math.Round(latency*100) / 100,
	}
	if skippedEscalation {
		meta.Warnings = appendUniqueString(meta.Warnings, plan.skipWarning)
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
		minTrueConf  float64
		maxTrueConf  float64
	)
	for _, qEntry := range qs.Entries {
		if qEntry.Value.Type != "noul" {
			continue
		}
		ans, ok := answers.Get(qEntry.Key)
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
	if hasUncertain || trueCount == 0 {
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
func (s *Service) Rerank(ctx context.Context, query string, docs []string, topN *int, returnDocs bool, model string) (wire.RerankReply, error) {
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

// ListDecidersResult lists configured tiers, media capabilities, and optional upstream decision models.
type ListDecidersResult struct {
	Tiers      []TierView        `json:"tiers"`
	LockTiers  bool              `json:"lock_tiers"`
	Media      MediaCapabilities `json:"media"`
	Models     []wire.ModelInfo  `json:"models,omitempty"`
	UpstreamOK bool              `json:"upstream_ok"`
	Note       string            `json:"note,omitempty"`
}

// ListDeciders returns configured tiers, server media capabilities, and upstream models when permitted.
func (s *Service) ListDeciders(ctx context.Context, includeUpstream bool) (ListDecidersResult, error) {
	out := ListDecidersResult{
		LockTiers: s.Cfg.LockTiers,
		Media: MediaCapabilities{
			Enabled:         s.Cfg.MediaEnabled(),
			Modalities:      s.Cfg.EffectiveMediaModalities(),
			Transports:      s.Cfg.EffectiveMediaTransports(),
			FFmpegAvailable: s.FFmpegAvailable,
		},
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
