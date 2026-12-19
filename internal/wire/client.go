package wire

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/roundhouse-is/what-if/internal/config"
)

const (
	maxResponseBytes = 16 << 20 // 16 MiB strict cap
	maxRetries       = 3
)

// ClientObserver receives cache events, upstream latency/retry telemetry, and traceparent headers.
type ClientObserver struct {
	OnCacheEvent      func(event string)
	StartUpstreamSpan func(ctx context.Context, wireName, tier string) (context.Context, func(duration time.Duration, retries, statusCode int, err error))
	Traceparent       func(ctx context.Context) string
}

type callMetaContextKey struct{}

type wireCallMeta struct {
	wireName string
	tier     string
}

func withWireCallMeta(ctx context.Context, wireName, tier string) context.Context {
	return context.WithValue(ctx, callMetaContextKey{}, wireCallMeta{wireName: wireName, tier: tier})
}

func wireCallMetaFromContext(ctx context.Context) wireCallMeta {
	if ctx != nil {
		if m, ok := ctx.Value(callMetaContextKey{}).(wireCallMeta); ok && m.wireName != "" {
			return m
		}
	}
	return wireCallMeta{wireName: "unknown"}
}

// Client performs standard HTTP calls to decision, rerank, and model endpoints.
// It never emits vendor-specific request headers.
type Client struct {
	HTTP       *http.Client
	MaxRetries int
	Cassette   *Cassette
	Cache      *DiskCache
	Observer   *ClientObserver
}

func (c *Client) notifyCache(event string) {
	if c != nil && c.Observer != nil && c.Observer.OnCacheEvent != nil {
		c.Observer.OnCacheEvent(event)
	}
}

// NewClient constructs a wire Client with the given default request timeout.
func NewClient(timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = config.DefaultTimeout
	}
	return &Client{
		HTTP:       &http.Client{Timeout: timeout},
		MaxRetries: maxRetries,
	}
}

// EnableRecord attaches a JSONL VCR cassette recorder at path.
func (c *Client) EnableRecord(path string) error {
	if c.Cassette != nil {
		return errors.New("vcr cassette already configured")
	}
	cas, err := NewCassetteRecorder(path)
	if err != nil {
		return err
	}
	c.Cassette = cas
	return nil
}

// EnableReplay loads a JSONL VCR cassette at path and blocks outbound HTTP sockets.
func (c *Client) EnableReplay(path string) error {
	if c.Cassette != nil {
		return errors.New("vcr cassette already configured")
	}
	cas, err := NewCassetteReplayer(path)
	if err != nil {
		return err
	}
	c.Cassette = cas
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: config.DefaultTimeout}
	}
	c.HTTP.Transport = replayBlockedTransport{}
	return nil
}

// EnableCache initializes an os.Root-confined content-addressed response cache.
func (c *Client) EnableCache(dir string, ttl time.Duration, maxBytes int64) error {
	if c.Cache != nil {
		if err := c.Cache.Close(); err != nil {
			return err
		}
		c.Cache = nil
	}
	dc, err := NewDiskCache(dir, ttl, maxBytes)
	if err != nil {
		return err
	}
	c.Cache = dc
	return nil
}

// Close releases open VCR cassette and disk cache handles held by c.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	var errs []error
	if c.Cassette != nil {
		if err := c.Cassette.Close(); err != nil {
			errs = append(errs, err)
		}
		c.Cassette = nil
	}
	if c.Cache != nil {
		if err := c.Cache.Close(); err != nil {
			errs = append(errs, err)
		}
		c.Cache = nil
	}
	return errors.Join(errs...)
}

type httpResponse struct {
	StatusCode int
	Body       []byte
	Headers    http.Header
	LatencyMS  float64
}

// Decide dispatches Ask via VCR replay/record, local cache, or upstream HTTP.
func (c *Client) Decide(ctx context.Context, target config.ResolvedTarget, ask Ask) (Reply, error) {
	if c.Cassette != nil && c.Cassette.Mode() == "replay" {
		digest, _, err := ComputeDecideDigest(target, ask)
		if err != nil {
			return Reply{}, err
		}
		reply, ok, err := c.Cassette.LookupDecide(digest)
		if err != nil {
			return Reply{}, err
		}
		if !ok {
			return Reply{}, fmt.Errorf("vcr replay miss for %s (op=decide, model=%s, questions=[%s])", digest, target.Model, strings.Join(ask.Questions.Keys(), ","))
		}
		c.notifyCache("vcr_replay")
		return rehydrateReplySpans(reply, ask), nil
	}

	if c.Cassette != nil && c.Cassette.Mode() == "record" {
		digest, mediaDigests, err := ComputeDecideDigest(target, ask)
		if err != nil {
			return Reply{}, err
		}
		reply, err := c.decideNetwork(ctx, target, ask)
		if err != nil {
			return Reply{}, err
		}
		if err := c.Cassette.RecordDecide(digest, target.Model, reply.Meta.Wire, mediaDigests, reply); err != nil {
			return Reply{}, err
		}
		c.notifyCache("vcr_record")
		return reply, nil
	}

	if c.Cache != nil {
		digest, _, err := ComputeDecideDigest(target, ask)
		if err == nil {
			if reply, ok := c.Cache.GetDecide(digest); ok {
				c.notifyCache("hit")
				return rehydrateReplySpans(reply, ask), nil
			}
			c.notifyCache("miss")
		}
		reply, netErr := c.decideNetwork(ctx, target, ask)
		if netErr != nil {
			return Reply{}, netErr
		}
		if err == nil && reply.Meta.Calibrated {
			_ = c.Cache.PutDecide(digest, reply)
		}
		return reply, nil
	}

	return c.decideNetwork(ctx, target, ask)
}

