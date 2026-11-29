package auth

import (
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
)

const minForceRefreshInterval = 30 * time.Second

type jwtVerifyOptions struct {
	issuer                 string
	expectedAudiences      []string
	clockSkew              time.Duration
	allowMissingExpiration bool
}

type jwkEntry struct {
	kid string
	alg string
	pub any
}

type jwksCache struct {
	httpClient *http.Client
	ttl        time.Duration

	mu               sync.RWMutex
	keys             []jwkEntry
	fetchedAt        time.Time
	lastForceRefresh time.Time

	refreshMu sync.Mutex
}

func newJWKSCache(httpClient *http.Client, ttl time.Duration) *jwksCache {
	return &jwksCache{
		httpClient: httpClient,
		ttl:        ttl,
	}
}

func (c *jwksCache) verifyJWT(ctx context.Context, jwksURI, token string, opts jwtVerifyOptions) (*sdkauth.TokenInfo, error) {
	dot1 := strings.IndexByte(token, '.')
	dot2 := strings.LastIndexByte(token, '.')
	if dot1 <= 0 || dot2 <= dot1+1 || dot2 >= len(token)-1 {
		return nil, sdkauth.ErrInvalidToken
	}

	hdrBytes, err := base64.RawURLEncoding.DecodeString(token[:dot1])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid jwt header encoding", sdkauth.ErrInvalidToken)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return nil, fmt.Errorf("%w: invalid jwt header", sdkauth.ErrInvalidToken)
	}

	if !isAllowedJWTType(hdr.Typ) {
		return nil, fmt.Errorf("%w: unsupported jwt typ %q", sdkauth.ErrInvalidToken, hdr.Typ)
	}
	if !isAllowedAlg(hdr.Alg) {
		return nil, fmt.Errorf("%w: unsupported jwt alg %q", sdkauth.ErrInvalidToken, hdr.Alg)
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(token[dot1+1 : dot2])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid jwt payload encoding", sdkauth.ErrInvalidToken)
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(token[dot2+1:])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid jwt signature encoding", sdkauth.ErrInvalidToken)
	}

	keys, err := c.getKeys(ctx, jwksURI, hdr.Kid, hdr.Alg)
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("%w: no matching signing key", sdkauth.ErrInvalidToken)
	}

	signingInput := token[:dot2]
	verified := false
	for _, k := range keys {
		if verifyJWSSignature(k, hdr.Alg, signingInput, sigBytes) {
			verified = true
			break
		}
	}
	if !verified {
		return nil, fmt.Errorf("%w: invalid jwt signature", sdkauth.ErrInvalidToken)
	}

	return parseAndValidateClaims(payloadBytes, opts)
}

func (c *jwksCache) getKeys(ctx context.Context, jwksURI, kid, alg string) ([]jwkEntry, error) {
	now := time.Now()
	keys, fresh := c.cachedMatching(kid, alg, now)
	if fresh && len(keys) > 0 {
		return keys, nil
	}

	// Either cache expired/unpopulated or kid missing; fetch or force refresh if cooldown allows.
	if err := c.refresh(ctx, jwksURI, fresh); err != nil {
		return nil, err
	}
	keys, _ = c.cachedMatching(kid, alg, time.Now())
	return keys, nil
}

func (c *jwksCache) cachedMatching(kid, alg string, now time.Time) ([]jwkEntry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	fresh := c.ttl > 0 && !c.fetchedAt.IsZero() && now.Sub(c.fetchedAt) < c.ttl
	if len(c.keys) == 0 {
		return nil, fresh
	}
	var out []jwkEntry
	for _, k := range c.keys {
		if kid != "" && k.kid != kid {
			continue
		}
		if keyCompatibleWithAlg(k, alg) {
			out = append(out, k)
		}
	}
	return out, fresh
}

