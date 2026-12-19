package mcpserver

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/roundhouse-is/what-if/internal/auth"
	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/decide"
	"github.com/roundhouse-is/what-if/internal/telemetry"
	"github.com/roundhouse-is/what-if/internal/version"
)

// NewHTTPHandler constructs the HTTP router exposing /healthz, optional RFC 9728 metadata, and /_/mcp.
func NewHTTPHandler(svc *decide.Service) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"version": version.Version,
			"commit":  version.Commit,
		})
	})

	mcpHandler := http.Handler(mcp.NewStreamableHTTPHandler(func(_ *http.Request) *mcp.Server {
		return New(svc)
	}, &mcp.StreamableHTTPOptions{}))

	var verifier *auth.Verifier
	if svc.Cfg.Auth.OAuthEnabled() {
		prmHandler := protectedResourceMetadataHandler(svc.Cfg.Auth)
		mux.Handle("/.well-known/oauth-protected-resource", prmHandler)
		mux.Handle("/.well-known/oauth-protected-resource/_/mcp", prmHandler)
		verifier = auth.NewVerifier(svc.Cfg.Auth, svc.Cfg.ServerToken, nil)
	}

	traceMiddleware := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := telemetry.WithIncomingTraceparent(r.Context(), r.Header.Get("Traceparent"))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}

	mux.Handle("/_/mcp", wrapHTTPAuth(svc.Cfg, verifier, traceMiddleware(mcpHandler)))

	if svc.Cfg.Telemetry.MetricsEnabled {
		var metricsHandler http.Handler
		if svc.Metrics != nil {
			metricsHandler = svc.Metrics
		} else {
			metricsHandler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeJSONError(w, http.StatusServiceUnavailable, "metrics_error", "metrics registry unavailable")
			})
		}
		if !svc.Cfg.Telemetry.MetricsPublic {
			metricsHandler = wrapHTTPAuth(svc.Cfg, verifier, metricsHandler)
		}
		mux.Handle("GET /_/metrics", metricsHandler)
	}

	if svc.Cfg.EnableMediaUpload {
		var uploadHandler http.Handler
		if err := svc.InitUploadStore(); err != nil {
			uploadHandler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeJSONError(w, http.StatusServiceUnavailable, "media_error", "media upload store unavailable")
			})
		} else {
			uploadHandler = newMediaHTTPMux(svc)
		}
		authedMedia := wrapHTTPAuth(svc.Cfg, verifier, uploadHandler)
		mux.Handle("POST /_/media", authedMedia)
		mux.Handle("DELETE /_/media/{id}", authedMedia)
	}
	return mux
}

func wrapHTTPAuth(cfg config.Config, verifier *auth.Verifier, next http.Handler) http.Handler {
	if cfg.Auth.OAuthEnabled() && verifier != nil {
		return oauthMiddleware(cfg, verifier, next)
	}
	if strings.TrimSpace(cfg.ServerToken) != "" {
		return bearerMiddleware(cfg.ServerToken, next)
	}
	if cfg.Auth.Passthrough {
		return passthroughRequireMiddleware(cfg.Auth, next)
	}
	return next
}

// ServeHTTP listens on listenAddr and serves Streamable HTTP MCP until ctx closes.
func ServeHTTP(ctx context.Context, svc *decide.Service, listenAddr string) error {
	if svc.Cfg.EnableMediaUpload && !svc.Cfg.HTTPAuthEnabled() && !isLoopbackListen(listenAddr) {
		return fmt.Errorf("refusing to serve enable_media_upload on non-loopback %s without HTTP authentication (server_token, auth, or passthrough)", listenAddr)
	}
	if err := svc.InitObservability(); err != nil {
		return err
	}
	defer func() { _ = svc.Close() }()
	if svc.Cfg.EnableMediaUpload {
		if err := svc.InitUploadStore(); err != nil {
			return err
		}
	}
	if !svc.Cfg.HTTPAuthEnabled() && !isLoopbackListen(listenAddr) {
		fmt.Fprintf(os.Stderr, "what-if: warning: serving %s without HTTP authentication (server_token, auth, or passthrough)\n", listenAddr)
	}

	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           NewHTTPHandler(svc),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		return <-errCh
	}
}

