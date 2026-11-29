package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/roundhouse-is/what-if/internal/config"
)

func b64url(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

func makeRSAJWK(kid, alg string, pub *rsa.PublicKey) map[string]any {
	eb := big.NewInt(int64(pub.E)).Bytes()
	return map[string]any{
		"kty": "RSA",
		"use": "sig",
		"alg": alg,
		"kid": kid,
		"n":   b64url(pub.N.Bytes()),
		"e":   b64url(eb),
	}
}

func padCoord(v *big.Int, size int) []byte {
	raw := v.Bytes()
	if len(raw) >= size {
		return raw
	}
	out := make([]byte, size)
	copy(out[size-len(raw):], raw)
	return out
}

func makeECJWK(kid, alg, crv string, size int, pub *ecdsa.PublicKey) map[string]any {
	return map[string]any{
		"kty": "EC",
		"use": "sig",
		"alg": alg,
		"kid": kid,
		"crv": crv,
		"x":   b64url(padCoord(pub.X, size)),
		"y":   b64url(padCoord(pub.Y, size)),
	}
}

func makeOKPJWK(kid string, pub ed25519.PublicKey) map[string]any {
	return map[string]any{
		"kty": "OKP",
		"use": "sig",
		"alg": "EdDSA",
		"kid": kid,
		"crv": "Ed25519",
		"x":   b64url(pub),
	}
}

func signJWS(t *testing.T, hdr map[string]any, claims map[string]any, alg string, priv any) string {
	t.Helper()
	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		t.Fatal(err)
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	signingInput := b64url(hdrJSON) + "." + b64url(claimsJSON)
	msg := []byte(signingInput)

	var sig []byte
	switch alg {
	case "none":
		sig = []byte("sig")
	case "HS256":
		mac := hmac.New(sha256.New, priv.([]byte))
		mac.Write(msg)
		sig = mac.Sum(nil)
	case "RS256", "RS384", "RS512":
		h := algHash(alg)
		sig, err = rsa.SignPKCS1v15(rand.Reader, priv.(*rsa.PrivateKey), h, hashDigest(h, msg))
	case "PS256", "PS384", "PS512":
		h := algHash(alg)
		sig, err = rsa.SignPSS(rand.Reader, priv.(*rsa.PrivateKey), h, hashDigest(h, msg), &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
	case "ES256":
		sig, err = signECDSARaw(priv.(*ecdsa.PrivateKey), crypto.SHA256, 32, msg)
	case "ES384":
		sig, err = signECDSARaw(priv.(*ecdsa.PrivateKey), crypto.SHA384, 48, msg)
	case "ES512":
		sig, err = signECDSARaw(priv.(*ecdsa.PrivateKey), crypto.SHA512, 66, msg)
	case "EdDSA":
		sig = ed25519.Sign(priv.(ed25519.PrivateKey), msg)
	default:
		t.Fatalf("unsupported test alg %q", alg)
	}
	if err != nil {
		t.Fatalf("sign %s: %v", alg, err)
	}
	return signingInput + "." + b64url(sig)
}

func algHash(alg string) crypto.Hash {
	switch {
	case strings.HasSuffix(alg, "256"):
		return crypto.SHA256
	case strings.HasSuffix(alg, "384"):
		return crypto.SHA384
	case strings.HasSuffix(alg, "512"):
		return crypto.SHA512
	default:
		return crypto.SHA256
	}
}

func signECDSARaw(priv *ecdsa.PrivateKey, h crypto.Hash, size int, msg []byte) ([]byte, error) {
	r, s, err := ecdsa.Sign(rand.Reader, priv, hashDigest(h, msg))
	if err != nil {
		return nil, err
	}
	out := make([]byte, 2*size)
	copy(out[size-len(r.Bytes()):size], r.Bytes())
	copy(out[2*size-len(s.Bytes()):], s.Bytes())
	return out, nil
}

func TestJWTAlgorithmsAndClaimsValidation(t *testing.T) {
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ec256Priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ec384Priv, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ec521Priv, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	jwksPayload := map[string]any{
		"keys": []any{
			map[string]any{"kty": "RSA", "use": "enc", "kid": "enc-ignored", "n": "AQAB", "e": "AQAB"},
			makeRSAJWK("rsa-rs256", "RS256", &rsaPriv.PublicKey),
			makeRSAJWK("rsa-ps256", "PS256", &rsaPriv.PublicKey),
			makeRSAJWK("rsa-any", "", &rsaPriv.PublicKey),
			makeECJWK("ec-256", "ES256", "P-256", 32, &ec256Priv.PublicKey),
			makeECJWK("ec-384", "ES384", "P-384", 48, &ec384Priv.PublicKey),
			makeECJWK("ec-521", "ES512", "P-521", 66, &ec521Priv.PublicKey),
			makeOKPJWK("ed-1", edPub),
		},
	}

	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(jwksPayload)
	}))
	defer jwksSrv.Close()

	cfg := config.Default().Auth
	cfg.Issuer = "https://idp.example.com"
	cfg.Resource = "https://mcp.example.com/_/mcp"
	cfg.JWKSURI = jwksSrv.URL
	cfg.ClockSkew = config.Duration{Duration: 30 * time.Second}

	v := NewVerifier(cfg, "", jwksSrv.Client())
	now := time.Now()
	validClaims := func() map[string]any {
		return map[string]any{
			"iss":   "https://idp.example.com",
			"aud":   "https://mcp.example.com/_/mcp",
			"sub":   "user-123",
			"scope": "decide:read decide:write",
			"exp":   now.Add(5 * time.Minute).Unix(),
		}
	}

	// Verify supported algorithms including at+jwt typ, scp array, and trailing-slash aud tolerance.
	goodCases := []struct {
		name   string
		kid    string
		alg    string
		typ    string
		priv   any
		claims map[string]any
	}{
		{"RS256", "rsa-rs256", "RS256", "JWT", rsaPriv, validClaims()},
		{"RS384", "rsa-any", "RS384", "JWT", rsaPriv, validClaims()},
		{"RS512", "rsa-any", "RS512", "JWT", rsaPriv, validClaims()},
		{"PS256", "rsa-ps256", "PS256", "at+jwt", rsaPriv, validClaims()},
		{"PS384", "rsa-any", "PS384", "at+jwt", rsaPriv, validClaims()},
		{"PS512", "rsa-any", "PS512", "at+jwt", rsaPriv, validClaims()},
		{"ES256", "ec-256", "ES256", "", ec256Priv, validClaims()},
		{"ES384", "ec-384", "ES384", "", ec384Priv, validClaims()},
		{"ES512", "ec-521", "ES512", "", ec521Priv, validClaims()},
		{"EdDSA", "ed-1", "EdDSA", "application/at+jwt", edPriv, validClaims()},
		{
			name: "trailing_slash_aud_and_scp_array",
			kid:  "rsa-rs256",
			alg:  "RS256",
			priv: rsaPriv,
			claims: map[string]any{
				"iss":       "https://idp.example.com",
				"aud":       []string{"https://other.example.com", "https://mcp.example.com/_/mcp/"},
				"client_id": "svc-client",
				"scp":       []string{"decide:read", "rerank"},
				"exp":       now.Add(-10 * time.Second).Unix(), // within 30s clock skew
			},
		},
	}

	for _, tc := range goodCases {
		t.Run("accept_"+tc.name, func(t *testing.T) {
			hdr := map[string]any{"alg": tc.alg, "kid": tc.kid}
			if tc.typ != "" {
				hdr["typ"] = tc.typ
			}
			tok := signJWS(t, hdr, tc.claims, tc.alg, tc.priv)
			info, err := v.VerifyToken(context.Background(), tok, nil)
			if err != nil {
				t.Fatalf("VerifyToken(%s): %v", tc.name, err)
			}
			if info.UserID == "" {
				t.Fatalf("expected non-empty UserID for %s", tc.name)
			}
			if !slices.Contains(info.Scopes, "decide:read") {
				t.Fatalf("expected decide:read scope, got %v", info.Scopes)
			}
		})
	}

	// Negative / security cases.
	pubDER, _ := x509.MarshalPKIXPublicKey(&rsaPriv.PublicKey)
	badCases := []struct {
		name string
		tok  string
	}{
		{
			name: "alg_none",
			tok:  signJWS(t, map[string]any{"alg": "none", "kid": "rsa-any"}, validClaims(), "none", nil),
		},
		{
			name: "hs256_key_confusion",
			tok:  signJWS(t, map[string]any{"alg": "HS256", "kid": "rsa-any"}, validClaims(), "HS256", pubDER),
		},
		{
			name: "curve_alg_mismatch",
			tok:  signJWS(t, map[string]any{"alg": "ES256", "kid": "ec-384"}, validClaims(), "ES256", ec256Priv),
		},
		{
			name: "disallowed_typ",
			tok:  signJWS(t, map[string]any{"alg": "RS256", "kid": "rsa-rs256", "typ": "secevent+jwt"}, validClaims(), "RS256", rsaPriv),
		},
		{
			name: "tampered_signature",
			tok: func() string {
				tok := signJWS(t, map[string]any{"alg": "EdDSA", "kid": "ed-1"}, validClaims(), "EdDSA", edPriv)
				return tok[:len(tok)-4] + "AAAA"
			}(),
		},
		{
			name: "expired_beyond_skew",
			tok: func() string {
				c := validClaims()
				c["exp"] = now.Add(-2 * time.Minute).Unix()
				return signJWS(t, map[string]any{"alg": "RS256", "kid": "rsa-rs256"}, c, "RS256", rsaPriv)
			}(),
		},
		{
			name: "missing_exp",
			tok: func() string {
				c := validClaims()
				delete(c, "exp")
				return signJWS(t, map[string]any{"alg": "RS256", "kid": "rsa-rs256"}, c, "RS256", rsaPriv)
			}(),
		},
		{
			name: "future_nbf",
			tok: func() string {
				c := validClaims()
				c["nbf"] = now.Add(2 * time.Minute).Unix()
				return signJWS(t, map[string]any{"alg": "RS256", "kid": "rsa-rs256"}, c, "RS256", rsaPriv)
			}(),
		},
		{
			name: "wrong_iss",
			tok: func() string {
				c := validClaims()
				c["iss"] = "https://evil.example.com"
				return signJWS(t, map[string]any{"alg": "RS256", "kid": "rsa-rs256"}, c, "RS256", rsaPriv)
			}(),
		},
		{
			name: "wrong_aud",
			tok: func() string {
				c := validClaims()
				c["aud"] = "https://other.example.com/_/mcp"
				return signJWS(t, map[string]any{"alg": "RS256", "kid": "rsa-rs256"}, c, "RS256", rsaPriv)
			}(),
		},
	}

	for _, tc := range badCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			_, err := v.VerifyToken(context.Background(), tc.tok, nil)
			if !errors.Is(err, sdkauth.ErrInvalidToken) {
				t.Fatalf("expected ErrInvalidToken for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestJWKSKeyRotationAndCooldown(t *testing.T) {
	pub1, priv1, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub2, priv2, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	var rotated atomic.Bool
	var fetches atomic.Int32
	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetches.Add(1)
		keys := []any{makeOKPJWK("k1", pub1)}
		if rotated.Load() {
			keys = append(keys, makeOKPJWK("k2", pub2))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys})
	}))
	defer jwksSrv.Close()

	cfg := config.Default().Auth
	cfg.JWKSURI = jwksSrv.URL
	v := NewVerifier(cfg, "", jwksSrv.Client())

	claims := map[string]any{"sub": "u1", "exp": time.Now().Add(5 * time.Minute).Unix()}
	tok1 := signJWS(t, map[string]any{"alg": "EdDSA", "kid": "k1"}, claims, "EdDSA", priv1)
	if _, err := v.VerifyToken(context.Background(), tok1, nil); err != nil {
		t.Fatalf("tok1 failed: %v", err)
	}
	if fetches.Load() != 1 {
		t.Fatalf("expected 1 JWKS fetch, got %d", fetches.Load())
	}

	// Rotate on server and verify new kid triggers a single forced refresh.
	rotated.Store(true)
	tok2 := signJWS(t, map[string]any{"alg": "EdDSA", "kid": "k2"}, claims, "EdDSA", priv2)
	if _, err := v.VerifyToken(context.Background(), tok2, nil); err != nil {
		t.Fatalf("tok2 failed after rotation: %v", err)
	}
	if fetches.Load() != 2 {
		t.Fatalf("expected 2 JWKS fetches after rotation, got %d", fetches.Load())
	}

	// Repeated unknown kids inside cooldown must not hit JWKS again.
	for range 3 {
		unknownTok := signJWS(t, map[string]any{"alg": "EdDSA", "kid": "unknown"}, claims, "EdDSA", priv2)
		if _, err := v.VerifyToken(context.Background(), unknownTok, nil); !errors.Is(err, sdkauth.ErrInvalidToken) {
			t.Fatalf("expected ErrInvalidToken for unknown kid, got %v", err)
		}
	}
	if fetches.Load() != 2 {
		t.Fatalf("expected cooldown to suppress extra JWKS fetches, got %d", fetches.Load())
	}
}

