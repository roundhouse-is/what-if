package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
