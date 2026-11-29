package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

const (
	DefaultBaseURL       = "http://127.0.0.1:7700"
	DefaultWire          = "auto"
	DefaultMaxMediaBytes = int64(25 << 20) // 25 MiB
	DefaultMaxMediaCount = 8
	DefaultMaxItems      = 200
	DefaultMaxParallel   = 8
	DefaultTimeout       = 60 * time.Second
	DefaultFFmpegTimeout = 15 * time.Second
)

// TierOrder defines canonical display and enum ordering for semantic tiers.
var TierOrder = []string{"fast", "accurate", "omni"}

// Duration parses duration strings (e.g. "60s") cleanly from TOML and JSON.
type Duration struct {
	time.Duration
}

// UnmarshalText implements encoding.TextUnmarshaler for TOML duration fields.
func (d *Duration) UnmarshalText(text []byte) error {
	v, err := time.ParseDuration(strings.TrimSpace(string(text)))
	if err != nil {
		return err
	}
	d.Duration = v
	return nil
}

// MarshalText implements encoding.TextMarshaler.
func (d Duration) MarshalText() ([]byte, error) {
	return []byte(d.Duration.String()), nil
}

// TierConfig configures one semantic model tier (fast, accurate, or omni).
type TierConfig struct {
	Model         string   `toml:"model"`
	BaseURL       string   `toml:"base_url"`
	APIKey        string   `toml:"api_key"`
	APIKeyEnv     string   `toml:"api_key_env"`
	APIKeyFile    string   `toml:"api_key_file"`
	Wire          string   `toml:"wire"`
	MinConfidence *float64 `toml:"min_confidence"`
}

// Config holds runtime configuration after precedence resolution.
type Config struct {
	ConfigPath      string                `toml:"-"`
	BaseURL         string                `toml:"base_url"`
	APIKey          string                `toml:"api_key"`
	APIKeyEnv       string                `toml:"api_key_env"`
	APIKeyFile      string                `toml:"api_key_file"`
	Wire            string                `toml:"wire"`
	MinConfidence   float64               `toml:"min_confidence"`
	AllowModels     []string              `toml:"allow_models"`
	LockTiers       bool                  `toml:"lock_tiers"`
	EnableSpans     bool                  `toml:"enable_spans"`
	MediaRoots      []string              `toml:"media_roots"`
	MaxMediaBytes   int64                 `toml:"max_media_bytes"`
	MaxMediaCount   int                   `toml:"max_media_count"`
	MaxItems        int                   `toml:"max_items"`
	MaxParallel     int                   `toml:"max_parallel"`
	Timeout         Duration              `toml:"timeout"`
	FFmpegPath      string                `toml:"ffmpeg_path"`
	FFmpegTimeout   Duration              `toml:"ffmpeg_timeout"`
	ServerToken     string                `toml:"server_token"`
	ServerTokenEnv  string                `toml:"server_token_env"`
	ServerTokenFile string                `toml:"server_token_file"`
	ModelOverride   string                `toml:"-"`
	Tiers           map[string]TierConfig `toml:"tiers"`
}

// ResolvedTarget is the concrete endpoint and model selected for a decision call.
type ResolvedTarget struct {
	Model         string
	Tier          string
	BaseURL       string
	APIKey        string
	Wire          string
	MinConfidence float64
}

// Default returns baseline runtime configuration.
func Default() Config {
	return Config{
		BaseURL:       DefaultBaseURL,
		Wire:          DefaultWire,
		MinConfidence: 0,
		MediaRoots:    []string{"."},
		MaxMediaBytes: DefaultMaxMediaBytes,
		MaxMediaCount: DefaultMaxMediaCount,
		MaxItems:      DefaultMaxItems,
		MaxParallel:   DefaultMaxParallel,
		Timeout:       Duration{Duration: DefaultTimeout},
		FFmpegPath:    "ffmpeg",
		FFmpegTimeout: Duration{Duration: DefaultFFmpegTimeout},
		Tiers:         make(map[string]TierConfig),
	}
}

// DefaultConfigPath returns ${XDG_CONFIG_HOME:-~/.config}/what-if/config.toml.
func DefaultConfigPath() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "what-if", "config.toml")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "what-if", "config.toml")
}

