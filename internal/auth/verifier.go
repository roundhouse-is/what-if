package auth

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/roundhouse-is/what-if/internal/config"
)

const (
	maxBearerTokenBytes = 16 * 1024
	maxAuthBodyBytes    = 1 << 20 // 1 MiB
	defaultHTTPTimeout  = 10 * time.Second
)

// Verifier verifies inbound bearer tokens against static token, JWKS/JWT, and RFC 7662 introspection.
type Verifier struct {
	cfg         config.AuthConfig
	serverToken string
	httpClient  *http.Client
	jwks        *jwksCache
	introspect  *introspector

	discoveryMu           sync.Mutex
	discovered            bool
	resolvedJWKSURI       string
	resolvedIntrospectURL string
}

// NewVerifier constructs a Verifier configured for static bearer, OAuth 2.1 JWKS, and/or RFC 7662 introspection.
func NewVerifier(cfg config.AuthConfig, serverToken string, httpClient *http.Client) *Verifier {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	return &Verifier{
		cfg:         cfg,
		serverToken: strings.TrimSpace(serverToken),
		httpClient:  httpClient,
		jwks:        newJWKSCache(httpClient, cfg.JWKSCacheTTL.Duration),
		introspect:  newIntrospector(httpClient, cfg.IntrospectionCacheTTL.Duration),
	}
}

// VerifyToken implements github.com/modelcontextprotocol/go-sdk/auth.TokenVerifier.
func (v *Verifier) VerifyToken(ctx context.Context, token string, _ *http.Request) (*sdkauth.TokenInfo, error) {
	if token == "" || len(token) > maxBearerTokenBytes {
		return nil, sdkauth.ErrInvalidToken
	}

	if v.serverToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(v.serverToken)) == 1 {
		return &sdkauth.TokenInfo{
			UserID:     "static",
			Scopes:     slices.Clone(v.cfg.RequiredScopes),
			Expiration: time.Now().Add(time.Hour),
		}, nil
	}

	jwksURI, introspectURL, err := v.endpoints(ctx)
	if err != nil {
		return nil, err
	}

	expectedAud := expectedAudiences(v.cfg)
	if jwksURI != "" && looksLikeJWS(token) {
		return v.jwks.verifyJWT(ctx, jwksURI, token, jwtVerifyOptions{
			issuer:                 v.cfg.Issuer,
			expectedAudiences:      expectedAud,
			clockSkew:              v.cfg.ClockSkew.Duration,
			allowMissingExpiration: v.cfg.AllowMissingExpiration,
		})
	}
	if introspectURL != "" {
		return v.introspect.verifyOpaque(ctx, introspectURL, token, v.cfg, expectedAud)
	}

	return nil, sdkauth.ErrInvalidToken
}

func (v *Verifier) endpoints(ctx context.Context) (string, string, error) {
	jwksURI := strings.TrimSpace(v.cfg.JWKSURI)
	introspectURL := strings.TrimSpace(v.cfg.IntrospectionURL)
	if jwksURI != "" || introspectURL != "" || strings.TrimSpace(v.cfg.Issuer) == "" {
		return jwksURI, introspectURL, nil
	}
	if err := v.ensureDiscovery(ctx); err != nil {
		return "", "", err
	}
	v.discoveryMu.Lock()
	defer v.discoveryMu.Unlock()
	return v.resolvedJWKSURI, v.resolvedIntrospectURL, nil
}

func (v *Verifier) ensureDiscovery(ctx context.Context) error {
	v.discoveryMu.Lock()
	defer v.discoveryMu.Unlock()
	if v.discovered {
		return nil
	}

	candidates, err := discoveryURLs(v.cfg.Issuer)
	if err != nil {
		return fmt.Errorf("oauth discovery url: %w", err)
	}

	type discoveryDoc struct {
		Issuer                string `json:"issuer"`
		JWKSURI               string `json:"jwks_uri"`
		IntrospectionEndpoint string `json:"introspection_endpoint"`
	}

	var lastErr error
	for _, endpoint := range candidates {
		raw, status, fetchErr := fetchBoundedJSON(ctx, v.httpClient, endpoint)
		if fetchErr != nil {
			lastErr = fetchErr
			continue
		}
		if status < 200 || status >= 300 {
			lastErr = fmt.Errorf("discovery %s returned HTTP %d", endpoint, status)
			continue
		}
		var doc discoveryDoc
		if err := json.Unmarshal(raw, &doc); err != nil {
			lastErr = fmt.Errorf("decode discovery %s: %w", endpoint, err)
			continue
		}
		if doc.Issuer == "" || doc.Issuer != v.cfg.Issuer {
			lastErr = fmt.Errorf("discovery issuer mismatch: got %q, want %q", doc.Issuer, v.cfg.Issuer)
			continue
		}
		jwksURI := strings.TrimSpace(doc.JWKSURI)
		introspectURL := strings.TrimSpace(doc.IntrospectionEndpoint)
		if jwksURI != "" {
			if !isValidHTTPURL(jwksURI) {
				lastErr = fmt.Errorf("discovery returned invalid jwks_uri %q", jwksURI)
				continue
			}
		}
		if introspectURL != "" {
			if !isValidHTTPURL(introspectURL) {
				introspectURL = ""
			}
		}
		if jwksURI == "" && introspectURL == "" {
			lastErr = fmt.Errorf("discovery %s missing jwks_uri and introspection_endpoint", endpoint)
			continue
		}
		v.resolvedJWKSURI = jwksURI
		v.resolvedIntrospectURL = introspectURL
		v.discovered = true
		return nil
	}

	if lastErr == nil {
		lastErr = errors.New("oauth metadata discovery failed")
	}
	return lastErr
}