func (c *jwksCache) refresh(ctx context.Context, jwksURI string, forceMiss bool) error {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()

	now := time.Now()
	c.mu.RLock()
	fresh := c.ttl > 0 && !c.fetchedAt.IsZero() && now.Sub(c.fetchedAt) < c.ttl
	recentForce := !c.lastForceRefresh.IsZero() && now.Sub(c.lastForceRefresh) < minForceRefreshInterval
	c.mu.RUnlock()

	if fresh && (!forceMiss || recentForce) {
		return nil
	}

	raw, status, err := fetchBoundedJSON(ctx, c.httpClient, jwksURI)
	if err != nil {
		return fmt.Errorf("fetch jwks %s: %w", jwksURI, err)
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("fetch jwks %s: HTTP %d", jwksURI, status)
	}

	var doc struct {
		Keys []rawJWK `json:"keys"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("decode jwks %s: %w", jwksURI, err)
	}

	parsed := make([]jwkEntry, 0, len(doc.Keys))
	for _, rawKey := range doc.Keys {
		if entry, ok := parseJWK(rawKey); ok {
			parsed = append(parsed, entry)
		}
	}

	doneAt := time.Now()
	c.mu.Lock()
	c.keys = parsed
	c.fetchedAt = doneAt
	if forceMiss {
		c.lastForceRefresh = doneAt
	}
	c.mu.Unlock()
	return nil
}

type rawJWK struct {
	Kty    string   `json:"kty"`
	Use    string   `json:"use"`
	KeyOps []string `json:"key_ops"`
	Alg    string   `json:"alg"`
	Kid    string   `json:"kid"`
	Crv    string   `json:"crv"`
	N      string   `json:"n"`
	E      string   `json:"e"`
	X      string   `json:"x"`
	Y      string   `json:"y"`
}

func parseJWK(j rawJWK) (jwkEntry, bool) {
	if j.Use != "" && j.Use != "sig" {
		return jwkEntry{}, false
	}
	if len(j.KeyOps) > 0 && !slices.Contains(j.KeyOps, "verify") {
		return jwkEntry{}, false
	}

	switch j.Kty {
	case "RSA":
		nb, err := base64.RawURLEncoding.DecodeString(j.N)
		if err != nil || len(nb) == 0 {
			return jwkEntry{}, false
		}
		eb, err := base64.RawURLEncoding.DecodeString(j.E)
		if err != nil || len(eb) == 0 {
			return jwkEntry{}, false
		}
		n := new(big.Int).SetBytes(nb)
		if n.BitLen() < 2048 {
			return jwkEntry{}, false
		}
		eBig := new(big.Int).SetBytes(eb)
		if !eBig.IsInt64() {
			return jwkEntry{}, false
		}
		e := eBig.Int64()
		if e < 3 || e%2 == 0 || e > math.MaxInt32 {
			return jwkEntry{}, false
		}
		return jwkEntry{
			kid: j.Kid,
			alg: j.Alg,
			pub: &rsa.PublicKey{N: n, E: int(e)},
		}, true

	case "EC":
		var coordLen int
		var curve ecdh.Curve
		var ellCurve elliptic.Curve
		switch j.Crv {
		case "P-256":
			coordLen = 32
			curve = ecdh.P256()
			ellCurve = elliptic.P256()
		case "P-384":
			coordLen = 48
			curve = ecdh.P384()
			ellCurve = elliptic.P384()
		case "P-521":
			coordLen = 66
			curve = ecdh.P521()
			ellCurve = elliptic.P521()
		default:
			return jwkEntry{}, false
		}
		xb, err := base64.RawURLEncoding.DecodeString(j.X)
		if err != nil || len(xb) == 0 || len(xb) > coordLen {
			return jwkEntry{}, false
		}
		yb, err := base64.RawURLEncoding.DecodeString(j.Y)
		if err != nil || len(yb) == 0 || len(yb) > coordLen {
			return jwkEntry{}, false
		}
		uncompressed := make([]byte, 1+2*coordLen)
		uncompressed[0] = 0x04
		copy(uncompressed[1+coordLen-len(xb):1+coordLen], xb)
		copy(uncompressed[1+2*coordLen-len(yb):], yb)
		if _, err := curve.NewPublicKey(uncompressed); err != nil {
			return jwkEntry{}, false
		}
		return jwkEntry{
			kid: j.Kid,
			alg: j.Alg,
			pub: &ecdsa.PublicKey{
				Curve: ellCurve,
				X:     new(big.Int).SetBytes(xb),
				Y:     new(big.Int).SetBytes(yb),
			},
		}, true

	case "OKP":
		if j.Crv != "Ed25519" {
			return jwkEntry{}, false
		}
		xb, err := base64.RawURLEncoding.DecodeString(j.X)
		if err != nil || len(xb) != ed25519.PublicKeySize {
			return jwkEntry{}, false
		}
		return jwkEntry{
			kid: j.Kid,
			alg: j.Alg,
			pub: ed25519.PublicKey(xb),
		}, true

	default:
		return jwkEntry{}, false
	}
}

func isAllowedJWTType(typ string) bool {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "", "jwt", "at+jwt", "application/jwt", "application/at+jwt":
		return true
	default:
		return false
	}
}

func isAllowedAlg(alg string) bool {
	switch alg {
	case "RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512", "EdDSA":
		return true
	default:
		return false
	}
}

func keyCompatibleWithAlg(k jwkEntry, alg string) bool {
	if k.alg != "" && k.alg != alg {
		return false
	}
	switch alg {
	case "RS256", "RS384", "RS512", "PS256", "PS384", "PS512":
		_, ok := k.pub.(*rsa.PublicKey)
		return ok
	case "ES256":
		ec, ok := k.pub.(*ecdsa.PublicKey)
		return ok && ec.Curve == elliptic.P256()
	case "ES384":
		ec, ok := k.pub.(*ecdsa.PublicKey)
		return ok && ec.Curve == elliptic.P384()
	case "ES512":
		ec, ok := k.pub.(*ecdsa.PublicKey)
		return ok && ec.Curve == elliptic.P521()
	case "EdDSA":
		_, ok := k.pub.(ed25519.PublicKey)
		return ok
	default:
		return false
	}
}

func verifyJWSSignature(k jwkEntry, alg, signingInput string, sig []byte) bool {
	if !keyCompatibleWithAlg(k, alg) {
		return false
	}
	msg := []byte(signingInput)
	switch alg {
	case "RS256":
		return rsaVerifyPKCS1(k.pub.(*rsa.PublicKey), crypto.SHA256, msg, sig)
	case "RS384":
		return rsaVerifyPKCS1(k.pub.(*rsa.PublicKey), crypto.SHA384, msg, sig)
	case "RS512":
		return rsaVerifyPKCS1(k.pub.(*rsa.PublicKey), crypto.SHA512, msg, sig)
	case "PS256":
		return rsaVerifyPSS(k.pub.(*rsa.PublicKey), crypto.SHA256, msg, sig)
	case "PS384":
		return rsaVerifyPSS(k.pub.(*rsa.PublicKey), crypto.SHA384, msg, sig)
	case "PS512":
		return rsaVerifyPSS(k.pub.(*rsa.PublicKey), crypto.SHA512, msg, sig)
	case "ES256":
		return ecdsaVerifyRaw(k.pub.(*ecdsa.PublicKey), crypto.SHA256, 32, msg, sig)
	case "ES384":
		return ecdsaVerifyRaw(k.pub.(*ecdsa.PublicKey), crypto.SHA384, 48, msg, sig)
	case "ES512":
		return ecdsaVerifyRaw(k.pub.(*ecdsa.PublicKey), crypto.SHA512, 66, msg, sig)
	case "EdDSA":
		return ed25519.Verify(k.pub.(ed25519.PublicKey), msg, sig)
	default:
		return false
	}
}

func hashDigest(h crypto.Hash, msg []byte) []byte {
	switch h {
	case crypto.SHA256:
		sum := sha256.Sum256(msg)
		return sum[:]
	case crypto.SHA384:
		sum := sha512.Sum384(msg)
		return sum[:]
	case crypto.SHA512:
		sum := sha512.Sum512(msg)
		return sum[:]
	default:
		return nil
	}
}

func rsaVerifyPKCS1(pub *rsa.PublicKey, h crypto.Hash, msg, sig []byte) bool {
	return rsa.VerifyPKCS1v15(pub, h, hashDigest(h, msg), sig) == nil
}

func rsaVerifyPSS(pub *rsa.PublicKey, h crypto.Hash, msg, sig []byte) bool {
	return rsa.VerifyPSS(pub, h, hashDigest(h, msg), sig, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash}) == nil
}

func ecdsaVerifyRaw(pub *ecdsa.PublicKey, h crypto.Hash, coordSize int, msg, sig []byte) bool {
	if len(sig) != 2*coordSize {
		return false
	}
	r := new(big.Int).SetBytes(sig[:coordSize])
	s := new(big.Int).SetBytes(sig[coordSize:])
	if r.Sign() <= 0 || s.Sign() <= 0 {
		return false
	}
	return ecdsa.Verify(pub, hashDigest(h, msg), r, s)
}

func parseAndValidateClaims(payload []byte, opts jwtVerifyOptions) (*sdkauth.TokenInfo, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(payload, &raw); err != nil {
		return nil, fmt.Errorf("%w: invalid jwt claims", sdkauth.ErrInvalidToken)
	}

	now := time.Now()
	expTime, hasExp, err := parseNumericDate(raw["exp"])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid exp claim", sdkauth.ErrInvalidToken)
	}
	if !hasExp {
		if !opts.allowMissingExpiration {
			return nil, fmt.Errorf("%w: token missing expiration", sdkauth.ErrInvalidToken)
		}
	} else if expTime.Add(opts.clockSkew).Before(now) {
		return nil, fmt.Errorf("%w: token expired", sdkauth.ErrInvalidToken)
	}

	nbfTime, hasNbf, err := parseNumericDate(raw["nbf"])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid nbf claim", sdkauth.ErrInvalidToken)
	}
	if hasNbf && now.Add(opts.clockSkew).Before(nbfTime) {
		return nil, fmt.Errorf("%w: token not yet valid", sdkauth.ErrInvalidToken)
	}

	var iss string
	if v, ok := raw["iss"]; ok {
		if err := json.Unmarshal(v, &iss); err != nil {
			return nil, fmt.Errorf("%w: invalid iss claim", sdkauth.ErrInvalidToken)
		}
	}
	if opts.issuer != "" && iss != opts.issuer {
		return nil, fmt.Errorf("%w: invalid issuer", sdkauth.ErrInvalidToken)
	}

	audList, err := parseStringOrList(raw["aud"])
	if err != nil {
		return nil, fmt.Errorf("%w: invalid aud claim", sdkauth.ErrInvalidToken)
	}
	if !matchesAnyAudience(audList, opts.expectedAudiences) {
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

	scopes := extractScopes(raw["scope"], raw["scp"])

	return &sdkauth.TokenInfo{
		Scopes:     scopes,
		Expiration: expTime,
		UserID:     userID,
	}, nil
}

func parseNumericDate(raw json.RawMessage) (time.Time, bool, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return time.Time{}, false, nil
	}
	var sec float64
	if err := json.Unmarshal(raw, &sec); err != nil {
		return time.Time{}, false, err
	}
	if math.IsNaN(sec) || math.IsInf(sec, 0) {
		return time.Time{}, false, errors.New("non-finite timestamp")
	}
	whole := int64(math.Floor(sec))
	nsec := int64((sec - float64(whole)) * float64(time.Second))
	return time.Unix(whole, nsec), true, nil
}

func parseStringOrList(raw json.RawMessage) ([]string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	if trimmed[0] == '"' {
		var single string
		if err := json.Unmarshal(raw, &single); err != nil {
			return nil, err
		}
		if single == "" {
			return nil, nil
		}
		return []string{single}, nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func extractScopes(scopeRaw, scpRaw json.RawMessage) []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(s string) {
		if s == "" {
			return
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}

	if trimmed := strings.TrimSpace(string(scopeRaw)); trimmed != "" && trimmed != "null" {
		var s string
		if json.Unmarshal(scopeRaw, &s) == nil {
			for _, f := range strings.Fields(s) {
				add(f)
			}
		}
	}

	if scpList, err := parseStringOrList(scpRaw); err == nil {
		for _, item := range scpList {
			for _, f := range strings.Fields(item) {
				add(f)
			}
		}
	}
	return out
}
