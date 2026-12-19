package mcpserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/decide"
)

func signTestEdDSA(t *testing.T, kid string, claims map[string]any, priv ed25519.PrivateKey) string {
	t.Helper()
	hdrJSON, err := json.Marshal(map[string]any{"alg": "EdDSA", "typ": "at+jwt", "kid": kid})
	if err != nil {
		t.Fatal(err)
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	input := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	sig := ed25519.Sign(priv, []byte(input))
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

type multiHeaderRT struct {
	headers map[string]string
	base    http.RoundTripper
}

func (m multiHeaderRT) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	for k, v := range m.headers {
		clone.Header.Set(k, v)
	}
	return m.base.RoundTrip(clone)
}

func connectHTTPClient(t *testing.T, endpoint string, headers map[string]string) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)

	client := mcp.NewClient(&mcp.Implementation{Name: "auth-e2e", Version: "1.0.0"}, nil)
	rt := mRT(headers)
	sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   endpoint,
		HTTPClient: &http.Client{Transport: rt},
	}, nil)
	if err != nil {
		t.Fatalf("Connect(%s): %v", endpoint, err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	return sess
}

func mRT(headers map[string]string) http.RoundTripper {
	return multiHeaderRT{headers: headers, base: http.DefaultTransport}
}

func TestOAuthProtectedResourceMetadataAndCORS(t *testing.T) {
	cfg := config.Default()
	cfg.BaseURL = "http://127.0.0.1:7700"
	cfg.Auth.Issuer = "https://idp.example.com"
	cfg.Auth.RequiredScopes = []string{"decide:read"}

	ts := httptest.NewServer(NewHTTPHandler(decide.NewService(cfg)))
	t.Cleanup(ts.Close)

	for _, path := range []string{
		"/.well-known/oauth-protected-resource",
		"/.well-known/oauth-protected-resource/_/mcp",
	} {
		// OPTIONS CORS preflight must reach ProtectedResourceMetadataHandler.
		optReq, _ := http.NewRequest(http.MethodOptions, ts.URL+path, nil)
		optResp, err := http.DefaultClient.Do(optReq)
		if err != nil {
			t.Fatalf("OPTIONS %s: %v", path, err)
		}
		_ = optResp.Body.Close()
		if optResp.StatusCode != http.StatusNoContent {
			t.Fatalf("OPTIONS %s status = %d, want 204", path, optResp.StatusCode)
		}
		if optResp.Header.Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("OPTIONS %s missing CORS header", path)
		}

		// GET returns RFC 9728 JSON matching host-derived /_/mcp resource URL.
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		var prm struct {
			Resource             string   `json:"resource"`
			AuthorizationServers []string `json:"authorization_servers"`
			ScopesSupported      []string `json:"scopes_supported"`
		}
		err = json.NewDecoder(resp.Body).Decode(&prm)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s failed: status=%d err=%v", path, resp.StatusCode, err)
		}
		if prm.Resource != ts.URL+"/_/mcp" {
			t.Fatalf("GET %s resource = %q, want %q", path, prm.Resource, ts.URL+"/_/mcp")
		}
		if len(prm.AuthorizationServers) != 1 || prm.AuthorizationServers[0] != "https://idp.example.com" {
			t.Fatalf("GET %s auth servers = %v", path, prm.AuthorizationServers)
		}
	}

	// Unauthenticated /_/mcp challenge carries RFC 9728 resource_metadata + scope.
	unauth, err := http.Post(ts.URL+"/_/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST /_/mcp: %v", err)
	}
	_ = unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", unauth.StatusCode)
	}
	www := unauth.Header.Get("WWW-Authenticate")
	wantMeta := ts.URL + "/.well-known/oauth-protected-resource/_/mcp"
	if !strings.Contains(www, wantMeta) || !strings.Contains(www, `scope="decide:read"`) {
		t.Fatalf("unexpected WWW-Authenticate: %q", www)
	}
}