// Load reads defaults, optional TOML config, and WHAT_IF_* environment variables.
func Load(explicitPath string) (Config, error) {
	cfg := Default()
	if cfg.Tiers == nil {
		cfg.Tiers = make(map[string]TierConfig)
	}

	path := strings.TrimSpace(explicitPath)
	if path == "" {
		path = strings.TrimSpace(os.Getenv("WHAT_IF_CONFIG"))
	}
	explicit := path != ""
	if path == "" {
		path = DefaultConfigPath()
	}

	if path != "" {
		info, err := os.Stat(path)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) || explicit {
				return Config{}, fmt.Errorf("read config %s: %w", path, err)
			}
		} else if !info.IsDir() {
			if _, err := toml.DecodeFile(path, &cfg); err != nil {
				return Config{}, fmt.Errorf("parse config %s: %w", path, err)
			}
			cfg.ConfigPath = path
		}
	}

	if cfg.Tiers == nil {
		cfg.Tiers = make(map[string]TierConfig)
	}

	if err := applyEnv(&cfg); err != nil {
		return Config{}, err
	}
	if err := resolveSecrets(&cfg); err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func applyEnv(cfg *Config) error {
	if v, ok := os.LookupEnv("WHAT_IF_BASE_URL"); ok && strings.TrimSpace(v) != "" {
		cfg.BaseURL = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("WHAT_IF_API_KEY"); ok {
		cfg.APIKey = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("WHAT_IF_API_KEY_FILE"); ok && strings.TrimSpace(v) != "" {
		cfg.APIKeyFile = strings.TrimSpace(v)
		if _, hasKey := os.LookupEnv("WHAT_IF_API_KEY"); !hasKey {
			cfg.APIKey = ""
		}
	}
	if v, ok := os.LookupEnv("WHAT_IF_WIRE"); ok && strings.TrimSpace(v) != "" {
		cfg.Wire = strings.ToLower(strings.TrimSpace(v))
	}
	if v, ok := os.LookupEnv("WHAT_IF_MIN_CONFIDENCE"); ok && strings.TrimSpace(v) != "" {
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_MIN_CONFIDENCE %q: %w", v, err)
		}
		cfg.MinConfidence = f
	}
	if v, ok := os.LookupEnv("WHAT_IF_ALLOW_MODELS"); ok {
		cfg.AllowModels = splitCSV(v)
	}
	if v, ok := os.LookupEnv("WHAT_IF_LOCK_TIERS"); ok && strings.TrimSpace(v) != "" {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_LOCK_TIERS %q: %w", v, err)
		}
		cfg.LockTiers = b
	}
	if v, ok := os.LookupEnv("WHAT_IF_ENABLE_SPANS"); ok && strings.TrimSpace(v) != "" {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_ENABLE_SPANS %q: %w", v, err)
		}
		cfg.EnableSpans = b
	}
	if v, ok := os.LookupEnv("WHAT_IF_MEDIA_ROOTS"); ok && strings.TrimSpace(v) != "" {
		roots := filepath.SplitList(v)
		cleaned := make([]string, 0, len(roots))
		for _, r := range roots {
			r = strings.TrimSpace(r)
			if r != "" {
				cleaned = append(cleaned, r)
			}
		}
		if len(cleaned) > 0 {
			cfg.MediaRoots = cleaned
		}
	}
	if v, ok := os.LookupEnv("WHAT_IF_SERVER_TOKEN"); ok {
		cfg.ServerToken = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("WHAT_IF_TIMEOUT"); ok && strings.TrimSpace(v) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_TIMEOUT %q: %w", v, err)
		}
		cfg.Timeout = Duration{Duration: d}
	}
	if v, ok := os.LookupEnv("WHAT_IF_FFMPEG_PATH"); ok && strings.TrimSpace(v) != "" {
		cfg.FFmpegPath = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("WHAT_IF_FFMPEG_TIMEOUT"); ok && strings.TrimSpace(v) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_FFMPEG_TIMEOUT %q: %w", v, err)
		}
		cfg.FFmpegTimeout = Duration{Duration: d}
	}

	setTierModel := func(tier, envName string) {
		if v, ok := os.LookupEnv(envName); ok && strings.TrimSpace(v) != "" {
			tc := cfg.Tiers[tier]
			tc.Model = strings.TrimSpace(v)
			cfg.Tiers[tier] = tc
		}
	}
	setTierModel("fast", "WHAT_IF_MODEL")
	setTierModel("fast", "WHAT_IF_MODEL_FAST")
	setTierModel("accurate", "WHAT_IF_MODEL_ACCURATE")
	setTierModel("omni", "WHAT_IF_MODEL_OMNI")

	return nil
}

