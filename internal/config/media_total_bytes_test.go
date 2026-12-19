package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigTotalMediaBytesDefaultAndOverrides(t *testing.T) {
	clearWhatIfEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	def := Default()
	if DefaultMaxTotalMediaBytes != int64(50<<20) {
		t.Fatalf("DefaultMaxTotalMediaBytes = %d, want %d", DefaultMaxTotalMediaBytes, int64(50<<20))
	}
	if def.MaxTotalMediaBytes != DefaultMaxTotalMediaBytes {
		t.Fatalf("Default().MaxTotalMediaBytes = %d, want %d", def.MaxTotalMediaBytes, DefaultMaxTotalMediaBytes)
	}
	if err := def.Validate(); err != nil {
		t.Fatalf("Default().Validate() failed: %v", err)
	}
	if got := def.Redacted()["max_total_media_bytes"]; got != int64(50<<20) {
		t.Fatalf("Redacted()[\"max_total_media_bytes\"] = %v, want %d", got, int64(50<<20))
	}

	dir := t.TempDir()
	tomlPath := filepath.Join(dir, "config.toml")
	tomlData := `
base_url = "http://127.0.0.1:7700"
max_media_bytes = 1048576
max_total_media_bytes = 4194304
`
	if err := os.WriteFile(tomlPath, []byte(tomlData), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(tomlPath)
	if err != nil {
		t.Fatalf("Load TOML failed: %v", err)
	}
	if cfg.MaxMediaBytes != 1048576 || cfg.MaxTotalMediaBytes != 4194304 {
		t.Fatalf("unexpected TOML limits: max_media=%d max_total=%d", cfg.MaxMediaBytes, cfg.MaxTotalMediaBytes)
	}
	if got := cfg.Redacted()["max_total_media_bytes"]; got != int64(4194304) {
		t.Fatalf("TOML Redacted()[\"max_total_media_bytes\"] = %v, want 4194304", got)
	}

	t.Setenv("WHAT_IF_MAX_TOTAL_MEDIA_BYTES", "8388608")
	envCfg, err := Load(tomlPath)
	if err != nil {
		t.Fatalf("Load env override failed: %v", err)
	}
	if envCfg.MaxTotalMediaBytes != 8388608 {
		t.Fatalf("env MaxTotalMediaBytes = %d, want 8388608", envCfg.MaxTotalMediaBytes)
	}
	if got := envCfg.Redacted()["max_total_media_bytes"]; got != int64(8388608) {
		t.Fatalf("env Redacted()[\"max_total_media_bytes\"] = %v, want 8388608", got)
	}

	for _, badVal := range []string{"0", "-1024", "invalid"} {
		t.Run("env_invalid_"+badVal, func(t *testing.T) {
			clearWhatIfEnv(t)
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("WHAT_IF_MAX_TOTAL_MEDIA_BYTES", badVal)
			if _, err := Load(""); err == nil {
				t.Fatalf("expected error for WHAT_IF_MAX_TOTAL_MEDIA_BYTES=%q", badVal)
			}
		})
	}
}

func TestConfigTotalMediaBytesValidation(t *testing.T) {
	clearWhatIfEnv(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	// Direct Validate() rejects max_total_media_bytes < max_media_bytes.
	bad := Default()
	bad.MaxMediaBytes = 2 << 20
	bad.MaxTotalMediaBytes = 1 << 20
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "max_total_media_bytes") {
		t.Fatalf("expected max_total_media_bytes validation error, got %v", err)
	}

	// Zero MaxTotalMediaBytes defaults to max(DefaultMaxTotalMediaBytes, MaxMediaBytes).
	zeroSmall := Default()
	zeroSmall.MaxMediaBytes = 10 << 20
	zeroSmall.MaxTotalMediaBytes = 0
	if err := zeroSmall.Validate(); err != nil {
		t.Fatalf("Validate() failed for zero MaxTotalMediaBytes: %v", err)
	}
	if zeroSmall.MaxTotalMediaBytes != DefaultMaxTotalMediaBytes {
		t.Fatalf("zeroSmall.MaxTotalMediaBytes = %d, want %d", zeroSmall.MaxTotalMediaBytes, DefaultMaxTotalMediaBytes)
	}

	zeroLarge := Default()
	zeroLarge.MaxMediaBytes = 60 << 20
	zeroLarge.MaxTotalMediaBytes = 0
	if err := zeroLarge.Validate(); err != nil {
		t.Fatalf("Validate() failed for zero MaxTotalMediaBytes with large MaxMediaBytes: %v", err)
	}
	if zeroLarge.MaxTotalMediaBytes != 60<<20 {
		t.Fatalf("zeroLarge.MaxTotalMediaBytes = %d, want %d", zeroLarge.MaxTotalMediaBytes, int64(60<<20))
	}

	// Env combination where max_total_media_bytes < max_media_bytes fails Load().
	t.Setenv("WHAT_IF_MAX_MEDIA_BYTES", "2097152")
	t.Setenv("WHAT_IF_MAX_TOTAL_MEDIA_BYTES", "1048576")
	if _, err := Load(""); err == nil || !strings.Contains(err.Error(), "max_total_media_bytes") {
		t.Fatalf("expected Load() error when WHAT_IF_MAX_TOTAL_MEDIA_BYTES < WHAT_IF_MAX_MEDIA_BYTES, got %v", err)
	}

	// TOML with max_media_bytes > 50 MiB and max_total_media_bytes unset scales total cap to max_media_bytes.
	t.Run("toml_large_max_media_bytes_without_total_scales_up", func(t *testing.T) {
		clearWhatIfEnv(t)
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		dir := t.TempDir()
		p := filepath.Join(dir, "large.toml")
		if err := os.WriteFile(p, []byte("max_media_bytes = 62914560\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(p)
		if err != nil {
			t.Fatalf("Load(large.toml) failed: %v", err)
		}
		if cfg.MaxMediaBytes != 62914560 || cfg.MaxTotalMediaBytes != 62914560 {
			t.Fatalf("got max_media=%d max_total=%d, want both 62914560", cfg.MaxMediaBytes, cfg.MaxTotalMediaBytes)
		}
	})

	// Env WHAT_IF_MAX_MEDIA_BYTES > 50 MiB with WHAT_IF_MAX_TOTAL_MEDIA_BYTES unset scales total cap up.
	t.Run("env_large_max_media_bytes_without_total_scales_up", func(t *testing.T) {
		clearWhatIfEnv(t)
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("WHAT_IF_MAX_MEDIA_BYTES", "62914560")
		cfg, err := Load("")
		if err != nil {
			t.Fatalf("Load() with large WHAT_IF_MAX_MEDIA_BYTES failed: %v", err)
		}
		if cfg.MaxMediaBytes != 62914560 || cfg.MaxTotalMediaBytes != 62914560 {
			t.Fatalf("got max_media=%d max_total=%d, want both 62914560", cfg.MaxMediaBytes, cfg.MaxTotalMediaBytes)
		}
	})

	// Explicit TOML max_total_media_bytes = 50 MiB with max_media_bytes = 60 MiB must fail closed.
	t.Run("toml_explicit_total_smaller_than_large_max_media_fails", func(t *testing.T) {
		clearWhatIfEnv(t)
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		dir := t.TempDir()
		p := filepath.Join(dir, "conflict.toml")
		if err := os.WriteFile(p, []byte("max_media_bytes = 62914560\nmax_total_media_bytes = 52428800\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "max_total_media_bytes") {
			t.Fatalf("expected max_total_media_bytes error, got %v", err)
		}
	})
}