func (c *Client) decideNetwork(ctx context.Context, target config.ResolvedTarget, ask Ask) (Reply, error) {
	wireMode := selectWire(target.Wire, ask)
	ctx = withWireCallMeta(ctx, wireMode, target.Tier)
	switch wireMode {
	case "systemone":
		return c.sendSystemOne(ctx, target, ask)
	case "openai":
		return c.sendOpenAIDecisions(ctx, target, ask)
	case "openrouter":
		return c.sendOpenRouter(ctx, target, ask)
	case "liquid":
		return c.sendLiquid(ctx, target, ask)
	default:
		return Reply{}, fmt.Errorf("unsupported wire %q", wireMode)
	}
}

func selectWire(configured string, ask Ask) string {
	w := strings.ToLower(strings.TrimSpace(configured))
	if w != "" && w != "auto" {
		return w
	}
	if strings.TrimSpace(ask.CacheKey) != "" && !hasNonImageMedia(ask) && !hasSpanQuestion(ask) {
		return "openai"
	}
	return "systemone"
}

func hasNonImageMedia(ask Ask) bool {
	for _, p := range ask.Media {
		if p.Kind != "image" {
			return true
		}
	}
	return false
}

func hasSpanQuestion(ask Ask) bool {
	if ask.Questions == nil {
		return false
	}
	for _, e := range ask.Questions.Entries {
		if e.Value.Type == "span" {
			return true
		}
	}
	return false
}

func (c *Client) doJSON(ctx context.Context, method, fullURL, apiKey string, payload any) (_ httpResponse, retErr error) {
	meta := wireCallMetaFromContext(ctx)
	started := time.Now()
	retriesDone := 0
	lastStatus := 0
	if c.Observer != nil && c.Observer.StartUpstreamSpan != nil {
		var finish func(duration time.Duration, retries, statusCode int, err error)
		ctx, finish = c.Observer.StartUpstreamSpan(ctx, meta.wireName, meta.tier)
		defer func() {
			finish(time.Since(started), retriesDone, lastStatus, retErr)
		}()
	}

	var bodyBytes []byte
	if payload != nil {
		var err error
		bodyBytes, err = json.Marshal(payload)
		if err != nil {
			return httpResponse{}, fmt.Errorf("marshal request: %w", err)
		}
	}

	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: config.DefaultTimeout}
	}
	retries := c.MaxRetries
	if retries < 0 {
		retries = 0
	}

	for attempt := 0; attempt <= retries; attempt++ {
		var bodyReader io.Reader
		if bodyBytes != nil {
			bodyReader = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
		if err != nil {
			return httpResponse{}, fmt.Errorf("build request: %w", err)
		}
		if bodyBytes != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Accept", "application/json")
		if strings.TrimSpace(apiKey) != "" {
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
		}
		if c.Observer != nil && c.Observer.Traceparent != nil {
			if tp := strings.TrimSpace(c.Observer.Traceparent(ctx)); tp != "" {
				req.Header.Set("Traceparent", tp)
			}
		}

		resp, err := httpClient.Do(req)
		if err != nil {
			return httpResponse{}, fmt.Errorf("request %s: %w", fullURL, err)
		}
		lastStatus = resp.StatusCode
		limited := io.LimitReader(resp.Body, maxResponseBytes+1)
		raw, readErr := io.ReadAll(limited)
		_ = resp.Body.Close()
		if readErr != nil {
			return httpResponse{}, fmt.Errorf("read response from %s: %w", fullURL, readErr)
		}
		if int64(len(raw)) > maxResponseBytes {
			return httpResponse{}, fmt.Errorf("response from %s exceeded %d bytes", fullURL, maxResponseBytes)
		}

		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == 529) && attempt < retries {
			retriesDone++
			wait := retryDelay(resp.Header.Get("Retry-After"), attempt)
			select {
			case <-ctx.Done():
				return httpResponse{}, ctx.Err()
			case <-time.After(wait):
			}
			continue
		}

		latency := float64(time.Since(started).Microseconds()) / 1000.0
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			err := parseAPIError(resp.StatusCode, fullURL, raw)
			if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == 529) && attempt > 0 {
				var apiErr *APIError
				if errors.As(err, &apiErr) {
					apiErr.Message = fmt.Sprintf("%s (retries exhausted after %d attempts; do not retry)", apiErr.Message, attempt+1)
				}
			}
			return httpResponse{}, err
		}

		return httpResponse{
			StatusCode: resp.StatusCode,
			Body:       raw,
			Headers:    resp.Header,
			LatencyMS:  round2(latency),
		}, nil
	}

	return httpResponse{}, fmt.Errorf("upstream %s exhausted retries", fullURL)
}