func resolveSecrets(cfg *Config) error {
	var err error
	cfg.APIKey, err = loadSecret(cfg.APIKey, cfg.APIKeyEnv, cfg.APIKeyFile)
	if err != nil {
		return fmt.Errorf("api_key: %w", err)
	}
	cfg.ServerToken, err = loadSecret(cfg.ServerToken, cfg.ServerTokenEnv, cfg.ServerTokenFile)
	if err != nil {
		return fmt.Errorf("server_token: %w", err)
	}
	for name, tc := range cfg.Tiers {
		tc.APIKey, err = loadSecret(tc.APIKey, tc.APIKeyEnv, tc.APIKeyFile)
		if err != nil {
			return fmt.Errorf("tiers.%s.api_key: %w", name, err)
		}
		cfg.Tiers[name] = tc
	}
	return nil
}

func loadSecret(inline, envName, filePath string) (string, error) {
	if strings.TrimSpace(inline) != "" {
		return strings.TrimSpace(inline), nil
	}
	if envName = strings.TrimSpace(envName); envName != "" {
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			return v, nil
		}
	}
	if filePath = strings.TrimSpace(filePath); filePath != "" {
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return "", fmt.Errorf("read secret file %s: %w", filePath, err)
		}
		return strings.TrimSpace(string(raw)), nil
	}
	return "", nil
}

// Validate normalizes defaults and checks invariants across config fields.
func (c *Config) Validate() error {
	c.BaseURL = strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if c.BaseURL == "" {
		return errors.New("base_url must not be empty")
	}
	c.Wire = strings.ToLower(strings.TrimSpace(c.Wire))
	if c.Wire == "" {
		c.Wire = DefaultWire
	}
	if !isValidWire(c.Wire) {
		return fmt.Errorf("invalid wire %q: expected auto, systemone, openai, openrouter, or liquid", c.Wire)
	}
	if c.MinConfidence < 0 || c.MinConfidence > 1 {
		return fmt.Errorf("min_confidence must be in [0, 1], got %g", c.MinConfidence)
	}
	if c.MaxMediaBytes <= 0 {
		c.MaxMediaBytes = DefaultMaxMediaBytes
	}
	if c.MaxMediaCount <= 0 {
		c.MaxMediaCount = DefaultMaxMediaCount
	}
	if c.MaxItems <= 0 {
		c.MaxItems = DefaultMaxItems
	}
	if c.MaxParallel <= 0 {
		c.MaxParallel = DefaultMaxParallel
	}
	if c.Timeout.Duration <= 0 {
		c.Timeout = Duration{Duration: DefaultTimeout}
	}
	if c.FFmpegTimeout.Duration <= 0 {
		c.FFmpegTimeout = Duration{Duration: DefaultFFmpegTimeout}
	}
	if strings.TrimSpace(c.FFmpegPath) == "" {
		c.FFmpegPath = "ffmpeg"
	}
	if len(c.MediaRoots) == 0 {
		c.MediaRoots = []string{"."}
	}

	for name, tc := range c.Tiers {
		if !slices.Contains(TierOrder, name) {
			return fmt.Errorf("unknown tier %q: expected fast, accurate, or omni", name)
		}
		tc.BaseURL = strings.TrimRight(strings.TrimSpace(tc.BaseURL), "/")
		tc.Wire = strings.ToLower(strings.TrimSpace(tc.Wire))
		if tc.Wire != "" && !isValidWire(tc.Wire) {
			return fmt.Errorf("invalid wire %q for tier %s", tc.Wire, name)
		}
		if tc.MinConfidence != nil && (*tc.MinConfidence < 0 || *tc.MinConfidence > 1) {
			return fmt.Errorf("tiers.%s.min_confidence must be in [0, 1], got %g", name, *tc.MinConfidence)
		}
		c.Tiers[name] = tc
	}
	return nil
}

func isValidWire(w string) bool {
	switch w {
	case "auto", "systemone", "openai", "openrouter", "liquid":
		return true
	default:
		return false
	}
}

// ConfiguredTierNames returns configured semantic tier names in canonical order.
func (c Config) ConfiguredTierNames() []string {
	var out []string
	for _, name := range TierOrder {
		if tc, ok := c.Tiers[name]; ok && strings.TrimSpace(tc.Model) != "" {
			out = append(out, name)
		}
	}
	return out
}

