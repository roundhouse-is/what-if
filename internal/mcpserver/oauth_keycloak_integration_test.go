//go:build integration

package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth/extauth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/decide"
)

type kcTokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
}

func kcTokenRequest(t *testing.T, tokenURL, clientID, clientSecret string, form url.Values) kcTokenResponse {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(clientID, clientSecret)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", tokenURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("token request (%s, grant=%s) failed HTTP %d: %s", clientID, form.Get("grant_type"), resp.StatusCode, string(body))
	}
	var out kcTokenResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode token response: %v (%s)", err, string(body))
	}
	if out.AccessToken == "" {
		t.Fatalf("empty access_token in response: %s", string(body))
	}
	return out
}

func kcClientCredentialsToken(t *testing.T, tokenURL, clientID, clientSecret, scope string) kcTokenResponse {
	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	if scope != "" {
		form.Set("scope", scope)
	}
	return kcTokenRequest(t, tokenURL, clientID, clientSecret, form)
}

func kcPasswordToken(t *testing.T, tokenURL, clientID, clientSecret, username, password, scope string) kcTokenResponse {
	form := url.Values{}
	form.Set("grant_type", "password")
	form.Set("username", username)
	form.Set("password", password)
	if scope != "" {
		form.Set("scope", scope)
	}
	return kcTokenRequest(t, tokenURL, clientID, clientSecret, form)
}

func kcRevokeToken(t *testing.T, revokeURL, clientID, clientSecret, token, tokenTypeHint string) {
	t.Helper()
	form := url.Values{}
	form.Set("token", token)
	if tokenTypeHint != "" {
		form.Set("token_type_hint", tokenTypeHint)
	}
	req, err := http.NewRequest(http.MethodPost, revokeURL, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(clientID, clientSecret)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", revokeURL, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke failed HTTP %d: %s", resp.StatusCode, string(body))
	}
}