func retryDelay(retryAfter string, attempt int) time.Duration {
	if s := strings.TrimSpace(retryAfter); s != "" {
		if secs, err := strconv.Atoi(s); err == nil && secs > 0 {
			d := time.Duration(secs) * time.Second
			if d > 15*time.Second {
				d = 15 * time.Second
			}
			return d
		}
	}
	base := 200 * time.Millisecond
	shift := min(attempt, 5)
	d := base * time.Duration(1<<shift)
	jitter := time.Duration(rand.IntN(100)) * time.Millisecond
	return d + jitter
}

func parseAPIError(status int, endpoint string, body []byte) error {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err == nil {
		if errObj, ok := parsed["error"].(map[string]any); ok {
			code, _ := errObj["code"].(string)
			if code == "" {
				code, _ = errObj["type"].(string)
			}
			msg, _ := errObj["message"].(string)
			if msg != "" {
				return &APIError{StatusCode: status, Endpoint: endpoint, Code: code, Message: msg}
			}
		}
		if detail, ok := parsed["detail"]; ok {
			switch d := detail.(type) {
			case string:
				return &APIError{StatusCode: status, Endpoint: endpoint, Message: d}
			default:
				b, _ := json.Marshal(d)
				return &APIError{StatusCode: status, Endpoint: endpoint, Message: string(b)}
			}
		}
		if msg, ok := parsed["message"].(string); ok && msg != "" {
			return &APIError{StatusCode: status, Endpoint: endpoint, Message: msg}
		}
	}
	trimmed := strings.TrimSpace(string(body))
	if len(trimmed) > 300 {
		trimmed = trimmed[:300] + "..."
	}
	if trimmed == "" {
		trimmed = http.StatusText(status)
	}
	return &APIError{StatusCode: status, Endpoint: endpoint, Message: trimmed}
}

func extractMeta(wireName, endpoint string, resp httpResponse) ReplyMeta {
	meta := ReplyMeta{
		Wire:       wireName,
		Endpoint:   endpoint,
		LatencyMS:  resp.LatencyMS,
		Calibrated: true,
		ScoreKind:  strings.TrimSpace(resp.Headers.Get("x-roundhouse-score-kind")),
	}
	for _, hdr := range []string{"x-roundhouse-request-id", "x-typesafe-request-id", "x-request-id"} {
		if v := strings.TrimSpace(resp.Headers.Get(hdr)); v != "" {
			meta.RequestID = v
			break
		}
	}
	for _, w := range resp.Headers.Values("x-roundhouse-warning") {
		for _, part := range strings.Split(w, ",") {
			p := strings.TrimSpace(part)
			if p == "" {
				continue
			}
			meta.Warnings = append(meta.Warnings, p)
			if strings.Contains(strings.ToLower(p), "uncalibrated") {
				meta.Calibrated = false
			}
		}
	}
	if dropped := strings.TrimSpace(resp.Headers.Get("x-roundhouse-dropped-fields")); dropped != "" {
		for _, f := range strings.Split(dropped, ",") {
			if p := strings.TrimSpace(f); p != "" {
				meta.DroppedFields = append(meta.DroppedFields, p)
			}
		}
	}
	return meta
}

// endpointURL joins baseURL and path while avoiding /v1/v1 or /api/api duplication.
func endpointURL(baseURL, path string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return "", fmt.Errorf("invalid base_url %q: %w", baseURL, err)
	}
	if u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("base_url %q must include scheme and host", baseURL)
	}
	basePath := strings.TrimRight(u.Path, "/")
	if strings.HasSuffix(basePath, "/v1") && strings.HasPrefix(path, "/v1/") {
		path = strings.TrimPrefix(path, "/v1")
	} else if strings.HasSuffix(basePath, "/api") && strings.HasPrefix(path, "/api/") {
		path = strings.TrimPrefix(path, "/api")
	} else if strings.HasSuffix(basePath, "/decisions") && strings.HasPrefix(path, "/decisions/") {
		path = strings.TrimPrefix(path, "/decisions")
	}
	u.Path = basePath + path
	u.RawQuery = ""
	return u.String(), nil
}

func round2(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}

// IsNotFoundOrUnimplemented reports whether err indicates an upstream route is absent.
func IsNotFoundOrUnimplemented(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.StatusCode == http.StatusNotFound ||
		apiErr.StatusCode == http.StatusMethodNotAllowed ||
		apiErr.StatusCode == http.StatusNotImplemented
}
