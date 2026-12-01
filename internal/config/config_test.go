package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func clearWhatIfEnv(t *testing.T) {
	t.Helper()
	for _, env := range os.Environ() {
		k, _, _ := strings.Cut(env, "=")
		if strings.HasPrefix(k, "WHAT_IF_") || k == "XDG_CONFIG_HOME" {
			t.Setenv(k, "")
		}
	}
}

func TestLoadPrecedenceAndSecretRedaction(t *testing.T) {
	clearWhatIfEnv(t)

	dir := t.TempDir()
	keyFile := filepath.Join(dir, "api.key")
	if err := os.WriteFile(keyFile, []byte("secret-from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tomlPath := filepath.Join(dir, "config.toml")
	tomlData := `
base_url = "http://127.0.0.1:7700/"
api_key_file = "` + filepath.ToSlash(keyFile) + `"
wire = "systemone"
min_confidence = 0.65
lock_tiers = false
allow_models = ["clef-flash", "d1-omni-2b"]
server_token = "mcp-secret-token"

[tiers.fast]
model = "clef-flash"

[tiers.omni]
model = "clef-omni"
base_url = "http://127.0.0.1:8800"
min_confidence = 0.72
`
	if err := os.WriteFile(tomlPath, []byte(tomlData), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("WHAT_IF_MODEL_ACCURATE", "clef-27b")

	cfg, err := Load(tomlPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.BaseURL != "http://127.0.0.1:7700" {
		t.Fatalf("unexpected BaseURL: %q", cfg.BaseURL)
	}
	if cfg.APIKey != "secret-from-file" {
		t.Fatalf("unexpected APIKey: %q", cfg.APIKey)
	}
	if cfg.Tiers["accurate"].Model != "clef-27b" {
		t.Fatalf("expected accurate tier from env, got %+v", cfg.Tiers["accurate"])
	}

	raw, err := json.Marshal(cfg.Redacted())
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if strings.Contains(s, "secret-from-file") || strings.Contains(s, "mcp-secret-token") {
		t.Fatalf("Redacted() leaked secret: %s", s)
	}
}

func TestResolveTargetMatrix(t *testing.T) {
	accMin := 0.85
	cfg := Default()
	cfg.APIKey = "k"
	cfg.AllowModels = []string{"clef-flash", "d1-omni-2b"}
	cfg.Tiers["fast"] = TierConfig{Model: "triage-fast"}
	cfg.Tiers["accurate"] = TierConfig{Model: "clef-27b", MinConfidence: &accMin}
	cfg.Tiers["omni"] = TierConfig{Model: "clef-omni", BaseURL: "http://127.0.0.1:9000"}

	// Omitted + text -> fast
	got, err := cfg.ResolveTarget("", false)
	if err != nil || got.Model != "triage-fast" || got.Tier != "fast" {
		t.Fatalf("omitted text got (%+v, %v)", got, err)
	}

	// Omitted + audio/video -> omni
	got, err = cfg.ResolveTarget("", true)
	if err != nil || got.Model != "clef-omni" || got.Tier != "omni" || got.BaseURL != "http://127.0.0.1:9000" {
		t.Fatalf("omitted audio got (%+v, %v)", got, err)
	}

	// Explicit tier inherits min_confidence
	got, err = cfg.ResolveTarget("accurate", false)
	if err != nil || got.Model != "clef-27b" || got.MinConfidence != 0.85 {
		t.Fatalf("accurate got (%+v, %v)", got, err)
	}

	// Allowed raw model passes through
	got, err = cfg.ResolveTarget("d1-omni-2b", true)
	if err != nil || got.Model != "d1-omni-2b" || got.Tier != "" {
		t.Fatalf("allowed raw got (%+v, %v)", got, err)
	}

	// Disallowed raw model fails
	if _, err := cfg.ResolveTarget("gpt-4o", false); err == nil {
		t.Fatal("expected error for model outside allow_models")
	}

	// Locked tiers block even allowed raw model IDs
	cfg.LockTiers = true
	if _, err := cfg.ResolveTarget("clef-flash", false); err == nil {
		t.Fatal("expected error when lock_tiers=true and raw model given")
	}
	got, err = cfg.ResolveTarget("fast", false)
	if err != nil || got.Model != "triage-fast" {
		t.Fatalf("locked fast tier failed: (%+v, %v)", got, err)
	}
}

func TestResolveTargetFallbackAndMissing(t *testing.T) {
	cfg := Default()
	if _, err := cfg.ResolveTarget("", false); err == nil {
		t.Fatal("expected error when no fast model configured")
	}
	cfg.Tiers["fast"] = TierConfig{Model: "clef-flash"}
	got, err := cfg.ResolveTarget("omni", true)
	if err != nil || got.Model != "clef-flash" {
		t.Fatalf("expected omni fallback to fast, got (%+v, %v)", got, err)
	}
}

func TestAuthConfigLoadValidationAndRedaction(t *testing.T) {
	clearWhatIfEnv(t)

	dir := t.TempDir()
	srvTokFile := filepath.Join(dir, "server.tok")
	introSecretFile := filepath.Join(dir, "intro.secret")
	if err := os.WriteFile(srvTokFile, []byte("server-token-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(introSecretFile, []byte("intro-client-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tomlPath := filepath.Join(dir, "config.toml")
	tomlData := `
base_url = "http://127.0.0.1:7700"
server_token_file = "` + filepath.ToSlash(srvTokFile) + `"

[auth]
resource = "https://mcp.example.com/_/mcp"
issuer = "https://idp.example.com/oidc"
jwks_uri = "https://idp.example.com/oidc/jwks"
introspection_url = "https://idp.example.com/oidc/introspect"
introspection_client_id = "what-if-rs"
introspection_client_secret_file = "` + filepath.ToSlash(introSecretFile) + `"
introspection_auth_method = "CLIENT_SECRET_POST"
audience = ["api://what-if"]
required_scopes = ["decide:read", "decide:write"]
clock_skew = "45s"
jwks_cache_ttl = "10m"
introspection_cache_ttl = "0s"
allow_missing_expiration = true
passthrough = true
`
	if err := os.WriteFile(tomlPath, []byte(tomlData), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(tomlPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.ServerToken != "server-token-secret" {
		t.Fatalf("unexpected ServerToken: %q", cfg.ServerToken)
	}
	if cfg.Auth.IntrospectionClientSecret != "intro-client-secret" {
		t.Fatalf("unexpected IntrospectionClientSecret: %q", cfg.Auth.IntrospectionClientSecret)
	}
	if cfg.Auth.IntrospectionAuthMethod != "client_secret_post" {
		t.Fatalf("expected normalized introspection_auth_method, got %q", cfg.Auth.IntrospectionAuthMethod)
	}
	if cfg.Auth.ClockSkew.Duration != 45*time.Second || cfg.Auth.JWKSCacheTTL.Duration != 10*time.Minute || cfg.Auth.IntrospectionCacheTTL.Duration != 0 {
		t.Fatalf("unexpected durations: %+v", cfg.Auth)
	}
	if !cfg.Auth.OAuthEnabled() || !cfg.HTTPAuthEnabled() {
		t.Fatal("expected OAuthEnabled and HTTPAuthEnabled to be true")
	}
	if got := cfg.Auth.EffectivePassthroughHeader(true); got != "X-Upstream-API-Key" {
		t.Fatalf("EffectivePassthroughHeader(true) = %q, want X-Upstream-API-Key", got)
	}
	if got := cfg.Auth.EffectivePassthroughHeader(false); got != "Authorization" {
		t.Fatalf("EffectivePassthroughHeader(false) = %q, want Authorization", got)
	}

	t.Setenv("WHAT_IF_AUTH_PASSTHROUGH_HEADER", "X-Custom-Key")
	t.Setenv("WHAT_IF_AUTH_REQUIRED_SCOPES", "scope.a, scope.b")
	cfgEnv, err := Load(tomlPath)
	if err != nil {
		t.Fatalf("Load with env overrides failed: %v", err)
	}
	if cfgEnv.Auth.EffectivePassthroughHeader(true) != "X-Custom-Key" {
		t.Fatalf("expected X-Custom-Key override, got %q", cfgEnv.Auth.EffectivePassthroughHeader(true))
	}
	if len(cfgEnv.Auth.RequiredScopes) != 2 || cfgEnv.Auth.RequiredScopes[0] != "scope.a" || cfgEnv.Auth.RequiredScopes[1] != "scope.b" {
		t.Fatalf("unexpected RequiredScopes from env: %+v", cfgEnv.Auth.RequiredScopes)
	}

	raw, err := json.Marshal(cfg.Redacted())
	if err != nil {
		t.Fatal(err)
	}
	red := string(raw)
	if strings.Contains(red, "server-token-secret") || strings.Contains(red, "intro-client-secret") {
		t.Fatalf("Redacted() leaked secret: %s", red)
	}
	if !strings.Contains(red, `"introspection_secret_set":true`) {
		t.Fatalf("expected introspection_secret_set=true in Redacted(): %s", red)
	}

	sanitized := cfg.SanitizeErrorWith(errors.New("failed with intro-client-secret and caller-secret"), "caller-secret")
	if strings.Contains(sanitized, "intro-client-secret") || strings.Contains(sanitized, "caller-secret") {
		t.Fatalf("SanitizeErrorWith failed to redact: %s", sanitized)
	}
}

func TestAuthConfigValidationErrors(t *testing.T) {
	badCases := []struct {
		name string
		mod  func(*Config)
	}{
		{
			name: "auth_servers_without_verifier",
			mod: func(c *Config) {
				c.Auth.AuthorizationServers = []string{"https://auth.example.com"}
			},
		},
		{
			name: "invalid_issuer_scheme",
			mod: func(c *Config) {
				c.Auth.Issuer = "ftp://auth.example.com"
			},
		},
		{
			name: "invalid_introspection_method",
			mod: func(c *Config) {
				c.Auth.IntrospectionAuthMethod = "private_key_jwt"
			},
		},
		{
			name: "negative_clock_skew",
			mod: func(c *Config) {
				c.Auth.ClockSkew = Duration{Duration: -time.Second}
			},
		},
		{
			name: "negative_jwks_ttl",
			mod: func(c *Config) {
				c.Auth.JWKSCacheTTL = Duration{Duration: -time.Second}
			},
		},
		{
			name: "negative_introspection_ttl",
			mod: func(c *Config) {
				c.Auth.IntrospectionCacheTTL = Duration{Duration: -time.Second}
			},
		},
		{
			name: "whitespace_passthrough_header",
			mod: func(c *Config) {
				c.Auth.PassthroughHeader = "X Bad\r\nHeader"
			},
		},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			tc.mod(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("expected Validate() error for %s", tc.name)
			}
		})
	}
}

func TestDefaultConfigPath(t *testing.T) {
	clearWhatIfEnv(t)

	xdgDir := filepath.Join(t.TempDir(), "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdgDir)
	for _, goos := range []string{"linux", "windows"} {
		got := defaultConfigPathForOS(goos, func() (string, error) {
			return filepath.Join("ignored", "appdata"), nil
		}, func() (string, error) {
			return filepath.Join("ignored", "home"), nil
		})
		want := filepath.Join(xdgDir, "what-if", "config.toml")
		if got != want {
			t.Fatalf("XDG_CONFIG_HOME (%s) = %q, want %q", goos, got, want)
		}
	}

	t.Setenv("XDG_CONFIG_HOME", "")

	unixHome := filepath.Join("home", "alice")
	if got := defaultConfigPathForOS("linux", nil, func() (string, error) { return unixHome, nil }); got != filepath.Join(unixHome, ".config", "what-if", "config.toml") {
		t.Fatalf("linux default = %q", got)
	}

	appData := filepath.Join("Users", "alice", "AppData", "Roaming")
	if got := defaultConfigPathForOS("windows", func() (string, error) { return appData, nil }, func() (string, error) { return "ignored", nil }); got != filepath.Join(appData, "what-if", "config.toml") {
		t.Fatalf("windows AppData default = %q", got)
	}

	winHome := filepath.Join("Users", "alice")
	if got := defaultConfigPathForOS("windows", func() (string, error) { return "", errors.New("missing appdata") }, func() (string, error) { return winHome, nil }); got != filepath.Join(winHome, ".config", "what-if", "config.toml") {
		t.Fatalf("windows fallback = %q", got)
	}
}

func TestRemoteMediaAndUploadConfig(t *testing.T) {
	clearWhatIfEnv(t)

	cfg := Default()
	if cfg.AllowRemoteMedia || cfg.EnableMediaUpload {
		t.Fatalf("expected remote media and uploads to be disabled by default: %+v", cfg)
	}

	// allow_remote_media without allowlist must fail.
	badRemote := Default()
	badRemote.AllowRemoteMedia = true
	if err := badRemote.Validate(); err == nil {
		t.Fatal("expected error when allow_remote_media=true with empty remote_media_allow_hosts")
	}

	// Wildcard or malformed allowlist patterns must fail.
	for _, pat := range []string{"*", "*.", "https://cdn.example.com", "a.*.example.com", "cdn.example.com:8443"} {
		c := Default()
		c.AllowRemoteMedia = true
		c.RemoteMediaAllowHosts = []string{pat}
		if err := c.Validate(); err == nil {
			t.Fatalf("expected error for invalid host pattern %q", pat)
		}
	}

	// Upload total cap smaller than max_media_bytes must fail when enabled.
	badQuota := Default()
	badQuota.EnableMediaUpload = true
	badQuota.MediaUploadMaxTotalBytes = 1024
	if err := badQuota.Validate(); err == nil {
		t.Fatal("expected error when media_upload_max_total_bytes < max_media_bytes")
	}

	// Valid env overrides normalize cleanly and populate Redacted().
	t.Setenv("WHAT_IF_ALLOW_REMOTE_MEDIA", "true")
	t.Setenv("WHAT_IF_REMOTE_MEDIA_ALLOW_HOSTS", "ASSETS.EXAMPLE.COM., *.s3.amazonaws.com")
	t.Setenv("WHAT_IF_REMOTE_MEDIA_TIMEOUT", "22s")
	t.Setenv("WHAT_IF_ENABLE_MEDIA_UPLOAD", "true")
	t.Setenv("WHAT_IF_MEDIA_UPLOAD_TTL", "10m")
	t.Setenv("WHAT_IF_MEDIA_UPLOAD_MAX_TOTAL_BYTES", "67108864")
	t.Setenv("WHAT_IF_MEDIA_UPLOAD_MAX_COUNT", "64")

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	loaded, err := Load("")
	if err != nil {
		t.Fatalf("Load env failed: %v", err)
	}
	if !loaded.AllowRemoteMedia || !loaded.EnableMediaUpload {
		t.Fatalf("expected both flags enabled: %+v", loaded)
	}
	if len(loaded.RemoteMediaAllowHosts) != 2 || loaded.RemoteMediaAllowHosts[0] != "assets.example.com" || loaded.RemoteMediaAllowHosts[1] != "*.s3.amazonaws.com" {
		t.Fatalf("unexpected normalized hosts: %+v", loaded.RemoteMediaAllowHosts)
	}
	if loaded.RemoteMediaTimeout.Duration != 22*time.Second || loaded.MediaUploadTTL.Duration != 10*time.Minute {
		t.Fatalf("unexpected timeouts: %+v", loaded)
	}
	if loaded.MediaUploadMaxTotalBytes != 67108864 || loaded.MediaUploadMaxCount != 64 {
		t.Fatalf("unexpected upload quotas: %+v", loaded)
	}
	red := loaded.Redacted()
	if red["allow_remote_media"] != true || red["enable_media_upload"] != true || red["media_upload_ttl"] != "10m0s" {
		t.Fatalf("unexpected Redacted snapshot: %+v", red)
	}
}

func TestLimitEnvOverrides(t *testing.T) {
	clearWhatIfEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	t.Setenv("WHAT_IF_MAX_MEDIA_BYTES", "65536")
	t.Setenv("WHAT_IF_MAX_MEDIA_COUNT", "4")
	t.Setenv("WHAT_IF_MAX_ITEMS", "50")
	t.Setenv("WHAT_IF_MAX_PARALLEL", "2")

	loaded, err := Load("")
	if err != nil {
		t.Fatalf("Load env limits failed: %v", err)
	}
	if loaded.MaxMediaBytes != 65536 || loaded.MaxMediaCount != 4 || loaded.MaxItems != 50 || loaded.MaxParallel != 2 {
		t.Fatalf("unexpected limits: bytes=%d count=%d items=%d parallel=%d",
			loaded.MaxMediaBytes, loaded.MaxMediaCount, loaded.MaxItems, loaded.MaxParallel)
	}
	red := loaded.Redacted()
	if red["max_media_bytes"] != int64(65536) || red["max_media_count"] != 4 || red["max_items"] != 50 || red["max_parallel"] != 2 {
		t.Fatalf("unexpected Redacted limits: %+v", red)
	}

	for _, envName := range []string{
		"WHAT_IF_MAX_MEDIA_BYTES",
		"WHAT_IF_MAX_MEDIA_COUNT",
		"WHAT_IF_MAX_ITEMS",
		"WHAT_IF_MAX_PARALLEL",
	} {
		for _, badVal := range []string{"0", "-5", "nope"} {
			t.Run(envName+"_"+badVal, func(t *testing.T) {
				clearWhatIfEnv(t)
				t.Setenv("XDG_CONFIG_HOME", t.TempDir())
				t.Setenv(envName, badVal)
				if _, err := Load(""); err == nil {
					t.Fatalf("expected error for %s=%q", envName, badVal)
				}
			})
		}
	}

	// Cross-field validation applies when limits come via env vars too.
	clearWhatIfEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("WHAT_IF_ENABLE_MEDIA_UPLOAD", "true")
	t.Setenv("WHAT_IF_MAX_MEDIA_BYTES", "1048576")
	t.Setenv("WHAT_IF_MEDIA_UPLOAD_MAX_TOTAL_BYTES", "524288")
	if _, err := Load(""); err == nil {
		t.Fatal("expected error when env WHAT_IF_MEDIA_UPLOAD_MAX_TOTAL_BYTES < WHAT_IF_MAX_MEDIA_BYTES")
	}
}

func TestMediaModalitiesAndLocalOptOut(t *testing.T) {
	clearWhatIfEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	// 1. Default config enables all modalities and local root ".".
	def := Default()
	if err := def.Validate(); err != nil {
		t.Fatalf("Default Validate failed: %v", err)
	}
	if !def.LocalMediaEnabled() || !def.MediaEnabled() {
		t.Fatalf("expected default local and media enabled: local=%v media=%v", def.LocalMediaEnabled(), def.MediaEnabled())
	}
	if !slices.Equal(def.EffectiveMediaModalities(), []string{"image", "audio", "video", "file"}) {
		t.Fatalf("unexpected default modalities: %v", def.EffectiveMediaModalities())
	}
	if !slices.Equal(def.EffectiveMediaTransports(), []string{"local"}) {
		t.Fatalf("unexpected default transports: %v", def.EffectiveMediaTransports())
	}

	// 2. Explicit empty TOML arrays opt out cleanly (text-only + no local media roots).
	dir := t.TempDir()
	tomlPath := filepath.Join(dir, "config.toml")
	tomlData := `
base_url = "http://127.0.0.1:7700"
media_roots = []
media_modalities = []
enable_media_upload = true
`
	if err := os.WriteFile(tomlPath, []byte(tomlData), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(tomlPath)
	if err != nil {
		t.Fatalf("Load explicit empty arrays failed: %v", err)
	}
	if loaded.LocalMediaEnabled() || loaded.MediaEnabled() {
		t.Fatalf("expected local and media disabled: local=%v media=%v", loaded.LocalMediaEnabled(), loaded.MediaEnabled())
	}
	if loaded.MediaRoots == nil || len(loaded.MediaRoots) != 0 {
		t.Fatalf("expected non-nil empty MediaRoots, got %#v", loaded.MediaRoots)
	}
	if len(loaded.EffectiveMediaModalities()) != 0 || !slices.Equal(loaded.EffectiveMediaTransports(), []string{"upload"}) {
		t.Fatalf("unexpected effective mods/transports: mods=%v transports=%v", loaded.EffectiveMediaModalities(), loaded.EffectiveMediaTransports())
	}
	red := loaded.Redacted()
	if red["local_media_enabled"] != false {
		t.Fatalf("expected local_media_enabled=false in Redacted: %+v", red)
	}
	if mods, ok := red["media_modalities"].([]string); !ok || len(mods) != 0 {
		t.Fatalf("expected non-nil empty media_modalities in Redacted, got %#v", red["media_modalities"])
	}

	// 3. TOML "none" sentinel and subset normalization (dedupe + canonical order).
	subPath := filepath.Join(dir, "subset.toml")
	subData := `
base_url = "http://127.0.0.1:7700"
media_roots = ["none"]
media_modalities = ["video", "AUDIO", "video"]
allow_remote_media = true
remote_media_allow_hosts = ["cdn.example.com"]
`
	if err := os.WriteFile(subPath, []byte(subData), 0o600); err != nil {
		t.Fatal(err)
	}
	subCfg, err := Load(subPath)
	if err != nil {
		t.Fatalf("Load subset config failed: %v", err)
	}
	if subCfg.LocalMediaEnabled() || !subCfg.MediaEnabled() {
		t.Fatalf("expected local=false and media=true, got local=%v media=%v", subCfg.LocalMediaEnabled(), subCfg.MediaEnabled())
	}
	if !slices.Equal(subCfg.EffectiveMediaModalities(), []string{"audio", "video"}) {
		t.Fatalf("unexpected canonical modalities: %v", subCfg.EffectiveMediaModalities())
	}
	if !slices.Equal(subCfg.EffectiveMediaTransports(), []string{"remote"}) {
		t.Fatalf("unexpected transports: %v", subCfg.EffectiveMediaTransports())
	}

	// 4. Env overrides: none, subset, all, and blank no-op.
	t.Setenv("WHAT_IF_MEDIA_ROOTS", "none")
	t.Setenv("WHAT_IF_MEDIA_MODALITIES", "file, image")
	envCfg, err := Load("")
	if err != nil {
		t.Fatalf("Load env failed: %v", err)
	}
	if envCfg.LocalMediaEnabled() || !slices.Equal(envCfg.EffectiveMediaModalities(), []string{"image", "file"}) {
		t.Fatalf("unexpected env config: local=%v mods=%v", envCfg.LocalMediaEnabled(), envCfg.EffectiveMediaModalities())
	}
	t.Setenv("WHAT_IF_MEDIA_MODALITIES", "none")
	noneCfg, err := Load("")
	if err != nil || noneCfg.MediaEnabled() {
		t.Fatalf("expected WHAT_IF_MEDIA_MODALITIES=none to disable media: err=%v enabled=%v", err, noneCfg.MediaEnabled())
	}
	t.Setenv("WHAT_IF_MEDIA_MODALITIES", "all")
	allCfg, err := Load("")
	if err != nil || !slices.Equal(allCfg.EffectiveMediaModalities(), AllMediaModalities) {
		t.Fatalf("expected WHAT_IF_MEDIA_MODALITIES=all to restore defaults: err=%v mods=%v", err, allCfg.EffectiveMediaModalities())
	}

	// 5. Invalid configs and env values must error.
	clearWhatIfEnv(t)
	for _, badTOML := range []string{
		"media_roots = [\".\", \"none\"]\n",
		"media_roots = [\"  \"]\n",
		"media_modalities = [\"none\", \"image\"]\n",
		"media_modalities = [\"pdf\"]\n",
		"media_modalities = [\" \"]\n",
	} {
		p := filepath.Join(dir, "bad.toml")
		if err := os.WriteFile(p, []byte(badTOML), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err == nil {
			t.Fatalf("expected validation error for TOML:\n%s", badTOML)
		}
	}
	for _, badEnv := range []string{",", "unknown", "none,audio"} {
		t.Setenv("WHAT_IF_MEDIA_MODALITIES", badEnv)
		if _, err := Load(""); err == nil {
			t.Fatalf("expected error for WHAT_IF_MEDIA_MODALITIES=%q", badEnv)
		}
	}
}

func TestTierEscalationConfigValidationAndEnv(t *testing.T) {
	clearWhatIfEnv(t)

	dir := t.TempDir()
	tomlPath := filepath.Join(dir, "esc.toml")
	tomlData := `
base_url = "http://127.0.0.1:7700"

[tiers.fast]
model = "clef-flash"
escalate_to = "accurate"
escalate_min_margin = 0.15

[tiers.accurate]
model = "clef-27b"
`
	if err := os.WriteFile(tomlPath, []byte(tomlData), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(tomlPath)
	if err != nil {
		t.Fatalf("Load valid escalation config: %v", err)
	}
	target, err := cfg.ResolveTarget("fast", false)
	if err != nil {
		t.Fatalf("ResolveTarget(fast): %v", err)
	}
	if target.EscalateTo != "accurate" || target.EscalateMinMargin == nil || *target.EscalateMinMargin != 0.15 {
		t.Fatalf("unexpected resolved escalation target: %+v", target)
	}

	redTiers := cfg.Redacted()["tiers"].(map[string]any)
	fastView := redTiers["fast"].(map[string]any)
	if fastView["escalate_to"] != "accurate" || fastView["escalate_min_margin"] != 0.15 {
		t.Fatalf("unexpected Redacted tier escalation view: %+v", fastView)
	}

	// Env overrides for WHAT_IF_ESCALATE_TO and WHAT_IF_ESCALATE_MIN_MARGIN.
	t.Setenv("WHAT_IF_MODEL", "clef-flash")
	t.Setenv("WHAT_IF_MODEL_ACCURATE", "clef-27b")
	t.Setenv("WHAT_IF_ESCALATE_TO", "accurate")
	t.Setenv("WHAT_IF_ESCALATE_MIN_MARGIN", "0.22")
	envCfg, err := Load("")
	if err != nil {
		t.Fatalf("Load env escalation config: %v", err)
	}
	if envCfg.Tiers["fast"].EscalateTo != "accurate" || *envCfg.Tiers["fast"].EscalateMinMargin != 0.22 {
		t.Fatalf("unexpected env escalation config: %+v", envCfg.Tiers["fast"])
	}

	// Invalid graphs: self-reference, unknown tier, missing target model, cycle, bad margin.
	clearWhatIfEnv(t)
	badConfigs := []string{
		"[tiers.fast]\nmodel = \"f\"\nescalate_to = \"fast\"\n",
		"[tiers.fast]\nmodel = \"f\"\nescalate_to = \"huge\"\n",
		"[tiers.fast]\nmodel = \"f\"\nescalate_to = \"accurate\"\n",
		"[tiers.fast]\nmodel = \"f\"\nescalate_to = \"accurate\"\n[tiers.accurate]\nmodel = \"a\"\nescalate_to = \"fast\"\n",
		"[tiers.fast]\nmodel = \"f\"\nescalate_min_margin = 1.5\n",
	}
	for _, body := range badConfigs {
		p := filepath.Join(dir, "bad-esc.toml")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err == nil {
			t.Fatalf("expected validation error for:\n%s", body)
		}
	}
}

func TestCacheAndVCRConfigPrecedenceAndValidation(t *testing.T) {
	clearWhatIfEnv(t)

	dir := t.TempDir()
	cacheDir := filepath.Join(dir, "wire-cache")
	tomlPath := filepath.Join(dir, "cache.toml")
	tomlData := `
base_url = "http://127.0.0.1:7700"

[cache]
enabled = true
dir = "` + filepath.ToSlash(cacheDir) + `"
ttl = "12h"
max_bytes = 4096
`
	if err := os.WriteFile(tomlPath, []byte(tomlData), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(tomlPath)
	if err != nil {
		t.Fatalf("Load cache TOML: %v", err)
	}
	if !cfg.Cache.Enabled || cfg.Cache.TTL.Duration != 12*time.Hour || cfg.Cache.MaxBytes != 4096 || cfg.Cache.Dir != filepath.ToSlash(cacheDir) {
		t.Fatalf("unexpected CacheConfig from TOML: %+v", cfg.Cache)
	}
	red := cfg.Redacted()
	if red["vcr_mode"] != "off" {
		t.Fatalf("expected vcr_mode=off, got %v", red["vcr_mode"])
	}
	cacheView := red["cache"].(map[string]any)
	if cacheView["enabled"] != true || cacheView["dir_set"] != true || cacheView["max_bytes"] != int64(4096) {
		t.Fatalf("unexpected Redacted().cache: %+v", cacheView)
	}
	redRaw, _ := json.Marshal(red)
	if strings.Contains(string(redRaw), filepath.ToSlash(cacheDir)) {
		t.Fatalf("Redacted() should not expose literal cache directory path: %s", redRaw)
	}

	// Env overrides for cache and VCR record/replay.
	t.Setenv("WHAT_IF_CACHE_ENABLED", "false")
	t.Setenv("WHAT_IF_CACHE_TTL", "2h")
	t.Setenv("WHAT_IF_CACHE_MAX_BYTES", "8192")
	t.Setenv("WHAT_IF_RECORD", filepath.Join(dir, "cassette.jsonl"))
	envCfg, err := Load(tomlPath)
	if err != nil {
		t.Fatalf("Load cache env overrides: %v", err)
	}
	if envCfg.Cache.Enabled || envCfg.Cache.TTL.Duration != 2*time.Hour || envCfg.Cache.MaxBytes != 8192 {
		t.Fatalf("unexpected CacheConfig after env: %+v", envCfg.Cache)
	}
	if envCfg.Redacted()["vcr_mode"] != "record" {
		t.Fatalf("expected vcr_mode=record, got %v", envCfg.Redacted()["vcr_mode"])
	}

	// Conflict between WHAT_IF_RECORD and WHAT_IF_REPLAY must fail validation.
	t.Setenv("WHAT_IF_REPLAY", filepath.Join(dir, "other.jsonl"))
	if _, err := Load(tomlPath); err == nil {
		t.Fatal("expected error combining WHAT_IF_RECORD and WHAT_IF_REPLAY")
	}

	// Invalid cache TTL/max_bytes must error.
	clearWhatIfEnv(t)
	for _, mod := range []func(*Config){
		func(c *Config) { c.Cache.TTL = Duration{Duration: -1 * time.Second} },
		func(c *Config) { c.Cache.MaxBytes = -10 },
	} {
		c := Default()
		mod(&c)
		if err := c.Validate(); err == nil {
			t.Fatalf("expected validation error for cache config %+v", c.Cache)
		}
	}
}

func TestPackDirsAndLockPacksConfig(t *testing.T) {
	clearWhatIfEnv(t)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	defCfg := Default()
	wantDefaults := []string{
		filepath.Join(xdg, "what-if", "packs"),
		filepath.Join(".", ".what-if", "packs"),
	}
	if !slices.Equal(defCfg.EffectivePackDirs(), wantDefaults) {
		t.Fatalf("default EffectivePackDirs() = %v, want %v", defCfg.EffectivePackDirs(), wantDefaults)
	}

	dir := t.TempDir()
	emptyTOML := filepath.Join(dir, "empty-packs.toml")
	if err := os.WriteFile(emptyTOML, []byte("pack_dirs = []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	emptyCfg, err := Load(emptyTOML)
	if err != nil {
		t.Fatalf("Load empty pack_dirs: %v", err)
	}
	if emptyCfg.EffectivePackDirs() == nil || len(emptyCfg.EffectivePackDirs()) != 0 {
		t.Fatalf("expected empty non-nil PackDirs for pack_dirs = [], got %#v", emptyCfg.EffectivePackDirs())
	}

	noneTOML := filepath.Join(dir, "none-packs.toml")
	if err := os.WriteFile(noneTOML, []byte("pack_dirs = [\"none\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	noneCfg, err := Load(noneTOML)
	if err != nil {
		t.Fatalf("Load none pack_dirs: %v", err)
	}
	if len(noneCfg.EffectivePackDirs()) != 0 {
		t.Fatalf("expected 0 EffectivePackDirs for [\"none\"], got %v", noneCfg.EffectivePackDirs())
	}

	badCfg := Default()
	badCfg.PackDirs = []string{"none", filepath.Join(dir, "custom")}
	if err := badCfg.Validate(); err == nil {
		t.Fatal("expected error combining \"none\" with a directory in pack_dirs")
	}

	d1 := filepath.Join(dir, "d1")
	d2 := filepath.Join(dir, "d2")
	t.Setenv("WHAT_IF_PACK_DIRS", d1+string(filepath.ListSeparator)+d2)
	t.Setenv("WHAT_IF_LOCK_PACKS", "true")
	envCfg, err := Load(emptyTOML)
	if err != nil {
		t.Fatalf("Load env pack overrides: %v", err)
	}
	if !envCfg.LockPacks {
		t.Fatal("expected WHAT_IF_LOCK_PACKS=true to enable LockPacks")
	}
	if !slices.Equal(envCfg.EffectivePackDirs(), []string{d1, d2}) {
		t.Fatalf("env EffectivePackDirs() = %v, want [%s %s]", envCfg.EffectivePackDirs(), d1, d2)
	}
	red := envCfg.Redacted()
	if red["lock_packs"] != true {
		t.Fatalf("expected Redacted()[\"lock_packs\"]=true, got %v", red["lock_packs"])
	}

	t.Setenv("WHAT_IF_PACK_DIRS", "none")
	envNoneCfg, err := Load(emptyTOML)
	if err != nil {
		t.Fatalf("Load WHAT_IF_PACK_DIRS=none: %v", err)
	}
	if len(envNoneCfg.EffectivePackDirs()) != 0 {
		t.Fatalf("expected empty EffectivePackDirs for WHAT_IF_PACK_DIRS=none, got %v", envNoneCfg.EffectivePackDirs())
	}
}

func TestTelemetryConfigEnvValidationAndRedaction(t *testing.T) {
	clearWhatIfEnv(t)
	dir := t.TempDir()
	tomlPath := filepath.Join(dir, "telemetry.toml")
	if err := os.WriteFile(tomlPath, []byte(`
[telemetry]
metrics_enabled = true
metrics_public = false
otlp_endpoint = "https://user:secretpw@otel.example.com:4318/"
propagate_traceparent = true
`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(tomlPath)
	if err != nil {
		t.Fatalf("Load telemetry TOML: %v", err)
	}
	if !cfg.Telemetry.MetricsEnabled || cfg.Telemetry.MetricsPublic || !cfg.Telemetry.PropagateTraceparent {
		t.Fatalf("unexpected telemetry flags: %+v", cfg.Telemetry)
	}
	if cfg.Telemetry.OTLPEndpoint != "https://user:secretpw@otel.example.com:4318" {
		t.Fatalf("unexpected trimmed OTLPEndpoint: %q", cfg.Telemetry.OTLPEndpoint)
	}
	red := cfg.Redacted()["telemetry"].(map[string]any)
	if red["otlp_endpoint"] != "https://otel.example.com:4318" {
		t.Fatalf("expected credentials stripped in Redacted().telemetry: %+v", red)
	}
	san := cfg.SanitizeError(errors.New("push by user to https://user:secretpw@otel.example.com failed"))
	if strings.Contains(san, "secretpw") || !strings.Contains(san, "push by user") {
		t.Fatalf("SanitizeError should scrub OTLP password without over-redacting username prose: %q", san)
	}

	t.Setenv("WHAT_IF_METRICS_PUBLIC", "true")
	t.Setenv("WHAT_IF_PROPAGATE_TRACEPARENT", "false")
	t.Setenv("WHAT_IF_OTLP_ENDPOINT", "http://127.0.0.1:4318")
	envCfg, err := Load(tomlPath)
	if err != nil {
		t.Fatalf("Load telemetry env overrides: %v", err)
	}
	if !envCfg.Telemetry.MetricsPublic || envCfg.Telemetry.PropagateTraceparent || envCfg.Telemetry.OTLPEndpoint != "http://127.0.0.1:4318" {
		t.Fatalf("unexpected telemetry config after env overrides: %+v", envCfg.Telemetry)
	}

	bad := Default()
	bad.Telemetry.OTLPEndpoint = "ftp://collector:4318"
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for non-http/https otlp_endpoint")
	}
}

func TestAuditConfigEnvValidationAndRedaction(t *testing.T) {
	clearWhatIfEnv(t)
	dir := t.TempDir()
	auditPath := filepath.Join(dir, "audit.jsonl")
	tomlPath := filepath.Join(dir, "audit.toml")
	if err := os.WriteFile(tomlPath, []byte(`
[audit]
path = "`+filepath.ToSlash(auditPath)+`"
max_bytes = 2048
include_text = true
`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(tomlPath)
	if err != nil {
		t.Fatalf("Load audit TOML: %v", err)
	}
	if cfg.Audit.Path != filepath.ToSlash(auditPath) || cfg.Audit.MaxBytes != 2048 || !cfg.Audit.IncludeText {
		t.Fatalf("unexpected AuditConfig from TOML: %+v", cfg.Audit)
	}
	red := cfg.Redacted()["audit"].(map[string]any)
	if red["enabled"] != true || red["dest"] != "file" || red["include_text"] != true || red["max_bytes"] != int64(2048) {
		t.Fatalf("unexpected Redacted().audit: %+v", red)
	}
	redRaw, _ := json.Marshal(red)
	if strings.Contains(string(redRaw), filepath.ToSlash(auditPath)) {
		t.Fatalf("Redacted() leaked literal audit file path: %s", redRaw)
	}

	t.Setenv("WHAT_IF_AUDIT_PATH", "stderr")
	t.Setenv("WHAT_IF_AUDIT_MAX_BYTES", "4096")
	t.Setenv("WHAT_IF_AUDIT_INCLUDE_TEXT", "false")
	envCfg, err := Load(tomlPath)
	if err != nil {
		t.Fatalf("Load audit env overrides: %v", err)
	}
	if envCfg.Audit.Path != "stderr" || envCfg.Audit.MaxBytes != 4096 || envCfg.Audit.IncludeText {
		t.Fatalf("unexpected AuditConfig after env overrides: %+v", envCfg.Audit)
	}
	if envCfg.Redacted()["audit"].(map[string]any)["dest"] != "stderr" {
		t.Fatalf("expected dest=stderr, got %+v", envCfg.Redacted()["audit"])
	}

	defCfg := Default()
	if err := defCfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if defCfg.Audit.MaxBytes != DefaultAuditMaxBytes {
		t.Fatalf("expected default audit max_bytes=%d, got %d", DefaultAuditMaxBytes, defCfg.Audit.MaxBytes)
	}
	if defCfg.Redacted()["audit"].(map[string]any)["dest"] != "off" {
		t.Fatalf("expected default audit dest=off, got %+v", defCfg.Redacted()["audit"])
	}

	bad := Default()
	bad.Audit.MaxBytes = -1
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for negative audit.max_bytes")
	}
}

func TestQuorumConfigValidationAndResolution(t *testing.T) {
	clearWhatIfEnv(t)
	dir := t.TempDir()
	tomlPath := filepath.Join(dir, "quorum.toml")
	if err := os.WriteFile(tomlPath, []byte(`
base_url = "https://primary.example.com"
api_key = "primary-secret"
lock_tiers = true
allow_models = ["judge-special"]

[tiers.fast]
model = "clef-flash"
min_confidence = 0.70

[tiers.accurate]
model = "clef-27b"
base_url = "https://acc.example.com"
api_key = "acc-secret"
min_confidence = 0.80

[quorums.deploy_gate]
members = ["fast", "accurate", "judge-special"]
min_agreement = "majority"
max_jsd = 0.20
require_calibrated = true

[quorums.default_gate]
members = ["fast", "accurate"]
`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(tomlPath)
	if err != nil {
		t.Fatalf("Load quorum config: %v", err)
	}
	if !slices.Equal(cfg.ConfiguredQuorumTargets(), []string{"quorum:default_gate", "quorum:deploy_gate"}) {
		t.Fatalf("unexpected ConfiguredQuorumTargets: %v", cfg.ConfiguredQuorumTargets())
	}

	def := cfg.Quorums["default_gate"]
	if def.MinAgreement != "unanimous" || def.EffectiveMaxJSD() != DefaultQuorumMaxJSD || !def.EffectiveRequireCalibrated() {
		t.Fatalf("unexpected quorum defaults: %+v", def)
	}

	name, qc, ok, err := cfg.ParseQuorumTarget("quorum:deploy_gate")
	if err != nil || !ok || name != "deploy_gate" || len(qc.Members) != 3 {
		t.Fatalf("ParseQuorumTarget failed: name=%q ok=%t err=%v qc=%+v", name, ok, err, qc)
	}
	if _, _, _, err := cfg.ParseQuorumTarget("quorum:missing"); err == nil {
		t.Fatal("expected error for unknown quorum target")
	}
	if _, err := cfg.ResolveTarget("quorum:deploy_gate", false); err == nil {
		t.Fatal("expected ResolveTarget to reject quorum targets directly")
	}

	mAcc, err := cfg.ResolveQuorumMember("accurate")
	if err != nil || mAcc.Model != "clef-27b" || mAcc.Tier != "accurate" || mAcc.BaseURL != "https://acc.example.com" {
		t.Fatalf("unexpected ResolveQuorumMember accurate: %+v err=%v", mAcc, err)
	}
	mRaw, err := cfg.ResolveQuorumMember("judge-special")
	if err != nil || mRaw.Model != "judge-special" || mRaw.Tier != "" || mRaw.BaseURL != "https://primary.example.com" {
		t.Fatalf("unexpected ResolveQuorumMember allowlisted raw model: %+v err=%v", mRaw, err)
	}

	rawRed, _ := json.Marshal(cfg.Redacted())
	if strings.Contains(string(rawRed), "primary-secret") || strings.Contains(string(rawRed), "acc-secret") {
		t.Fatalf("Redacted() leaked secrets: %s", rawRed)
	}
	if !strings.Contains(string(rawRed), `"deploy_gate"`) || !strings.Contains(string(rawRed), `"require_calibrated":true`) {
		t.Fatalf("expected quorums in Redacted(), got %s", rawRed)
	}

	makeBase := func() Config {
		c := Default()
		c.Tiers["fast"] = TierConfig{Model: "m1"}
		c.Tiers["accurate"] = TierConfig{Model: "m2"}
		return c
	}

	invalidCases := map[string]func(*Config){
		"bad_name": func(c *Config) {
			c.Quorums["Bad Name"] = QuorumConfig{Members: []string{"fast", "accurate"}}
		},
		"too_few_members": func(c *Config) {
			c.Quorums["q"] = QuorumConfig{Members: []string{"fast"}}
		},
		"too_many_members": func(c *Config) {
			c.Quorums["q"] = QuorumConfig{Members: []string{"m1", "m2", "m3", "m4", "m5", "m6"}}
		},
		"duplicate_member": func(c *Config) {
			c.Quorums["q"] = QuorumConfig{Members: []string{"fast", "fast"}}
		},
		"nested_quorum": func(c *Config) {
			c.Quorums["a"] = QuorumConfig{Members: []string{"fast", "accurate"}}
			c.Quorums["b"] = QuorumConfig{Members: []string{"fast", "quorum:a"}}
		},
		"unconfigured_tier": func(c *Config) {
			c.Quorums["q"] = QuorumConfig{Members: []string{"fast", "omni"}}
		},
		"locked_raw_member": func(c *Config) {
			c.LockTiers = true
			c.Quorums["q"] = QuorumConfig{Members: []string{"fast", "raw-id"}}
		},
		"allowlist_mismatch": func(c *Config) {
			c.AllowModels = []string{"other-id"}
			c.Quorums["q"] = QuorumConfig{Members: []string{"fast", "raw-id"}}
		},
		"bad_agreement": func(c *Config) {
			c.Quorums["q"] = QuorumConfig{Members: []string{"fast", "accurate"}, MinAgreement: "plurality"}
		},
		"jsd_out_of_range": func(c *Config) {
			v := 1.2
			c.Quorums["q"] = QuorumConfig{Members: []string{"fast", "accurate"}, MaxJSD: &v}
		},
	}
	for tcName, mutate := range invalidCases {
		t.Run(tcName, func(t *testing.T) {
			c := makeBase()
			mutate(&c)
			if err := c.Validate(); err == nil {
				t.Fatalf("expected validation error for %s", tcName)
			}
		})
	}
}