func TestOIDCDiscoveryWithIssuerPath(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	var baseURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/tenants/t1/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":   baseURL + "/tenants/t1",
			"jwks_uri": baseURL + "/tenants/t1/jwks",
		})
	})
	mux.HandleFunc("/tenants/t1/jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{makeOKPJWK("t1-k1", pub)}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	baseURL = srv.URL

	cfg := config.Default().Auth
	cfg.Issuer = srv.URL + "/tenants/t1"
	v := NewVerifier(cfg, "", srv.Client())

	tok := signJWS(t, map[string]any{"alg": "EdDSA", "kid": "t1-k1"}, map[string]any{
		"iss": cfg.Issuer,
		"sub": "tenant-user",
		"exp": time.Now().Add(time.Minute).Unix(),
	}, "EdDSA", priv)

	info, err := v.VerifyToken(context.Background(), tok, nil)
	if err != nil {
		t.Fatalf("VerifyToken via discovery failed: %v", err)
	}
	if info.UserID != "tenant-user" {
		t.Fatalf("UserID = %q, want tenant-user", info.UserID)
	}
}

func TestRFC7662IntrospectionAndHybridDispatch(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	var introCalls atomic.Int32
	var force500 atomic.Bool
	var lastAuthHeader, lastClientID, lastClientSecret string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/jwks" {
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{makeOKPJWK("ed-1", pub)}})
			return
		}
		if r.URL.Path != "/introspect" {
			http.NotFound(w, r)
			return
		}
		introCalls.Add(1)
		if force500.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		lastAuthHeader = r.Header.Get("Authorization")
		_ = r.ParseForm()
		lastClientID = r.PostForm.Get("client_id")
		lastClientSecret = r.PostForm.Get("client_secret")

		switch r.PostForm.Get("token") {
		case "opaque-active":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"active": true,
				"sub":    "alice",
				"scope":  "decide:read",
				"iss":    "https://idp.example.com",
				"aud":    "https://mcp.example.com/_/mcp",
				"exp":    time.Now().Add(2 * time.Minute).Unix(),
			})
		case "opaque-no-iss":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"active": true,
				"sub":    "alice",
				"scope":  "decide:read",
				"aud":    "https://mcp.example.com/_/mcp",
				"exp":    time.Now().Add(2 * time.Minute).Unix(),
			})
		case "opaque-wrong-iss":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"active": true,
				"sub":    "alice",
				"scope":  "decide:read",
				"iss":    "https://wrong-idp.example.com",
				"aud":    "https://mcp.example.com/_/mcp",
				"exp":    time.Now().Add(2 * time.Minute).Unix(),
			})
		case "opaque-inactive":
			_ = json.NewEncoder(w).Encode(map[string]any{"active": false})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"active": false})
		}
	}))
	defer srv.Close()

	cfg := config.Default().Auth
	cfg.Issuer = "https://idp.example.com"
	cfg.Resource = "https://mcp.example.com/_/mcp"
	cfg.JWKSURI = srv.URL + "/jwks"
	cfg.IntrospectionURL = srv.URL + "/introspect"
	cfg.IntrospectionClientID = "cid"
	cfg.IntrospectionClientSecret = "csec"
	cfg.RequiredScopes = []string{"decide:read"}

	v := NewVerifier(cfg, "static-op-token", srv.Client())

	// Static token bypasses network checks and satisfies required scopes.
	staticInfo, err := v.VerifyToken(context.Background(), "static-op-token", nil)
	if err != nil || staticInfo.UserID != "static" || !slices.Contains(staticInfo.Scopes, "decide:read") {
		t.Fatalf("static token failed: (%+v, %v)", staticInfo, err)
	}

	// Bad JWS must fail without falling back to introspection.
	badJWT := signJWS(t, map[string]any{"alg": "EdDSA", "kid": "ed-1"}, map[string]any{
		"iss": cfg.Issuer, "aud": cfg.Resource, "exp": time.Now().Add(time.Minute).Unix(),
	}, "EdDSA", priv)
	if _, err := v.VerifyToken(context.Background(), badJWT, nil); !errors.Is(err, sdkauth.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for bad JWT, got %v", err)
	}
	if introCalls.Load() != 0 {
		t.Fatalf("bad JWS must not hit introspection, got %d calls", introCalls.Load())
	}

	// Opaque active token uses Basic auth and positive cache.
	opInfo, err := v.VerifyToken(context.Background(), "opaque-active", nil)
	if err != nil || opInfo.UserID != "alice" {
		t.Fatalf("opaque-active failed: (%+v, %v)", opInfo, err)
	}
	if !strings.HasPrefix(lastAuthHeader, "Basic ") {
		t.Fatalf("expected Basic auth on introspection, got %q", lastAuthHeader)
	}
	if _, err := v.VerifyToken(context.Background(), "opaque-active", nil); err != nil {
		t.Fatalf("cached opaque-active failed: %v", err)
	}
	if introCalls.Load() != 1 {
		t.Fatalf("expected positive introspection cache hit, got %d HTTP calls", introCalls.Load())
	}

	// Inactive token fails and is not cached; client_secret_post sends form params; cacheTTL=0 disables cache.
	cfg.IntrospectionAuthMethod = "client_secret_post"
	cfg.IntrospectionCacheTTL = config.Duration{Duration: 0}
	vPost := NewVerifier(cfg, "", srv.Client())
	if _, err := vPost.VerifyToken(context.Background(), "opaque-inactive", nil); !errors.Is(err, sdkauth.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for inactive token, got %v", err)
	}
	if _, err := vPost.VerifyToken(context.Background(), "opaque-wrong-iss", nil); !errors.Is(err, sdkauth.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for wrong introspection issuer, got %v", err)
	}
	if info, err := vPost.VerifyToken(context.Background(), "opaque-no-iss", nil); err != nil || info.UserID != "alice" {
		t.Fatalf("expected opaque-no-iss to pass RFC 7662 optional iss check, got (%+v, %v)", info, err)
	}
	if lastClientID != "cid" || lastClientSecret != "csec" {
		t.Fatalf("expected client_secret_post form credentials, got id=%q secret=%q", lastClientID, lastClientSecret)
	}
	beforeCalls := introCalls.Load()
	if _, err := vPost.VerifyToken(context.Background(), "opaque-active", nil); err != nil {
		t.Fatalf("vPost active #1 failed: %v", err)
	}
	if _, err := vPost.VerifyToken(context.Background(), "opaque-active", nil); err != nil {
		t.Fatalf("vPost active #2 failed: %v", err)
	}
	if introCalls.Load() != beforeCalls+2 {
		t.Fatalf("expected cacheTTL=0 to make 2 calls, got %d", introCalls.Load()-beforeCalls)
	}

	// HTTP 500 fails closed with non-ErrInvalidToken error.
	force500.Store(true)
	_, err = vPost.VerifyToken(context.Background(), "opaque-active", nil)
	if err == nil || errors.Is(err, sdkauth.ErrInvalidToken) {
		t.Fatalf("expected transient server error (not ErrInvalidToken) on HTTP 500, got %v", err)
	}
}

