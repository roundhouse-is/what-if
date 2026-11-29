package mcpserver

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/abn/what-if-mcp/internal/decide"
	"github.com/abn/what-if-mcp/internal/version"
)

// NewHTTPHandler constructs the HTTP router exposing /healthz and /_/mcp.
func NewHTTPHandler(svc *decide.Service) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"version": version.Version,
			"commit":  version.Commit,
			"config":  svc.Cfg.Redacted(),
		})
	})

	mcpHandler := mcp.NewStreamableHTTPHandler(func(_ *http.Request) *mcp.Server {
		return New(svc)
	}, &mcp.StreamableHTTPOptions{})

	mux.Handle("/_/mcp", bearerMiddleware(svc.Cfg.ServerToken, mcpHandler))
	return mux
}

// ServeHTTP listens on listenAddr and serves Streamable HTTP MCP until ctx closes.
func ServeHTTP(ctx context.Context, svc *decide.Service, listenAddr string) error {
	if svc.Cfg.ServerToken == "" && !isLoopbackListen(listenAddr) {
		fmt.Fprintf(os.Stderr, "what-if: warning: serving %s without server_token or WHAT_IF_SERVER_TOKEN\n", listenAddr)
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
