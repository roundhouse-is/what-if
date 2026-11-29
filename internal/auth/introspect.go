package auth

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/roundhouse-is/what-if/internal/config"
)

const maxIntrospectionCacheEntries = 1024

type cachedIntrospection struct {
	info      sdkauth.TokenInfo
	expiresAt time.Time
}

type introspector struct {
	httpClient *http.Client
	cacheTTL   time.Duration

	mu    sync.Mutex
	cache map[[32]byte]cachedIntrospection
}

func newIntrospector(httpClient *http.Client, cacheTTL time.Duration) *introspector {
	return &introspector{
		httpClient: httpClient,
		cacheTTL:   cacheTTL,
		cache:      make(map[[32]byte]cachedIntrospection),
	}
}

func (i *introspector) verifyOpaque(
	ctx context.Context,
	introspectURL string,
	token string,
	cfg config.AuthConfig,
	expectedAudiences []string,
) (*sdkauth.TokenInfo, error) {
	key := sha256.Sum256([]byte(token))
	now := time.Now()
	if info, ok := i.lookup(key, now); ok {
		return info, nil
	}

	form := url.Values{}
	form.Set("token", token)
	form.Set("token_type_hint", "access_token")

	useBasic := strings.ToLower(strings.TrimSpace(cfg.IntrospectionAuthMethod)) != "client_secret_post"
	if !useBasic {
		if cfg.IntrospectionClientID != "" {
			form.Set("client_id", cfg.IntrospectionClientID)
		}
		if cfg.IntrospectionClientSecret != "" {
			form.Set("client_secret", cfg.IntrospectionClientSecret)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, introspectURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("build introspection request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if useBasic && (cfg.IntrospectionClientID != "" || cfg.IntrospectionClientSecret != "") {
		req.SetBasicAuth(cfg.IntrospectionClientID, cfg.IntrospectionClientSecret)
	}

	resp, err := i.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("introspection request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAuthBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read introspection response: %w", err)
	}
	if len(body) > maxAuthBodyBytes {
		return nil, fmt.Errorf("introspection response exceeded %d bytes", maxAuthBodyBytes)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("introspection returned HTTP %d", resp.StatusCode)
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode introspection response: %w", err)
	}

	var active bool
	if err := json.Unmarshal(raw["active"], &active); err != nil || !active {
		return nil, fmt.Errorf("%w: token inactive", sdkauth.ErrInvalidToken)
	}

	expTime, hasExp, err := parseNumericDate(raw["exp"])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid introspection exp", sdkauth.ErrInvalidToken)
	}
	if !hasExp {
		if !cfg.AllowMissingExpiration {
			return nil, fmt.Errorf("%w: token missing expiration", sdkauth.ErrInvalidToken)
		}
	} else if expTime.Add(cfg.ClockSkew.Duration).Before(now) {
		return nil, fmt.Errorf("%w: token expired", sdkauth.ErrInvalidToken)
	}

	nbfTime, hasNbf, err := parseNumericDate(raw["nbf"])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid introspection nbf", sdkauth.ErrInvalidToken)
	}
	if hasNbf && now.Add(cfg.ClockSkew.Duration).Before(nbfTime) {
		return nil, fmt.Errorf("%w: token not yet valid", sdkauth.ErrInvalidToken)
	}

	var iss string
	if v, ok := raw["iss"]; ok {
		_ = json.Unmarshal(v, &iss)
	}
	// RFC 7662 §2.2 makes iss optional; validate when present.
	if cfg.Issuer != "" && iss != "" && iss != cfg.Issuer {
		return nil, fmt.Errorf("%w: invalid issuer", sdkauth.ErrInvalidToken)
	}

	audList, err := parseStringOrList(raw["aud"])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid audience", sdkauth.ErrInvalidToken)
	}
	if !matchesAnyAudience(audList, expectedAudiences) {
		return nil, fmt.Errorf("%w: invalid audience", sdkauth.ErrInvalidToken)
	}

	var sub, clientID string
	if v, ok := raw["sub"]; ok {
		_ = json.Unmarshal(v, &sub)
	}
	if v, ok := raw["client_id"]; ok {
		_ = json.Unmarshal(v, &clientID)
	}
	userID := strings.TrimSpace(sub)
	if userID == "" {
		userID = strings.TrimSpace(clientID)
	}

	info := &sdkauth.TokenInfo{
		Scopes:     extractScopes(raw["scope"], raw["scp"]),
		Expiration: expTime,
		UserID:     userID,
	}

	i.store(key, info, now)
	return info, nil
}

func (i *introspector) lookup(key [32]byte, now time.Time) (*sdkauth.TokenInfo, bool) {
	if i.cacheTTL <= 0 {
		return nil, false
	}
	i.mu.Lock()
	defer i.mu.Unlock()

	entry, ok := i.cache[key]
	if !ok {
		return nil, false
	}
	if !now.Before(entry.expiresAt) {
		delete(i.cache, key)
		return nil, false
	}
	cloned := entry.info
	cloned.Scopes = slices.Clone(entry.info.Scopes)
	return &cloned, true
}

func (i *introspector) store(key [32]byte, info *sdkauth.TokenInfo, now time.Time) {
	if i.cacheTTL <= 0 || info == nil {
		return
	}
	expiresAt := now.Add(i.cacheTTL)
	if !info.Expiration.IsZero() && info.Expiration.Before(expiresAt) {
		expiresAt = info.Expiration
	}
	if !now.Before(expiresAt) {
		return
	}

	i.mu.Lock()
	defer i.mu.Unlock()

	for k, e := range i.cache {
		if !now.Before(e.expiresAt) {
			delete(i.cache, k)
		}
	}
	if len(i.cache) >= maxIntrospectionCacheEntries {
		for k := range i.cache {
			delete(i.cache, k)
			if len(i.cache) < maxIntrospectionCacheEntries {
				break
			}
		}
	}

	cloned := *info
	cloned.Scopes = slices.Clone(info.Scopes)
	i.cache[key] = cachedIntrospection{
		info:      cloned,
		expiresAt: expiresAt,
	}
}