func protectedResourceMetadataHandler(cfg config.AuthConfig) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resourceURL := strings.TrimSpace(cfg.Resource)
		if resourceURL == "" {
			resourceURL = deriveRequestResourceURL(r, "/_/mcp", cfg.TrustProxyHeaders)
		}
		meta := auth.ProtectedResourceMetadata(cfg, resourceURL)
		sdkauth.ProtectedResourceMetadataHandler(meta).ServeHTTP(w, r)
	})
}

func oauthMiddleware(cfg config.Config, verifier *auth.Verifier, next http.Handler) http.Handler {
	if resourceURL := strings.TrimSpace(cfg.Auth.Resource); resourceURL != "" {
		opts := &sdkauth.RequireBearerTokenOptions{
			ResourceMetadataURL:    auth.ResourceMetadataURL(resourceURL),
			Scopes:                 slices.Clone(cfg.Auth.RequiredScopes),
			AllowMissingExpiration: cfg.Auth.AllowMissingExpiration,
			ClockSkew:              cfg.Auth.ClockSkew.Duration,
		}
		return sdkauth.RequireBearerToken(verifier.VerifyToken, opts)(next)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resourceURL := deriveRequestResourceURL(r, "/_/mcp", cfg.Auth.TrustProxyHeaders)
		opts := &sdkauth.RequireBearerTokenOptions{
			ResourceMetadataURL:    auth.ResourceMetadataURL(resourceURL),
			Scopes:                 slices.Clone(cfg.Auth.RequiredScopes),
			AllowMissingExpiration: cfg.Auth.AllowMissingExpiration,
			ClockSkew:              cfg.Auth.ClockSkew.Duration,
		}
		sdkauth.RequireBearerToken(verifier.VerifyToken, opts)(next).ServeHTTP(w, r)
	})
}

func passthroughRequireMiddleware(cfg config.AuthConfig, next http.Handler) http.Handler {
	headerName := cfg.EffectivePassthroughHeader(false)
	verifier := func(_ context.Context, token string, _ *http.Request) (*sdkauth.TokenInfo, error) {
		key := strings.TrimSpace(token)
		if key == "" {
			return nil, sdkauth.ErrInvalidToken
		}
		sum := sha256.Sum256([]byte(key))
		return &sdkauth.TokenInfo{
			UserID: "key:" + hex.EncodeToString(sum[:16]),
		}, nil
	}
	opts := &sdkauth.RequireBearerTokenOptions{
		AllowMissingExpiration: true,
	}
	if strings.EqualFold(headerName, "Authorization") {
		return sdkauth.RequireBearerToken(verifier, opts)(next)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := extractPassthroughKey(r.Header, cfg, false)
		if key == "" {
			writeUnauthorized(w)
			return
		}
		origAuth, hadAuth := r.Header["Authorization"]
		r2 := r.Clone(r.Context())
		r2.Header.Set("Authorization", "Bearer "+key)
		restore := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
			if hadAuth {
				req.Header["Authorization"] = origAuth
			} else {
				req.Header.Del("Authorization")
			}
			next.ServeHTTP(rw, req)
		})
		sdkauth.RequireBearerToken(verifier, opts)(restore).ServeHTTP(w, r2)
	})
}

func deriveRequestResourceURL(r *http.Request, path string, trustProxy bool) string {
	scheme := "http"
	if r.TLS != nil || (trustProxy && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")) {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		host = "127.0.0.1"
	}
	return scheme + "://" + host + path
}

func bearerMiddleware(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	want := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		const prefix = "Bearer "
		if len(auth) <= len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) {
			writeUnauthorized(w)
			return
		}
		got := []byte(auth[len(prefix):])
		if subtle.ConstantTimeCompare(got, want) != 1 {
			writeUnauthorized(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("WWW-Authenticate", `Bearer realm="what-if-mcp"`)
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"error":{"message":"unauthorized","type":"auth_error"}}`))
}

func isLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