func TestHybridAuthStaticOAuthJWKSIntrospectionAndPassthrough(t *testing.T) {
	const staticToken = "static-gateway-token"
	const introSecret = "idp-introspection-secret"
	const defaultUpKey = "default-upstream-key"
	const crossUpKey = "cross-upstream-key"
	const callerKey = "caller-rh-key-secret"

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	var tsURL string
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/jwks":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []any{
					map[string]any{
						"kty": "OKP",
						"use": "sig",
						"alg": "EdDSA",
						"kid": "k-ed",
						"crv": "Ed25519",
						"x":   base64.RawURLEncoding.EncodeToString(pub),
					},
				},
			})
		case "/introspect":
			_ = r.ParseForm()
			switch r.PostForm.Get("token") {
			case "opaque-ok":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"active": true,
					"sub":    "opaque-user",
					"scope":  "decide:read",
					"iss":    "https://idp.example.com",
					"aud":    tsURL + "/_/mcp",
					"exp":    time.Now().Add(2 * time.Minute).Unix(),
				})
			case "opaque-no-scope":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"active": true,
					"sub":    "limited-user",
					"scope":  "other",
					"iss":    "https://idp.example.com",
					"aud":    tsURL + "/_/mcp",
					"exp":    time.Now().Add(2 * time.Minute).Unix(),
				})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"active": false})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(idp.Close)

	var mu sync.Mutex
	var defaultAuths []string
	var crossAuths []string

	defaultUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defaultAuths = append(defaultAuths, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"clef-flash","caps":{"decision":true}}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/rerank":
			_, _ = w.Write([]byte(`{"model":"qwen3-reranker-4b","results":[{"index":0,"relevance_score":0.95}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/systemone":
			var body struct {
				State any `json:"state"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			raw, _ := json.Marshal(body.State)
			if strings.Contains(string(raw), "echo-secret") {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(`{"error":{"message":"upstream saw ` + callerKey + `"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"model":"clef-flash","answers":{"ok":{"type":"noul","noul":0.91}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(defaultUpstream.Close)

	crossUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		crossAuths = append(crossAuths, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"cross-model","answers":{"ok":{"type":"noul","noul":0.88}}}`))
	}))
	t.Cleanup(crossUpstream.Close)

	cfg := config.Default()
	cfg.BaseURL = defaultUpstream.URL
	cfg.APIKey = defaultUpKey
	cfg.Wire = "systemone"
	cfg.ServerToken = staticToken
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	cfg.Tiers["accurate"] = config.TierConfig{Model: "cross-model", BaseURL: crossUpstream.URL, APIKey: crossUpKey}

	cfg.Auth.Issuer = "https://idp.example.com"
	cfg.Auth.JWKSURI = idp.URL + "/jwks"
	cfg.Auth.IntrospectionURL = idp.URL + "/introspect"
	cfg.Auth.IntrospectionClientID = "rs"
	cfg.Auth.IntrospectionClientSecret = introSecret
	cfg.Auth.RequiredScopes = []string{"decide:read"}
	cfg.Auth.Passthrough = true

	ts := httptest.NewServer(NewHTTPHandler(decide.NewService(cfg)))
	t.Cleanup(ts.Close)
	tsURL = ts.URL

	// 1. /healthz never leaks secrets or config topology.
	healthResp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	var hb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, rerr := healthResp.Body.Read(buf)
		if n > 0 {
			hb.Write(buf[:n])
		}
		if rerr != nil {
			break
		}
	}
	_ = healthResp.Body.Close()
	hs := hb.String()
	var healthBody map[string]any
	if err := json.Unmarshal([]byte(hs), &healthBody); err != nil {
		t.Fatalf("decode /healthz JSON: %v (body: %s)", err, hs)
	}
	if healthBody["status"] != "ok" {
		t.Fatalf("expected /healthz status ok, got %v", healthBody["status"])
	}
	if _, ok := healthBody["version"]; !ok {
		t.Fatalf("expected version key in /healthz: %s", hs)
	}
	if _, ok := healthBody["commit"]; !ok {
		t.Fatalf("expected commit key in /healthz: %s", hs)
	}
	if _, ok := healthBody["config"]; ok {
		t.Fatalf("expected config key absent from /healthz: %s", hs)
	}
	for _, forbidden := range []string{
		staticToken,
		introSecret,
		defaultUpKey,
		`"introspection_secret_set"`,
		`"server_token_set"`,
		`"base_url"`,
		`"media_roots"`,
		`"pack_dirs"`,
		ts.URL,
		cfg.Auth.Issuer,
		idp.URL,
		defaultUpstream.URL,
		crossUpstream.URL,
	} {
		if strings.Contains(hs, forbidden) {
			t.Fatalf("/healthz leaked %q: %s", forbidden, hs)
		}
	}

	// 2. Insufficient scope opaque token returns 403.
	req403, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/mcp", strings.NewReader(`{}`))
	req403.Header.Set("Authorization", "Bearer opaque-no-scope")
	req403.Header.Set("Content-Type", "application/json")
	resp403, err := http.DefaultClient.Do(req403)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp403.Body.Close()
	if resp403.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for missing scope, got %d", resp403.StatusCode)
	}

	// 3. Static bearer + passthrough X-Upstream-API-Key exercises decide, what_if, rerank, list_deciders.
	sessStatic := connectHTTPClient(t, ts.URL+"/_/mcp", map[string]string{
		"Authorization":      "Bearer " + staticToken,
		"X-Upstream-API-Key": callerKey,
	})
	ctx := context.Background()
	for _, call := range []*mcp.CallToolParams{
		{Name: "list_deciders", Arguments: map[string]any{"include_upstream": true}},
		{Name: "decide", Arguments: map[string]any{"model": "fast", "state": "ok", "questions": map[string]any{"ok": map[string]any{"type": "noul", "instructions": "OK?"}}}},
		{Name: "what_if", Arguments: map[string]any{"model": "fast", "scenarios": map[string]any{"a": map[string]any{"state": "one"}, "b": map[string]any{"state": "two"}}, "questions": map[string]any{"ok": map[string]any{"type": "noul", "instructions": "OK?"}}}},
		{Name: "rerank", Arguments: map[string]any{"query": "q", "documents": []string{"doc1"}}},
	} {
		res, cerr := sessStatic.CallTool(ctx, call)
		if cerr != nil || res.IsError {
			t.Fatalf("static+passthrough CallTool(%s) failed: err=%v res=%s", call.Name, cerr, toolText(res))
		}
	}

	mu.Lock()
	for _, authHdr := range defaultAuths {
		if authHdr != "Bearer "+callerKey {
			mu.Unlock()
			t.Fatalf("expected passthrough key on default upstream, got %q", authHdr)
		}
	}
	mu.Unlock()

	// Cross-origin tier must NOT receive callerKey.
	resCross, err := sessStatic.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"model":     "accurate",
			"state":     "ok",
			"questions": map[string]any{"ok": map[string]any{"type": "noul", "instructions": "OK?"}},
		},
	})
	if err != nil || resCross.IsError {
		t.Fatalf("cross-origin decide failed: err=%v res=%s", err, toolText(resCross))
	}
	mu.Lock()
	if len(crossAuths) != 1 || crossAuths[0] != "Bearer "+crossUpKey {
		mu.Unlock()
		t.Fatalf("cross-origin auths = %v, want Bearer %s", crossAuths, crossUpKey)
	}
	mu.Unlock()

	// Upstream error echoing callerKey must be sanitized cleanly.
	errRes, err := sessStatic.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"model":     "fast",
			"state":     "echo-secret",
			"questions": map[string]any{"ok": map[string]any{"type": "noul", "instructions": "OK?"}},
		},
	})
	if err != nil || !errRes.IsError {
		t.Fatalf("expected tool error for echo-secret, got err=%v res=%+v", err, errRes)
	}
	if strings.Contains(toolText(errRes), callerKey) || !strings.Contains(toolText(errRes), "[REDACTED]") {
		t.Fatalf("caller key leaked in toolError: %s", toolText(errRes))
	}

	// 4. Opaque RFC 7662 token works cleanly.
	sessOpaque := connectHTTPClient(t, ts.URL+"/_/mcp", map[string]string{
		"Authorization": "Bearer opaque-ok",
	})
	if res, err := sessOpaque.CallTool(ctx, &mcp.CallToolParams{Name: "list_deciders", Arguments: map[string]any{"include_upstream": false}}); err != nil || res.IsError {
		t.Fatalf("opaque session call failed: err=%v res=%s", err, toolText(res))
	}

	// 5. JWT (JWKS) works AND isolates sessions by UserID (hijack attempt returns 403).
	userATok := signTestEdDSA(t, "k-ed", map[string]any{
		"iss":   "https://idp.example.com",
		"aud":   ts.URL + "/_/mcp",
		"sub":   "user-a",
		"scope": "decide:read",
		"exp":   time.Now().Add(2 * time.Minute).Unix(),
	}, priv)
	userBTok := signTestEdDSA(t, "k-ed", map[string]any{
		"iss":   "https://idp.example.com",
		"aud":   ts.URL + "/_/mcp",
		"sub":   "user-b",
		"scope": "decide:read",
		"exp":   time.Now().Add(2 * time.Minute).Unix(),
	}, priv)

	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"a","version":"1"}}}`
	initReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/mcp", strings.NewReader(initBody))
	initReq.Header.Set("Authorization", "Bearer "+userATok)
	initReq.Header.Set("Content-Type", "application/json")
	initReq.Header.Set("Accept", "application/json, text/event-stream")
	initResp, err := http.DefaultClient.Do(initReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = initResp.Body.Close()
	if initResp.StatusCode != http.StatusOK {
		t.Fatalf("JWT initialize status = %d", initResp.StatusCode)
	}
	sessID := initResp.Header.Get("Mcp-Session-Id")
	if sessID == "" {
		t.Fatal("expected non-empty Mcp-Session-Id")
	}

	hijackReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	hijackReq.Header.Set("Authorization", "Bearer "+userBTok)
	hijackReq.Header.Set("Mcp-Session-Id", sessID)
	hijackReq.Header.Set("Content-Type", "application/json")
	hijackReq.Header.Set("Accept", "application/json, text/event-stream")
	hijackResp, err := http.DefaultClient.Do(hijackReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = hijackResp.Body.Close()
	if hijackResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 session user mismatch for user B on user A session, got %d", hijackResp.StatusCode)
	}
}

func TestStandalonePassthroughModeCAndSessionIsolation(t *testing.T) {
	for _, customHeader := range []string{"", "X-Upstream-Key"} {
		name := "default_authorization"
		if customHeader != "" {
			name = "custom_header"
		}
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var seenAuth []string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				seenAuth = append(seenAuth, r.Header.Get("Authorization"))
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"model":"clef-flash","answers":{"ok":{"type":"noul","noul":0.95}}}`))
			}))
			t.Cleanup(upstream.Close)

			cfg := config.Default()
			cfg.BaseURL = upstream.URL
			cfg.Wire = "systemone"
			cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
			cfg.Auth.Passthrough = true
			cfg.Auth.PassthroughHeader = customHeader

			ts := httptest.NewServer(NewHTTPHandler(decide.NewService(cfg)))
			t.Cleanup(ts.Close)

			// Missing header returns 401.
			unauthResp, err := http.Post(ts.URL+"/_/mcp", "application/json", strings.NewReader(`{}`))
			if err != nil {
				t.Fatal(err)
			}
			_ = unauthResp.Body.Close()
			if unauthResp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("expected 401 when passthrough header missing, got %d", unauthResp.StatusCode)
			}

			hdrKey := "Authorization"
			hdrValA := "Bearer key-alpha"
			hdrValB := "Bearer key-beta"
			if customHeader != "" {
				hdrKey = customHeader
				hdrValA = "key-alpha"
				hdrValB = "key-beta"
			}

			sessA := connectHTTPClient(t, ts.URL+"/_/mcp", map[string]string{hdrKey: hdrValA})
			res, err := sessA.CallTool(context.Background(), &mcp.CallToolParams{
				Name:      "decide",
				Arguments: map[string]any{"model": "fast", "state": "s", "questions": map[string]any{"ok": map[string]any{"type": "noul", "instructions": "OK?"}}},
			})
			if err != nil || res.IsError {
				t.Fatalf("CallTool failed: err=%v res=%s", err, toolText(res))
			}

			mu.Lock()
			if len(seenAuth) != 1 || seenAuth[0] != "Bearer key-alpha" {
				mu.Unlock()
				t.Fatalf("expected Bearer key-alpha upstream, got %v", seenAuth)
			}
			mu.Unlock()

			// Verify session isolation across distinct caller keys.
			initReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"a","version":"1"}}}`))
			initReq.Header.Set(hdrKey, hdrValA)
			initReq.Header.Set("Content-Type", "application/json")
			initReq.Header.Set("Accept", "application/json, text/event-stream")
			initResp, err := http.DefaultClient.Do(initReq)
			if err != nil {
				t.Fatal(err)
			}
			_ = initResp.Body.Close()
			sid := initResp.Header.Get("Mcp-Session-Id")
			if sid == "" {
				t.Fatal("expected Mcp-Session-Id")
			}

			hijackReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
			hijackReq.Header.Set(hdrKey, hdrValB)
			hijackReq.Header.Set("Mcp-Session-Id", sid)
			hijackReq.Header.Set("Content-Type", "application/json")
			hijackReq.Header.Set("Accept", "application/json, text/event-stream")
			hijackResp, err := http.DefaultClient.Do(hijackReq)
			if err != nil {
				t.Fatal(err)
			}
			_ = hijackResp.Body.Close()
			if hijackResp.StatusCode != http.StatusForbidden {
				t.Fatalf("expected 403 session mismatch for second caller key, got %d", hijackResp.StatusCode)
			}
		})
	}
}