func TestKeycloakOAuthIntegration(t *testing.T) {
	keycloakURL := strings.TrimRight(strings.TrimSpace(os.Getenv("WHAT_IF_KEYCLOAK_URL")), "/")
	if keycloakURL == "" {
		t.Skip("WHAT_IF_KEYCLOAK_URL not set; run make test/oauth")
	}

	realmIssuer := keycloakURL + "/realms/what-if"
	tokenURL := realmIssuer + "/protocol/openid-connect/token"
	introspectURL := realmIssuer + "/protocol/openid-connect/token/introspect"
	revokeURL := realmIssuer + "/protocol/openid-connect/revoke"

	const defaultUpKey = "default-up-key"
	const callerKey = "caller-upstream-key"
	const staticOpTok = "static-op-tok"

	var mu sync.Mutex
	var upstreamAuths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		upstreamAuths = append(upstreamAuths, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"clef-flash","answers":{"ok":{"type":"noul","noul":0.93}}}`))
	}))
	t.Cleanup(upstream.Close)

	// Start unstarted so cfg.Auth.Resource matches exact bound address before serving.
	cfgJWKS := config.Default()
	cfgJWKS.BaseURL = upstream.URL
	cfgJWKS.APIKey = defaultUpKey
	cfgJWKS.Wire = "systemone"
	cfgJWKS.ServerToken = staticOpTok
	cfgJWKS.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	cfgJWKS.Auth.Issuer = realmIssuer
	cfgJWKS.Auth.Audience = []string{"what-if-mcp"}
	cfgJWKS.Auth.RequiredScopes = []string{"decide:read"}
	cfgJWKS.Auth.Passthrough = true

	ts := httptest.NewUnstartedServer(nil)
	cfgJWKS.Auth.Resource = "http://" + ts.Listener.Addr().String() + "/_/mcp"
	ts.Config.Handler = NewHTTPHandler(decide.NewService(cfgJWKS))
	ts.Start()
	t.Cleanup(ts.Close)

	t.Run("1_oidc_discovery_jwks_sep1046_and_hybrid_abc", func(t *testing.T) {
		mu.Lock()
		upstreamAuths = nil
		mu.Unlock()

		oauthHandler, err := extauth.NewClientCredentialsHandler(&extauth.ClientCredentialsHandlerConfig{
			Credentials: &oauthex.ClientCredentials{
				Issuer:           realmIssuer,
				ClientID:         "mcp-client",
				ClientSecretAuth: &oauthex.ClientSecretAuth{ClientSecret: "mcp-client-secret"},
			},
		})
		if err != nil {
			t.Fatalf("NewClientCredentialsHandler: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		t.Cleanup(cancel)

		client := mcp.NewClient(&mcp.Implementation{Name: "kc-sep1046", Version: "1.0.0"}, nil)
		sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{
			Endpoint:     ts.URL + "/_/mcp",
			OAuthHandler: oauthHandler,
			HTTPClient: &http.Client{
				Transport: multiHeaderRT{
					headers: map[string]string{"X-Upstream-API-Key": callerKey},
					base:    http.DefaultTransport,
				},
			},
		}, nil)
		if err != nil {
			t.Fatalf("SEP-1046 Connect failed: %v", err)
		}
		t.Cleanup(func() { _ = sess.Close() })

		res, err := sess.CallTool(ctx, &mcp.CallToolParams{
			Name: "decide",
			Arguments: map[string]any{
				"model":     "fast",
				"state":     "healthy deployment",
				"questions": map[string]any{"ok": map[string]any{"type": "noul", "instructions": "Healthy?"}},
			},
		})
		if err != nil || res.IsError {
			t.Fatalf("SEP-1046 CallTool(decide) failed: err=%v res=%s", err, toolText(res))
		}

		// Verify static operator bearer + X-Upstream-API-Key also works alongside Keycloak OAuth.
		sessStatic := connectHTTPClient(t, ts.URL+"/_/mcp", map[string]string{
			"Authorization":      "Bearer " + staticOpTok,
			"X-Upstream-API-Key": callerKey,
		})
		resStatic, err := sessStatic.CallTool(ctx, &mcp.CallToolParams{
			Name: "decide",
			Arguments: map[string]any{
				"model":     "fast",
				"state":     "static check",
				"questions": map[string]any{"ok": map[string]any{"type": "noul", "instructions": "Healthy?"}},
			},
		})
		if err != nil || resStatic.IsError {
			t.Fatalf("hybrid static+passthrough CallTool(decide) failed: err=%v res=%s", err, toolText(resStatic))
		}

		mu.Lock()
		defer mu.Unlock()
		if len(upstreamAuths) != 2 {
			t.Fatalf("expected 2 upstream requests, got %d (%v)", len(upstreamAuths), upstreamAuths)
		}
		for _, hdr := range upstreamAuths {
			if hdr != "Bearer "+callerKey {
				t.Fatalf("expected caller pass-through key, got %q", hdr)
			}
		}
	})

	t.Run("2_negative_wrong_aud_and_insufficient_scope", func(t *testing.T) {
		wrongAudTok := kcClientCredentialsToken(t, tokenURL, "wrong-aud-client", "wrong-aud-secret", "")
		req401, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/mcp", strings.NewReader(`{}`))
		req401.Header.Set("Authorization", "Bearer "+wrongAudTok.AccessToken)
		req401.Header.Set("Content-Type", "application/json")
		resp401, err := http.DefaultClient.Do(req401)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp401.Body.Close()
		if resp401.StatusCode != http.StatusUnauthorized {
			t.Fatalf("wrong audience token expected 401, got %d", resp401.StatusCode)
		}

		noScopeTok := kcClientCredentialsToken(t, tokenURL, "no-scope-client", "no-scope-secret", "")
		req403, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/mcp", strings.NewReader(`{}`))
		req403.Header.Set("Authorization", "Bearer "+noScopeTok.AccessToken)
		req403.Header.Set("Content-Type", "application/json")
		resp403, err := http.DefaultClient.Do(req403)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp403.Body.Close()
		if resp403.StatusCode != http.StatusForbidden {
			t.Fatalf("missing scope token expected 403, got %d", resp403.StatusCode)
		}
		www := resp403.Header.Get("WWW-Authenticate")
		wantMeta := ts.URL + "/.well-known/oauth-protected-resource/_/mcp"
		if !strings.Contains(www, wantMeta) || !strings.Contains(www, `scope="decide:read"`) {
			t.Fatalf("403 WWW-Authenticate = %q, want resource_metadata=%q and scope=decide:read", www, wantMeta)
		}
	})

	t.Run("3_multi_user_session_isolation", func(t *testing.T) {
		aliceTok := kcPasswordToken(t, tokenURL, "mcp-client", "mcp-client-secret", "alice", "alice-pass", "decide:read")
		bobTok := kcPasswordToken(t, tokenURL, "mcp-client", "mcp-client-secret", "bob", "bob-pass", "decide:read")

		initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"alice","version":"1"}}}`
		initReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/mcp", strings.NewReader(initBody))
		initReq.Header.Set("Authorization", "Bearer "+aliceTok.AccessToken)
		initReq.Header.Set("Content-Type", "application/json")
		initReq.Header.Set("Accept", "application/json, text/event-stream")
		initResp, err := http.DefaultClient.Do(initReq)
		if err != nil {
			t.Fatal(err)
		}
		_ = initResp.Body.Close()
		if initResp.StatusCode != http.StatusOK {
			t.Fatalf("alice initialize expected 200, got %d", initResp.StatusCode)
		}
		sessID := initResp.Header.Get("Mcp-Session-Id")
		if sessID == "" {
			t.Fatal("expected non-empty Mcp-Session-Id")
		}

		hijackReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
		hijackReq.Header.Set("Authorization", "Bearer "+bobTok.AccessToken)
		hijackReq.Header.Set("Mcp-Session-Id", sessID)
		hijackReq.Header.Set("Content-Type", "application/json")
		hijackReq.Header.Set("Accept", "application/json, text/event-stream")
		hijackResp, err := http.DefaultClient.Do(hijackReq)
		if err != nil {
			t.Fatal(err)
		}
		_ = hijackResp.Body.Close()
		if hijackResp.StatusCode != http.StatusForbidden {
			t.Fatalf("bob replaying alice session expected 403, got %d", hijackResp.StatusCode)
		}
	})

	t.Run("4_rfc7662_introspection_and_revocation", func(t *testing.T) {
		for _, authMethod := range []string{"client_secret_basic", "client_secret_post"} {
			t.Run(authMethod, func(t *testing.T) {
				cfgIntro := config.Default()
				cfgIntro.BaseURL = upstream.URL
				cfgIntro.APIKey = defaultUpKey
				cfgIntro.Wire = "systemone"
				cfgIntro.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
				cfgIntro.Auth.Issuer = realmIssuer
				cfgIntro.Auth.IntrospectionURL = introspectURL
				cfgIntro.Auth.IntrospectionClientID = "what-if-rs"
				cfgIntro.Auth.IntrospectionClientSecret = "what-if-rs-secret"
				cfgIntro.Auth.IntrospectionAuthMethod = authMethod
				cfgIntro.Auth.IntrospectionCacheTTL = config.Duration{Duration: 0}
				cfgIntro.Auth.Audience = []string{"what-if-mcp"}
				cfgIntro.Auth.RequiredScopes = []string{"decide:read"}

				introTS := httptest.NewServer(NewHTTPHandler(decide.NewService(cfgIntro)))
				t.Cleanup(introTS.Close)

				aliceTok := kcPasswordToken(t, tokenURL, "mcp-client", "mcp-client-secret", "alice", "alice-pass", "decide:read")
				sess := connectHTTPClient(t, introTS.URL+"/_/mcp", map[string]string{
					"Authorization": "Bearer " + aliceTok.AccessToken,
				})
				res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
					Name: "decide",
					Arguments: map[string]any{
						"model":     "fast",
						"state":     "introspection check",
						"questions": map[string]any{"ok": map[string]any{"type": "noul", "instructions": "Healthy?"}},
					},
				})
				if err != nil || res.IsError {
					t.Fatalf("%s CallTool(decide) failed: err=%v res=%s", authMethod, err, toolText(res))
				}

				if authMethod == "client_secret_basic" {
					// Close active MCP session before revoking session token and testing 401.
					_ = sess.Close()
					kcRevokeToken(t, revokeURL, "mcp-client", "mcp-client-secret", aliceTok.RefreshToken, "refresh_token")

					revReq, _ := http.NewRequest(http.MethodPost, introTS.URL+"/_/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":9,"method":"tools/list"}`))
					revReq.Header.Set("Authorization", "Bearer "+aliceTok.AccessToken)
					revReq.Header.Set("Content-Type", "application/json")
					revReq.Header.Set("Accept", "application/json, text/event-stream")
					revResp, err := http.DefaultClient.Do(revReq)
					if err != nil {
						t.Fatal(err)
					}
					_ = revResp.Body.Close()
					if revResp.StatusCode != http.StatusUnauthorized {
						t.Fatalf("revoked token expected 401 via RFC 7662, got %d", revResp.StatusCode)
					}
				}
			})
		}
	})
}
