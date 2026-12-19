package mcpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/decide"
)

func TestOAuthTrustProxyHeaders(t *testing.T) {
	tests := []struct {
		name              string
		trustProxyHeaders bool
		explicitResource  string
		forwardedProto    string
		wantResource      string
		wantMetadataURL   string
	}{
		{
			name:              "default ignores spoofed X-Forwarded-Proto",
			trustProxyHeaders: false,
			forwardedProto:    "https",
			wantResource:      "http://example.internal/_/mcp",
			wantMetadataURL:   "http://example.internal/.well-known/oauth-protected-resource/_/mcp",
		},
		{
			name:              "trust enabled honors X-Forwarded-Proto https",
			trustProxyHeaders: true,
			forwardedProto:    "https",
			wantResource:      "https://example.internal/_/mcp",
			wantMetadataURL:   "https://example.internal/.well-known/oauth-protected-resource/_/mcp",
		},
		{
			name:              "explicit resource overrides when trust disabled",
			trustProxyHeaders: false,
			explicitResource:  "https://api.example.com/_/mcp",
			forwardedProto:    "http",
			wantResource:      "https://api.example.com/_/mcp",
			wantMetadataURL:   "https://api.example.com/.well-known/oauth-protected-resource/_/mcp",
		},
		{
			name:              "explicit resource overrides when trust enabled",
			trustProxyHeaders: true,
			explicitResource:  "https://api.example.com/_/mcp",
			forwardedProto:    "http",
			wantResource:      "https://api.example.com/_/mcp",
			wantMetadataURL:   "https://api.example.com/.well-known/oauth-protected-resource/_/mcp",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.BaseURL = "http://127.0.0.1:7700"
			cfg.Auth.Issuer = "https://idp.example.com"
			cfg.Auth.TrustProxyHeaders = tc.trustProxyHeaders
			cfg.Auth.Resource = tc.explicitResource

			h := NewHTTPHandler(decide.NewService(cfg))

			req := httptest.NewRequest(http.MethodGet, "http://example.internal/.well-known/oauth-protected-resource", nil)
			req.Host = "example.internal"
			if tc.forwardedProto != "" {
				req.Header.Set("X-Forwarded-Proto", tc.forwardedProto)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("GET /.well-known/oauth-protected-resource status = %d, want 200", rec.Code)
			}
			var prm struct {
				Resource string `json:"resource"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &prm); err != nil {
				t.Fatalf("decode PRM: %v", err)
			}
			if prm.Resource != tc.wantResource {
				t.Errorf("PRM resource = %q, want %q", prm.Resource, tc.wantResource)
			}

			mcpReq := httptest.NewRequest(http.MethodPost, "http://example.internal/_/mcp", strings.NewReader(`{}`))
			mcpReq.Host = "example.internal"
			mcpReq.Header.Set("Content-Type", "application/json")
			if tc.forwardedProto != "" {
				mcpReq.Header.Set("X-Forwarded-Proto", tc.forwardedProto)
			}
			mcpRec := httptest.NewRecorder()
			h.ServeHTTP(mcpRec, mcpReq)

			if mcpRec.Code != http.StatusUnauthorized {
				t.Fatalf("POST /_/mcp status = %d, want 401", mcpRec.Code)
			}
			wwwAuth := mcpRec.Header().Get("WWW-Authenticate")
			wantParam := `resource_metadata="` + tc.wantMetadataURL + `"`
			if !strings.Contains(wwwAuth, wantParam) {
				t.Errorf("WWW-Authenticate = %q, want substring %q", wwwAuth, wantParam)
			}
		})
	}
}
