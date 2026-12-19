package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAuthTrustProxyHeaders(t *testing.T) {
	t.Run("default is false and redacted includes field", func(t *testing.T) {
		cfg := Default()
		if cfg.Auth.TrustProxyHeaders {
			t.Fatalf("Default().Auth.TrustProxyHeaders = true, want false")
		}
		redacted := cfg.Redacted()
		authMap, ok := redacted["auth"].(map[string]any)
		if !ok {
			t.Fatalf("Redacted()[auth] type = %T, want map[string]any", redacted["auth"])
		}
		val, exists := authMap["trust_proxy_headers"]
		if !exists {
			t.Fatalf("Redacted()[auth] missing trust_proxy_headers key")
		}
		if b, ok := val.(bool); !ok || b {
			t.Fatalf("Redacted()[auth][trust_proxy_headers] = %#v, want false", val)
		}
	})

	t.Run("TOML trust_proxy_headers = true", func(t *testing.T) {
		t.Setenv("WHAT_IF_AUTH_TRUST_PROXY_HEADERS", "")
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.toml")
		content := "[auth]\ntrust_proxy_headers = true\n"
		if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		cfg, err := Load(cfgPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !cfg.Auth.TrustProxyHeaders {
			t.Fatalf("Auth.TrustProxyHeaders = false, want true")
		}
		authMap := cfg.Redacted()["auth"].(map[string]any)
		if authMap["trust_proxy_headers"] != true {
			t.Fatalf("Redacted()[auth][trust_proxy_headers] = %#v, want true", authMap["trust_proxy_headers"])
		}
	})

	t.Run("env WHAT_IF_AUTH_TRUST_PROXY_HEADERS overrides default and TOML", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.toml")
		if err := os.WriteFile(cfgPath, []byte("[auth]\ntrust_proxy_headers = false\n"), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		t.Setenv("WHAT_IF_AUTH_TRUST_PROXY_HEADERS", "true")
		cfg, err := Load(cfgPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !cfg.Auth.TrustProxyHeaders {
			t.Fatalf("Auth.TrustProxyHeaders = false, want true")
		}
	})

	t.Run("invalid env fails", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.toml")
		if err := os.WriteFile(cfgPath, []byte(""), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		t.Setenv("WHAT_IF_AUTH_TRUST_PROXY_HEADERS", "notabool")
		if _, err := Load(cfgPath); err == nil {
			t.Fatalf("Load succeeded with invalid WHAT_IF_AUTH_TRUST_PROXY_HEADERS, want error")
		}
	})
}
