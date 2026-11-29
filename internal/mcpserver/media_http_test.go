package mcpserver

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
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

func testPNGBytes() []byte {
	return []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13, 'I', 'H', 'D', 'R'}
}

func testWAVBytes() []byte {
	return []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x80>\x00\x00\x00}\x00\x00\x02\x00\x10\x00data\x00\x00\x00\x00")
}

func TestMediaUploadDisabledAndNonLoopbackGuard(t *testing.T) {
	cfg := config.Default()
	cfg.BaseURL = "http://127.0.0.1:7700"
	cfg.ServerToken = "tok"
	svc := decide.NewService(cfg)
	t.Cleanup(func() { _ = svc.Close() })

	ts := httptest.NewServer(NewHTTPHandler(svc))
	t.Cleanup(ts.Close)

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/media", bytes.NewReader(testPNGBytes()))
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 when enable_media_upload=false, got %d", resp.StatusCode)
	}

	// Non-loopback ServeHTTP with enable_media_upload and no HTTP auth must fail immediately.
	unsafeCfg := config.Default()
	unsafeCfg.BaseURL = "http://127.0.0.1:7700"
	unsafeCfg.EnableMediaUpload = true
	unsafeSvc := decide.NewService(unsafeCfg)
	t.Cleanup(func() { _ = unsafeSvc.Close() })
	if err := ServeHTTP(context.Background(), unsafeSvc, "0.0.0.0:0"); err == nil {
		t.Fatal("expected ServeHTTP to refuse unauthenticated uploads on non-loopback address")
	}
}