func TestProtectedResourceMetadataHelpers(t *testing.T) {
	cfg := config.AuthConfig{
		Issuer:         "https://idp.example.com",
		RequiredScopes: []string{"decide:read"},
	}
	prm := ProtectedResourceMetadata(cfg, "https://mcp.example.com/_/mcp")
	if prm.Resource != "https://mcp.example.com/_/mcp" {
		t.Fatalf("Resource = %q", prm.Resource)
	}
	if !slices.Equal(prm.AuthorizationServers, []string{"https://idp.example.com"}) {
		t.Fatalf("AuthorizationServers = %v", prm.AuthorizationServers)
	}
	if !slices.Equal(prm.ScopesSupported, []string{"decide:read"}) {
		t.Fatalf("ScopesSupported = %v", prm.ScopesSupported)
	}
	if got := ResourceMetadataURL("https://mcp.example.com/_/mcp"); got != "https://mcp.example.com/.well-known/oauth-protected-resource/_/mcp" {
		t.Fatalf("ResourceMetadataURL = %q", got)
	}
	if got := ResourceMetadataURL("https://mcp.example.com/"); got != "https://mcp.example.com/.well-known/oauth-protected-resource" {
		t.Fatalf("ResourceMetadataURL root = %q", got)
	}
}

// Verify compile-time conformance of Verifier.VerifyToken to sdkauth.TokenVerifier.
var _ sdkauth.TokenVerifier = (*Verifier)(nil).VerifyToken