// ResolveTarget selects the upstream model, endpoint, wire, and threshold for a request.
func (c Config) ResolveTarget(requestedModel string, hasAudioOrVideo bool) (ResolvedTarget, error) {
	req := strings.TrimSpace(requestedModel)
	if req == "" && c.ModelOverride != "" {
		req = strings.TrimSpace(c.ModelOverride)
	}

	resolveTier := func(name string) (ResolvedTarget, bool) {
		tc, ok := c.Tiers[name]
		if !ok || strings.TrimSpace(tc.Model) == "" {
			return ResolvedTarget{}, false
		}
		baseURL := c.BaseURL
		if tc.BaseURL != "" {
			baseURL = tc.BaseURL
		}
		apiKey := c.APIKey
		if tc.APIKey != "" {
			apiKey = tc.APIKey
		}
		wire := c.Wire
		if tc.Wire != "" {
			wire = tc.Wire
		}
		minConf := c.MinConfidence
		if tc.MinConfidence != nil {
			minConf = *tc.MinConfidence
		}
		return ResolvedTarget{
			Model:         tc.Model,
			Tier:          name,
			BaseURL:       baseURL,
			APIKey:        apiKey,
			Wire:          wire,
			MinConfidence: minConf,
		}, true
	}

	if req == "" {
		if hasAudioOrVideo {
			if target, ok := resolveTier("omni"); ok {
				return target, nil
			}
		}
		if target, ok := resolveTier("fast"); ok {
			return target, nil
		}
		return ResolvedTarget{}, errors.New("no default model configured: set WHAT_IF_MODEL (or tiers.fast.model) or specify a model")
	}

	if slices.Contains(TierOrder, req) {
		if target, ok := resolveTier(req); ok {
			return target, nil
		}
		if req != "fast" {
			if target, ok := resolveTier("fast"); ok {
				return target, nil
			}
		}
		return ResolvedTarget{}, fmt.Errorf("tier %q is not configured and no fast fallback model is set", req)
	}

	if c.LockTiers {
		tiers := c.ConfiguredTierNames()
		if len(tiers) == 0 {
			return ResolvedTarget{}, errors.New("model overrides are locked and no semantic tiers are configured")
		}
		return ResolvedTarget{}, fmt.Errorf("model overrides are locked; choose a configured tier (%s)", strings.Join(tiers, ", "))
	}

	if len(c.AllowModels) > 0 && !slices.Contains(c.AllowModels, req) {
		return ResolvedTarget{}, fmt.Errorf("model %q is not in allow_models (%s)", req, strings.Join(c.AllowModels, ", "))
	}

	return ResolvedTarget{
		Model:         req,
		Tier:          "",
		BaseURL:       c.BaseURL,
		APIKey:        c.APIKey,
		Wire:          c.Wire,
		MinConfidence: c.MinConfidence,
	}, nil
}

// Redacted returns a secret-safe diagnostic snapshot for CLI doctor and inspection.
func (c Config) Redacted() map[string]any {
	tiers := make(map[string]any)
	for _, name := range TierOrder {
		tc, ok := c.Tiers[name]
		if !ok || (tc.Model == "" && tc.BaseURL == "" && tc.Wire == "") {
			continue
		}
		minConf := c.MinConfidence
		if tc.MinConfidence != nil {
			minConf = *tc.MinConfidence
		}
		tiers[name] = map[string]any{
			"model":          tc.Model,
			"base_url":       firstNonEmpty(tc.BaseURL, c.BaseURL),
			"wire":           firstNonEmpty(tc.Wire, c.Wire),
			"api_key_set":    tc.APIKey != "" || c.APIKey != "",
			"min_confidence": minConf,
		}
	}

	return map[string]any{
		"config_path":      c.ConfigPath,
		"base_url":         c.BaseURL,
		"api_key_set":      c.APIKey != "",
		"wire":             c.Wire,
		"min_confidence":   c.MinConfidence,
		"allow_models":     c.AllowModels,
		"lock_tiers":       c.LockTiers,
		"enable_spans":     c.EnableSpans,
		"media_roots":      c.MediaRoots,
		"max_media_bytes":  c.MaxMediaBytes,
		"max_media_count":  c.MaxMediaCount,
		"max_items":        c.MaxItems,
		"max_parallel":     c.MaxParallel,
		"timeout":          c.Timeout.Duration.String(),
		"ffmpeg_path":      c.FFmpegPath,
		"server_token_set": c.ServerToken != "",
		"tiers":            tiers,
	}
}

// SanitizeError formats err while replacing configured credentials with [REDACTED].
func (c Config) SanitizeError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	for _, secret := range c.collectSecrets() {
		msg = strings.ReplaceAll(msg, secret, "[REDACTED]")
	}
	return msg
}

func (c Config) collectSecrets() []string {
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
	add(c.APIKey)
	add(c.ServerToken)
	for _, tc := range c.Tiers {
		add(tc.APIKey)
	}
	return out
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func splitCSV(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