func TestHTTPMediaUploadMultipartDeleteQuotasAndMCPDecide(t *testing.T) {
	var mu sync.Mutex
	var lastImageURL string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Images []string `json:"images"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if len(body.Images) > 0 {
			mu.Lock()
			lastImageURL = body.Images[0]
			mu.Unlock()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "omni-1",
			"answers": map[string]any{
				"ok": map[string]any{"type": "noul", "noul": 0.95},
			},
			"usage": map[string]int64{"input_tokens": 5, "output_tokens": 1},
		})
	}))
	defer upstream.Close()

	cfg := config.Default()
	cfg.BaseURL = upstream.URL
	cfg.Tiers["fast"] = config.TierConfig{Model: "omni-1"}
	cfg.Tiers["omni"] = config.TierConfig{Model: "omni-1"}
	cfg.ServerToken = "media-tok"
	cfg.EnableMediaUpload = true
	cfg.MaxMediaBytes = 128
	cfg.MediaUploadMaxTotalBytes = 160
	cfg.MediaUploadMaxCount = 2

	svc := decide.NewService(cfg)
	t.Cleanup(func() { _ = svc.Close() })
	ts := httptest.NewServer(NewHTTPHandler(svc))
	t.Cleanup(ts.Close)

	authHdr := map[string]string{"Authorization": "Bearer media-tok"}

	// 1. Unauthenticated upload rejected.
	unauthReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/media", bytes.NewReader(testPNGBytes()))
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauth upload, got %d", unauthResp.StatusCode)
	}

	// 2. Empty, oversized, and unrecognized payloads map to 400, 413, 415.
	for _, tc := range []struct {
		name   string
		body   []byte
		status int
	}{
		{name: "empty", body: nil, status: http.StatusBadRequest},
		{name: "oversized", body: append(testPNGBytes(), make([]byte, 200)...), status: http.StatusRequestEntityTooLarge},
		{name: "non_media", body: []byte("hello plain text"), status: http.StatusUnsupportedMediaType},
	} {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/media", bytes.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer media-tok")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s POST error: %v", tc.name, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Fatalf("%s expected status %d, got %d", tc.name, tc.status, resp.StatusCode)
		}
	}

	// 3. Raw binary upload succeeds (201), and MCP decide resolves media://<id>.
	rawReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/media", bytes.NewReader(testPNGBytes()))
	rawReq.Header.Set("Authorization", "Bearer media-tok")
	rawResp, err := http.DefaultClient.Do(rawReq)
	if err != nil {
		t.Fatal(err)
	}
	rawBody, _ := io.ReadAll(rawResp.Body)
	_ = rawResp.Body.Close()
	if rawResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 raw upload, got %d: %s", rawResp.StatusCode, rawBody)
	}
	var rec struct {
		URI  string `json:"uri"`
		ID   string `json:"id"`
		Kind string `json:"kind"`
		MIME string `json:"mime"`
	}
	if err := json.Unmarshal(rawBody, &rec); err != nil || !strings.HasPrefix(rec.URI, "media://") {
		t.Fatalf("unexpected upload response: %s (%v)", rawBody, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sess := connectHTTPClient(t, ts.URL+"/_/mcp", authHdr)

	res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"state":     "screen",
			"media":     []string{rec.URI},
			"questions": map[string]any{"ok": map[string]any{"type": "noul", "instructions": "Clear?"}},
		},
	})
	if err != nil || res.IsError {
		t.Fatalf("MCP decide with media:// failed: err=%v body=%s", err, toolText(res))
	}
	mu.Lock()
	gotURL := lastImageURL
	mu.Unlock()
	if !strings.HasPrefix(gotURL, "data:image/png;base64,") {
		t.Fatalf("expected upstream image_url data URL, got %q", gotURL)
	}

	// 4. Multipart upload succeeds, then byte quota (160) rejects third large payload with 507, and count quota (2) returns 429.
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, err := mw.CreateFormFile("file", "clip.png")
	if err != nil {
		t.Fatal(err)
	}
	bigValid := append(testPNGBytes(), make([]byte, 100)...)
	_, _ = fw.Write(bigValid)
	_ = mw.Close()

	mpReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/media", &mpBuf)
	mpReq.Header.Set("Authorization", "Bearer media-tok")
	mpReq.Header.Set("Content-Type", mw.FormDataContentType())
	mpResp, err := http.DefaultClient.Do(mpReq)
	if err != nil {
		t.Fatal(err)
	}
	mpBody, _ := io.ReadAll(mpResp.Body)
	_ = mpResp.Body.Close()
	if mpResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 multipart upload, got %d: %s", mpResp.StatusCode, mpBody)
	}
	var rec2 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(mpBody, &rec2)

	// Third upload hits count quota (maxCount = 2 -> 429).
	overCountReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/media", bytes.NewReader(testPNGBytes()))
	overCountReq.Header.Set("Authorization", "Bearer media-tok")
	overCountResp, _ := http.DefaultClient.Do(overCountReq)
	_ = overCountResp.Body.Close()
	if overCountResp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 count quota, got %d", overCountResp.StatusCode)
	}

	// Delete rec.ID (16 bytes) -> leaves 116 bytes used (1 slot free), so adding 60 bytes hits total byte quota (176 > 160 -> 507).
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/_/media/"+rec.ID, nil)
	delReq.Header.Set("Authorization", "Bearer media-tok")
	delResp, _ := http.DefaultClient.Do(delReq)
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 delete, got %d", delResp.StatusCode)
	}

	overBytesReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/media", bytes.NewReader(append(testPNGBytes(), make([]byte, 44)...)))
	overBytesReq.Header.Set("Authorization", "Bearer media-tok")
	overBytesResp, _ := http.DefaultClient.Do(overBytesReq)
	_ = overBytesResp.Body.Close()
	if overBytesResp.StatusCode != http.StatusInsufficientStorage {
		t.Fatalf("expected 507 byte quota, got %d", overBytesResp.StatusCode)
	}

	// Deleted handle must fail on decide.
	resGone, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"media":     []string{rec.URI},
			"questions": map[string]any{"ok": map[string]any{"type": "noul", "instructions": "Clear?"}},
		},
	})
	if err != nil || !resGone.IsError {
		t.Fatalf("expected deleted media:// handle to fail tool call, got err=%v res=%+v", err, resGone)
	}
	_ = rec2
}

func TestHTTPMediaUploadOAuthTenantIsolation(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	jwksTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{
				{
					"kty": "OKP",
					"crv": "Ed25519",
					"kid": "k-ed",
					"alg": "EdDSA",
					"use": "sig",
					"x":   base64.RawURLEncoding.EncodeToString(pub),
				},
			},
		})
	}))
	defer jwksTS.Close()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "omni-1",
			"answers": map[string]any{
				"ok": map[string]any{"type": "noul", "noul": 0.90},
			},
		})
	}))
	defer upstream.Close()

	cfg := config.Default()
	cfg.BaseURL = upstream.URL
	cfg.Tiers["fast"] = config.TierConfig{Model: "omni-1"}
	cfg.Tiers["omni"] = config.TierConfig{Model: "omni-1"}
	cfg.EnableMediaUpload = true
	cfg.Auth.Issuer = "https://idp.example.com"
	cfg.Auth.JWKSURI = jwksTS.URL
	cfg.Auth.Audience = []string{"what-if-api"}
	cfg.Auth.RequiredScopes = []string{"decide:read"}

	svc := decide.NewService(cfg)
	t.Cleanup(func() { _ = svc.Close() })
	ts := httptest.NewServer(NewHTTPHandler(svc))
	t.Cleanup(ts.Close)

	now := time.Now().Unix()
	tokA := signTestEdDSA(t, "k-ed", map[string]any{
		"iss": "https://idp.example.com", "sub": "user-a", "aud": "what-if-api",
		"scope": "decide:read", "exp": now + 300,
	}, priv)
	tokB := signTestEdDSA(t, "k-ed", map[string]any{
		"iss": "https://idp.example.com", "sub": "user-b", "aud": "what-if-api",
		"scope": "decide:read", "exp": now + 300,
	}, priv)

	// User A uploads PNG.
	reqA, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/media", bytes.NewReader(testPNGBytes()))
	reqA.Header.Set("Authorization", "Bearer "+tokA)
	respA, err := http.DefaultClient.Do(reqA)
	if err != nil {
		t.Fatal(err)
	}
	bodyA, _ := io.ReadAll(respA.Body)
	_ = respA.Body.Close()
	if respA.StatusCode != http.StatusCreated {
		t.Fatalf("user-a upload failed: %d %s", respA.StatusCode, bodyA)
	}
	var recA struct {
		URI string `json:"uri"`
		ID  string `json:"id"`
	}
	_ = json.Unmarshal(bodyA, &recA)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// User A can evaluate with their upload; User B gets ErrUploadNotFound both over MCP and HTTP DELETE.
	sessA := connectHTTPClient(t, ts.URL+"/_/mcp", map[string]string{"Authorization": "Bearer " + tokA})
	resA, err := sessA.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"media":     []string{recA.URI},
			"questions": map[string]any{"ok": map[string]any{"type": "noul", "instructions": "Clear?"}},
		},
	})
	if err != nil || resA.IsError {
		t.Fatalf("user-a decide failed: err=%v res=%s", err, toolText(resA))
	}

	sessB := connectHTTPClient(t, ts.URL+"/_/mcp", map[string]string{"Authorization": "Bearer " + tokB})
	resB, err := sessB.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"media":     []string{recA.URI},
			"questions": map[string]any{"ok": map[string]any{"type": "noul", "instructions": "Clear?"}},
		},
	})
	if err != nil || !resB.IsError {
		t.Fatalf("user-b must not access user-a media:// handle: err=%v res=%+v", err, resB)
	}

	delBReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/_/media/"+recA.ID, nil)
	delBReq.Header.Set("Authorization", "Bearer "+tokB)
	delBResp, _ := http.DefaultClient.Do(delBReq)
	_ = delBResp.Body.Close()
	if delBResp.StatusCode != http.StatusNotFound {
		t.Fatalf("user-b DELETE expected 404, got %d", delBResp.StatusCode)
	}
}

func TestHTTPMediaUploadModalityRestriction(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "clef-flash",
			"answers": map[string]any{
				"ok": map[string]any{"type": "noul", "noul": 0.91},
			},
		})
	}))
	defer upstream.Close()

	cfg := config.Default()
	cfg.BaseURL = upstream.URL
	cfg.ServerToken = "tok"
	cfg.MediaRoots = []string{}
	cfg.EnableMediaUpload = true
	cfg.MediaModalities = []string{"image"}
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}

	svc := decide.NewService(cfg)
	t.Cleanup(func() { _ = svc.Close() })
	ts := httptest.NewServer(NewHTTPHandler(svc))
	t.Cleanup(ts.Close)

	// Disallowed modality upload returns 415 unsupported_media_type.
	wavReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/media", bytes.NewReader(testWAVBytes()))
	wavReq.Header.Set("Authorization", "Bearer tok")
	wavResp, err := http.DefaultClient.Do(wavReq)
	if err != nil {
		t.Fatal(err)
	}
	wavBody, _ := io.ReadAll(wavResp.Body)
	_ = wavResp.Body.Close()
	if wavResp.StatusCode != http.StatusUnsupportedMediaType || !strings.Contains(string(wavBody), "unsupported_media_type") {
		t.Fatalf("expected 415 unsupported_media_type for WAV, got %d: %s", wavResp.StatusCode, wavBody)
	}

	// Allowed modality upload succeeds and evaluates over /_/mcp when local roots are disabled.
	pngReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/_/media", bytes.NewReader(testPNGBytes()))
	pngReq.Header.Set("Authorization", "Bearer tok")
	pngResp, err := http.DefaultClient.Do(pngReq)
	if err != nil {
		t.Fatal(err)
	}
	pngBody, _ := io.ReadAll(pngResp.Body)
	_ = pngResp.Body.Close()
	if pngResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for PNG upload, got %d: %s", pngResp.StatusCode, pngBody)
	}
	var rec struct {
		URI string `json:"uri"`
	}
	_ = json.Unmarshal(pngBody, &rec)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sess := connectHTTPClient(t, ts.URL+"/_/mcp", map[string]string{"Authorization": "Bearer tok"})
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"media":     []string{rec.URI},
			"questions": map[string]any{"ok": map[string]any{"type": "noul", "instructions": "Clear image?"}},
		},
	})
	if err != nil || res.IsError {
		t.Fatalf("expected PNG upload decide to succeed without local roots: err=%v text=%s", err, toolText(res))
	}
}