func discoveryURLs(issuer string) ([]string, error) {
	u, err := url.Parse(strings.TrimSpace(issuer))
	if err != nil {
		return nil, err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid issuer URL %q", issuer)
	}
	cleanPath := strings.TrimSuffix(u.Path, "/")
	base := u.Scheme + "://" + u.Host

	candidates := []string{
		base + "/.well-known/oauth-authorization-server" + cleanPath,
	}
	if cleanPath != "" {
		candidates = append(candidates, base+"/.well-known/openid-configuration"+cleanPath)
	}
	oidcSuffix := strings.TrimRight(strings.TrimSpace(issuer), "/") + "/.well-known/openid-configuration"
	if !slices.Contains(candidates, oidcSuffix) {
		candidates = append(candidates, oidcSuffix)
	}
	return candidates, nil
}

func isValidHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func fetchBoundedJSON(ctx context.Context, client *http.Client, targetURL string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAuthBodyBytes+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if len(body) > maxAuthBodyBytes {
		return nil, resp.StatusCode, fmt.Errorf("response from %s exceeded %d bytes", targetURL, maxAuthBodyBytes)
	}
	return body, resp.StatusCode, nil
}

func looksLikeJWS(token string) bool {
	if strings.Count(token, ".") != 2 {
		return false
	}
	hdrPart, rest, _ := strings.Cut(token, ".")
	payloadPart, sigPart, _ := strings.Cut(rest, ".")
	if hdrPart == "" || payloadPart == "" || sigPart == "" {
		return false
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(hdrPart)
	if err != nil {
		return false
	}
	var hdrObj map[string]any
	return json.Unmarshal(hdrBytes, &hdrObj) == nil && hdrObj != nil
}

func expectedAudiences(cfg config.AuthConfig) []string {
	if len(cfg.Audience) > 0 {
		return cfg.Audience
	}
	if strings.TrimSpace(cfg.Resource) != "" {
		return []string{strings.TrimSpace(cfg.Resource)}
	}
	return nil
}

func matchesAnyAudience(claimsAud, expected []string) bool {
	if len(expected) == 0 {
		return true
	}
	if len(claimsAud) == 0 {
		return false
	}
	for _, want := range expected {
		if oauthex.MatchesResource(claimsAud, want) {
			return true
		}
	}
	return false
}

// ProtectedResourceMetadata builds RFC 9728 metadata for resourceURL from cfg.
func ProtectedResourceMetadata(cfg config.AuthConfig, resourceURL string) *oauthex.ProtectedResourceMetadata {
	authServers := slices.Clone(cfg.AuthorizationServers)
	if len(authServers) == 0 && strings.TrimSpace(cfg.Issuer) != "" {
		authServers = []string{strings.TrimSpace(cfg.Issuer)}
	}
	scopes := slices.Clone(cfg.ScopesSupported)
	if len(scopes) == 0 {
		scopes = slices.Clone(cfg.RequiredScopes)
	}
	return &oauthex.ProtectedResourceMetadata{
		Resource:               resourceURL,
		AuthorizationServers:   authServers,
		ScopesSupported:        scopes,
		BearerMethodsSupported: []string{"header"},
		ResourceName:           "what-if-mcp",
	}
}

// ResourceMetadataURL derives the RFC 9728 protected-resource metadata URL for a resource URL.
func ResourceMetadataURL(resourceURL string) string {
	u, err := url.Parse(strings.TrimSpace(resourceURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "/.well-known/oauth-protected-resource"
	}
	cleanPath := strings.TrimRight(u.EscapedPath(), "/")
	u.Path = "/.well-known/oauth-protected-resource" + cleanPath
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}
