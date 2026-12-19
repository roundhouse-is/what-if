package config

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

const (
	DefaultBaseURL                  = "http://127.0.0.1:7700"
	DefaultWire                     = "auto"
	QuorumPrefix                    = "quorum:"
	DefaultQuorumMinAgreement       = "unanimous"
	DefaultQuorumMaxJSD             = 0.15
	DefaultMaxMediaBytes            = int64(25 << 20) // 25 MiB
	DefaultMaxTotalMediaBytes       = int64(50 << 20) // 50 MiB
	DefaultMaxMediaCount            = 8
	DefaultRemoteMediaTimeout       = 15 * time.Second
	DefaultMediaUploadTTL           = 15 * time.Minute
	DefaultMediaUploadMaxTotalBytes = int64(256 << 20) // 256 MiB
	DefaultMediaUploadMaxCount      = 128
	DefaultMaxItems                 = 200
	DefaultMaxParallel              = 8
	DefaultTimeout                  = 60 * time.Second
	DefaultFFmpegTimeout            = 15 * time.Second
	DefaultAuditMaxBytes            = int64(100 << 20) // 100 MiB
	DefaultAuthClockSkew            = 30 * time.Second
	DefaultJWKSCacheTTL             = 15 * time.Minute
	DefaultIntrospectionCacheTTL    = 30 * time.Second
	DefaultIntrospectionAuthMethod  = "client_secret_basic"
	DefaultCacheTTL                 = 24 * time.Hour
	DefaultCacheMaxBytes            = int64(256 << 20) // 256 MiB
)

// TierOrder defines canonical display and enum ordering for semantic tiers.
var TierOrder = []string{"fast", "accurate", "omni"}

// AllMediaModalities defines canonical display and enum ordering for supported media kinds.
var AllMediaModalities = []string{"image", "audio", "video", "file"}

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
	return []byte(d.String()), nil
}

// TierConfig configures one semantic model tier (fast, accurate, or omni).
type TierConfig struct {
	Model             string   `toml:"model"`
	BaseURL           string   `toml:"base_url"`
	APIKey            string   `toml:"api_key"`
	APIKeyEnv         string   `toml:"api_key_env"`
	APIKeyFile        string   `toml:"api_key_file"`
	Wire              string   `toml:"wire"`
	MinConfidence     *float64 `toml:"min_confidence"`
	EscalateTo        string   `toml:"escalate_to"`
	EscalateMinMargin *float64 `toml:"escalate_min_margin"`
}

// QuorumConfig configures an opt-in multi-model consensus target referenced as "quorum:<name>".
type QuorumConfig struct {
	Members           []string `toml:"members"`
	MinAgreement      string   `toml:"min_agreement"`
	MaxJSD            *float64 `toml:"max_jsd"`
	RequireCalibrated *bool    `toml:"require_calibrated"`
}

// EffectiveMaxJSD returns the normalized JSD ceiling for the quorum (defaulting to 0.15).
func (q QuorumConfig) EffectiveMaxJSD() float64 {
	if q.MaxJSD == nil {
		return DefaultQuorumMaxJSD
	}
	return *q.MaxJSD
}

// EffectiveRequireCalibrated reports whether uncalibrated member responses force abstention.
func (q QuorumConfig) EffectiveRequireCalibrated() bool {
	if q.RequireCalibrated == nil {
		return true
	}
	return *q.RequireCalibrated
}

// CacheConfig configures opt-in local content-addressed caching for wire responses.
type CacheConfig struct {
	Enabled  bool     `toml:"enabled"`
	Dir      string   `toml:"dir"`
	TTL      Duration `toml:"ttl"`
	MaxBytes int64    `toml:"max_bytes"`
}

// TelemetryConfig configures opt-in Prometheus /_/metrics exposition and OTLP/HTTP JSON tracing.
type TelemetryConfig struct {
	MetricsEnabled       bool   `toml:"metrics_enabled"`
	MetricsPublic        bool   `toml:"metrics_public"`
	OTLPEndpoint         string `toml:"otlp_endpoint"`
	PropagateTraceparent bool   `toml:"propagate_traceparent"`
}

// AuditConfig configures opt-in append-only NDJSON decision ledger logging.
type AuditConfig struct {
	Path        string `toml:"path"`
	MaxBytes    int64  `toml:"max_bytes"`
	IncludeText bool   `toml:"include_text"`
}

// AuthConfig configures optional OAuth 2.1 resource server auth and caller upstream key pass-through.
type AuthConfig struct {
	Resource                      string   `toml:"resource"`
	Issuer                        string   `toml:"issuer"`
	AuthorizationServers          []string `toml:"authorization_servers"`
	JWKSURI                       string   `toml:"jwks_uri"`
	IntrospectionURL              string   `toml:"introspection_url"`
	IntrospectionClientID         string   `toml:"introspection_client_id"`
	IntrospectionClientSecret     string   `toml:"introspection_client_secret"`
	IntrospectionClientSecretEnv  string   `toml:"introspection_client_secret_env"`
	IntrospectionClientSecretFile string   `toml:"introspection_client_secret_file"`
	IntrospectionAuthMethod       string   `toml:"introspection_auth_method"`
	Audience                      []string `toml:"audience"`
	RequiredScopes                []string `toml:"required_scopes"`
	ScopesSupported               []string `toml:"scopes_supported"`
	ClockSkew                     Duration `toml:"clock_skew"`
	JWKSCacheTTL                  Duration `toml:"jwks_cache_ttl"`
	IntrospectionCacheTTL         Duration `toml:"introspection_cache_ttl"`
	AllowMissingExpiration        bool     `toml:"allow_missing_expiration"`
	TrustProxyHeaders             bool     `toml:"trust_proxy_headers"`
	Passthrough                   bool     `toml:"passthrough"`
	PassthroughHeader             string   `toml:"passthrough_header"`
}

// OAuthEnabled reports whether OAuth 2.1 resource server verification is configured.
func (a AuthConfig) OAuthEnabled() bool {
	return strings.TrimSpace(a.Issuer) != "" ||
		strings.TrimSpace(a.JWKSURI) != "" ||
		strings.TrimSpace(a.IntrospectionURL) != "" ||
		len(a.AuthorizationServers) > 0
}

// EffectivePassthroughHeader returns the header read for caller upstream keys, or "" when disabled.
func (a AuthConfig) EffectivePassthroughHeader(hasInboundAuth bool) string {
	if !a.Passthrough {
		return ""
	}
	if h := strings.TrimSpace(a.PassthroughHeader); h != "" {
		return h
	}
	if hasInboundAuth {
		return "X-Upstream-API-Key"
	}
	return "Authorization"
}

// Config holds runtime configuration after precedence resolution.
type Config struct {
	ConfigPath               string                  `toml:"-"`
	BaseURL                  string                  `toml:"base_url"`
	APIKey                   string                  `toml:"api_key"`
	APIKeyEnv                string                  `toml:"api_key_env"`
	APIKeyFile               string                  `toml:"api_key_file"`
	Wire                     string                  `toml:"wire"`
	MinConfidence            float64                 `toml:"min_confidence"`
	AllowModels              []string                `toml:"allow_models"`
	LockTiers                bool                    `toml:"lock_tiers"`
	EnableSpans              bool                    `toml:"enable_spans"`
	MediaRoots               []string                `toml:"media_roots"`
	MediaModalities          []string                `toml:"media_modalities"`
	MaxMediaBytes            int64                   `toml:"max_media_bytes"`
	MaxTotalMediaBytes       int64                   `toml:"max_total_media_bytes"`
	MaxMediaCount            int                     `toml:"max_media_count"`
	AllowRemoteMedia         bool                    `toml:"allow_remote_media"`
	RemoteMediaAllowHosts    []string                `toml:"remote_media_allow_hosts"`
	RemoteMediaTimeout       Duration                `toml:"remote_media_timeout"`
	EnableMediaUpload        bool                    `toml:"enable_media_upload"`
	MediaUploadDir           string                  `toml:"media_upload_dir"`
	MediaUploadTTL           Duration                `toml:"media_upload_ttl"`
	MediaUploadMaxTotalBytes int64                   `toml:"media_upload_max_total_bytes"`
	MediaUploadMaxCount      int                     `toml:"media_upload_max_count"`
	MaxItems                 int                     `toml:"max_items"`
	MaxParallel              int                     `toml:"max_parallel"`
	Timeout                  Duration                `toml:"timeout"`
	FFmpegPath               string                  `toml:"ffmpeg_path"`
	FFmpegTimeout            Duration                `toml:"ffmpeg_timeout"`
	ServerToken              string                  `toml:"server_token"`
	ServerTokenEnv           string                  `toml:"server_token_env"`
	ServerTokenFile          string                  `toml:"server_token_file"`
	Auth                     AuthConfig              `toml:"auth"`
	Cache                    CacheConfig             `toml:"cache"`
	Telemetry                TelemetryConfig         `toml:"telemetry"`
	Audit                    AuditConfig             `toml:"audit"`
	ModelOverride            string                  `toml:"-"`
	PackDirs                 []string                `toml:"pack_dirs"`
	LockPacks                bool                    `toml:"lock_packs"`
	RecordPath               string                  `toml:"-"`
	ReplayPath               string                  `toml:"-"`
	NoCache                  bool                    `toml:"-"`
	Tiers                    map[string]TierConfig   `toml:"tiers"`
	Quorums                  map[string]QuorumConfig `toml:"quorums"`
}

// HTTPAuthEnabled reports whether inbound HTTP requests require static, OAuth, or pass-through auth.
func (c Config) HTTPAuthEnabled() bool {
	return strings.TrimSpace(c.ServerToken) != "" || c.Auth.OAuthEnabled() || c.Auth.Passthrough
}

// ResolvedTarget is the concrete endpoint and model selected for a decision call.
type ResolvedTarget struct {
	Model             string
	Tier              string
	BaseURL           string
	APIKey            string
	Wire              string
	MinConfidence     float64
	EscalateTo        string
	EscalateMinMargin *float64
}

// Default returns baseline runtime configuration.
func Default() Config {
	return Config{
		BaseURL:                  DefaultBaseURL,
		Wire:                     DefaultWire,
		MinConfidence:            0,
		MediaRoots:               []string{"."},
		MaxMediaBytes:            DefaultMaxMediaBytes,
		MaxTotalMediaBytes:       DefaultMaxTotalMediaBytes,
		MaxMediaCount:            DefaultMaxMediaCount,
		RemoteMediaTimeout:       Duration{Duration: DefaultRemoteMediaTimeout},
		MediaUploadTTL:           Duration{Duration: DefaultMediaUploadTTL},
		MediaUploadMaxTotalBytes: DefaultMediaUploadMaxTotalBytes,
		MediaUploadMaxCount:      DefaultMediaUploadMaxCount,
		MaxItems:                 DefaultMaxItems,
		MaxParallel:              DefaultMaxParallel,
		Timeout:                  Duration{Duration: DefaultTimeout},
		FFmpegPath:               "ffmpeg",
		FFmpegTimeout:            Duration{Duration: DefaultFFmpegTimeout},
		Auth: AuthConfig{
			IntrospectionAuthMethod: DefaultIntrospectionAuthMethod,
			ClockSkew:               Duration{Duration: DefaultAuthClockSkew},
			JWKSCacheTTL:            Duration{Duration: DefaultJWKSCacheTTL},
			IntrospectionCacheTTL:   Duration{Duration: DefaultIntrospectionCacheTTL},
		},
		Cache: CacheConfig{
			TTL:      Duration{Duration: DefaultCacheTTL},
			MaxBytes: DefaultCacheMaxBytes,
		},
		Tiers:   make(map[string]TierConfig),
		Quorums: make(map[string]QuorumConfig),
	}
}

// DefaultConfigPath returns ${XDG_CONFIG_HOME:-~/.config}/what-if/config.toml on Unix
// and %AppData%\what-if\config.toml on Windows (honoring XDG_CONFIG_HOME when set).
func DefaultConfigPath() string {
	return defaultConfigPathForOS(runtime.GOOS, os.UserConfigDir, os.UserHomeDir)
}

func defaultConfigPathForOS(goos string, userConfigDir, userHomeDir func() (string, error)) string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "what-if", "config.toml")
	}
	if goos == "windows" && userConfigDir != nil {
		if dir, err := userConfigDir(); err == nil && strings.TrimSpace(dir) != "" {
			return filepath.Join(dir, "what-if", "config.toml")
		}
	}
	if userHomeDir == nil {
		return ""
	}
	home, err := userHomeDir()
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
	if cfg.Quorums == nil {
		cfg.Quorums = make(map[string]QuorumConfig)
	}

	path := strings.TrimSpace(explicitPath)
	if path == "" {
		path = strings.TrimSpace(os.Getenv("WHAT_IF_CONFIG"))
	}
	explicit := path != ""
	if path == "" {
		path = DefaultConfigPath()
	}

	maxTotalMediaDefined := false
	if path != "" {
		info, err := os.Stat(path)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) || explicit {
				return Config{}, fmt.Errorf("read config %s: %w", path, err)
			}
		} else if !info.IsDir() {
			md, err := toml.DecodeFile(path, &cfg)
			if err != nil {
				return Config{}, fmt.Errorf("parse config %s: %w", path, err)
			}
			// Preserve explicit empty TOML arrays as non-nil so Validate() distinguishes them from unset defaults.
			if md.IsDefined("media_roots") && len(cfg.MediaRoots) == 0 {
				cfg.MediaRoots = []string{}
			}
			if md.IsDefined("media_modalities") && len(cfg.MediaModalities) == 0 {
				cfg.MediaModalities = []string{}
			}
			if md.IsDefined("pack_dirs") && len(cfg.PackDirs) == 0 {
				cfg.PackDirs = []string{}
			}
			if md.IsDefined("max_total_media_bytes") {
				maxTotalMediaDefined = true
			}
			cfg.ConfigPath = path
		}
	}

	if cfg.Tiers == nil {
		cfg.Tiers = make(map[string]TierConfig)
	}
	if cfg.Quorums == nil {
		cfg.Quorums = make(map[string]QuorumConfig)
	}

	if err := applyEnv(&cfg); err != nil {
		return Config{}, err
	}
	if v, ok := os.LookupEnv("WHAT_IF_MAX_TOTAL_MEDIA_BYTES"); ok && strings.TrimSpace(v) != "" {
		maxTotalMediaDefined = true
	}
	if !maxTotalMediaDefined {
		cfg.MaxTotalMediaBytes = 0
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
	if v, ok := os.LookupEnv("WHAT_IF_LOCK_PACKS"); ok && strings.TrimSpace(v) != "" {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_LOCK_PACKS %q: %w", v, err)
		}
		cfg.LockPacks = b
	}
	if v, ok := os.LookupEnv("WHAT_IF_PACK_DIRS"); ok && strings.TrimSpace(v) != "" {
		trimmed := strings.TrimSpace(v)
		if strings.EqualFold(trimmed, "none") {
			cfg.PackDirs = []string{}
		} else {
			dirs := filepath.SplitList(v)
			cleaned := make([]string, 0, len(dirs))
			for _, d := range dirs {
				d = strings.TrimSpace(d)
				if d != "" {
					cleaned = append(cleaned, d)
				}
			}
			if len(cleaned) > 0 {
				cfg.PackDirs = cleaned
			}
		}
	}
	if v, ok := os.LookupEnv("WHAT_IF_ENABLE_SPANS"); ok && strings.TrimSpace(v) != "" {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_ENABLE_SPANS %q: %w", v, err)
		}
		cfg.EnableSpans = b
	}
	if v, ok := os.LookupEnv("WHAT_IF_MEDIA_ROOTS"); ok && strings.TrimSpace(v) != "" {
		trimmed := strings.TrimSpace(v)
		if strings.EqualFold(trimmed, "none") {
			cfg.MediaRoots = []string{}
		} else {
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
	}
	if v, ok := os.LookupEnv("WHAT_IF_MEDIA_MODALITIES"); ok && strings.TrimSpace(v) != "" {
		tokens := splitCSV(v)
		if len(tokens) == 0 {
			return fmt.Errorf("invalid WHAT_IF_MEDIA_MODALITIES %q: expected comma-separated modalities (image, audio, video, file, all, or none)", v)
		}
		parsed, err := parseMediaModalities(tokens)
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_MEDIA_MODALITIES %q: %w", v, err)
		}
		cfg.MediaModalities = parsed
	}
	if err := setPositiveIntEnv(&cfg.MaxMediaBytes, "WHAT_IF_MAX_MEDIA_BYTES"); err != nil {
		return err
	}
	if err := setPositiveIntEnv(&cfg.MaxTotalMediaBytes, "WHAT_IF_MAX_TOTAL_MEDIA_BYTES"); err != nil {
		return err
	}
	if err := setPositiveIntEnv(&cfg.MaxMediaCount, "WHAT_IF_MAX_MEDIA_COUNT"); err != nil {
		return err
	}
	if v, ok := os.LookupEnv("WHAT_IF_ALLOW_REMOTE_MEDIA"); ok && strings.TrimSpace(v) != "" {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_ALLOW_REMOTE_MEDIA %q: %w", v, err)
		}
		cfg.AllowRemoteMedia = b
	}
	if v, ok := os.LookupEnv("WHAT_IF_REMOTE_MEDIA_ALLOW_HOSTS"); ok {
		cfg.RemoteMediaAllowHosts = splitCSV(v)
	}
	if v, ok := os.LookupEnv("WHAT_IF_REMOTE_MEDIA_TIMEOUT"); ok && strings.TrimSpace(v) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_REMOTE_MEDIA_TIMEOUT %q: %w", v, err)
		}
		cfg.RemoteMediaTimeout = Duration{Duration: d}
	}
	if v, ok := os.LookupEnv("WHAT_IF_ENABLE_MEDIA_UPLOAD"); ok && strings.TrimSpace(v) != "" {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_ENABLE_MEDIA_UPLOAD %q: %w", v, err)
		}
		cfg.EnableMediaUpload = b
	}
	if v, ok := os.LookupEnv("WHAT_IF_MEDIA_UPLOAD_DIR"); ok {
		cfg.MediaUploadDir = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("WHAT_IF_MEDIA_UPLOAD_TTL"); ok && strings.TrimSpace(v) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_MEDIA_UPLOAD_TTL %q: %w", v, err)
		}
		cfg.MediaUploadTTL = Duration{Duration: d}
	}
	if v, ok := os.LookupEnv("WHAT_IF_MEDIA_UPLOAD_MAX_TOTAL_BYTES"); ok && strings.TrimSpace(v) != "" {
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_MEDIA_UPLOAD_MAX_TOTAL_BYTES %q: %w", v, err)
		}
		cfg.MediaUploadMaxTotalBytes = n
	}
	if v, ok := os.LookupEnv("WHAT_IF_MEDIA_UPLOAD_MAX_COUNT"); ok && strings.TrimSpace(v) != "" {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_MEDIA_UPLOAD_MAX_COUNT %q: %w", v, err)
		}
		cfg.MediaUploadMaxCount = n
	}
	if err := setPositiveIntEnv(&cfg.MaxItems, "WHAT_IF_MAX_ITEMS"); err != nil {
		return err
	}
	if err := setPositiveIntEnv(&cfg.MaxParallel, "WHAT_IF_MAX_PARALLEL"); err != nil {
		return err
	}
	if v, ok := os.LookupEnv("WHAT_IF_SERVER_TOKEN"); ok {
		cfg.ServerToken = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("WHAT_IF_SERVER_TOKEN_FILE"); ok && strings.TrimSpace(v) != "" {
		cfg.ServerTokenFile = strings.TrimSpace(v)
		if _, hasTok := os.LookupEnv("WHAT_IF_SERVER_TOKEN"); !hasTok {
			cfg.ServerToken = ""
		}
	}
	if err := applyAuthEnv(&cfg.Auth); err != nil {
		return err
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

	if v, ok := os.LookupEnv("WHAT_IF_ESCALATE_TO"); ok && strings.TrimSpace(v) != "" {
		tc := cfg.Tiers["fast"]
		tc.EscalateTo = strings.ToLower(strings.TrimSpace(v))
		cfg.Tiers["fast"] = tc
	}
	if v, ok := os.LookupEnv("WHAT_IF_ESCALATE_MIN_MARGIN"); ok && strings.TrimSpace(v) != "" {
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_ESCALATE_MIN_MARGIN %q: %w", v, err)
		}
		tc := cfg.Tiers["fast"]
		tc.EscalateMinMargin = &f
		cfg.Tiers["fast"] = tc
	}
	if err := applyWireStorageEnv(cfg); err != nil {
		return err
	}
	if err := applyTelemetryEnv(cfg); err != nil {
		return err
	}
	if err := applyAuditEnv(cfg); err != nil {
		return err
	}

	return nil
}

func applyAuditEnv(cfg *Config) error {
	if v, ok := os.LookupEnv("WHAT_IF_AUDIT_PATH"); ok && strings.TrimSpace(v) != "" {
		cfg.Audit.Path = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("WHAT_IF_AUDIT_MAX_BYTES"); ok && strings.TrimSpace(v) != "" {
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid WHAT_IF_AUDIT_MAX_BYTES %q: expected non-negative integer", v)
		}
		cfg.Audit.MaxBytes = n
	}
	if v, ok := os.LookupEnv("WHAT_IF_AUDIT_INCLUDE_TEXT"); ok && strings.TrimSpace(v) != "" {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_AUDIT_INCLUDE_TEXT %q: %w", v, err)
		}
		cfg.Audit.IncludeText = b
	}
	return nil
}

func applyTelemetryEnv(cfg *Config) error {
	if v, ok := os.LookupEnv("WHAT_IF_METRICS_ENABLED"); ok && strings.TrimSpace(v) != "" {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_METRICS_ENABLED %q: %w", v, err)
		}
		cfg.Telemetry.MetricsEnabled = b
	}
	if v, ok := os.LookupEnv("WHAT_IF_METRICS_PUBLIC"); ok && strings.TrimSpace(v) != "" {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_METRICS_PUBLIC %q: %w", v, err)
		}
		cfg.Telemetry.MetricsPublic = b
	}
	if v, ok := os.LookupEnv("WHAT_IF_OTLP_ENDPOINT"); ok && strings.TrimSpace(v) != "" {
		cfg.Telemetry.OTLPEndpoint = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("WHAT_IF_PROPAGATE_TRACEPARENT"); ok && strings.TrimSpace(v) != "" {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_PROPAGATE_TRACEPARENT %q: %w", v, err)
		}
		cfg.Telemetry.PropagateTraceparent = b
	}
	return nil
}

func applyWireStorageEnv(cfg *Config) error {
	if v, ok := os.LookupEnv("WHAT_IF_RECORD"); ok && strings.TrimSpace(v) != "" {
		cfg.RecordPath = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("WHAT_IF_REPLAY"); ok && strings.TrimSpace(v) != "" {
		cfg.ReplayPath = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("WHAT_IF_CACHE_ENABLED"); ok && strings.TrimSpace(v) != "" {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_CACHE_ENABLED %q: %w", v, err)
		}
		cfg.Cache.Enabled = b
	}
	if v, ok := os.LookupEnv("WHAT_IF_CACHE_DIR"); ok && strings.TrimSpace(v) != "" {
		cfg.Cache.Dir = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("WHAT_IF_CACHE_TTL"); ok && strings.TrimSpace(v) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("invalid WHAT_IF_CACHE_TTL %q: %w", v, err)
		}
		if d <= 0 {
			return fmt.Errorf("WHAT_IF_CACHE_TTL must be > 0, got %s", d)
		}
		cfg.Cache.TTL = Duration{Duration: d}
	}
	if err := setPositiveIntEnv(&cfg.Cache.MaxBytes, "WHAT_IF_CACHE_MAX_BYTES"); err != nil {
		return err
	}
	return nil
}

func setPositiveIntEnv[T ~int | ~int64](dst *T, envName string) error {
	v, ok := os.LookupEnv(envName)
	if !ok {
		return nil
	}
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		return nil
	}
	bitSize := 64
	if _, isInt := any(*dst).(int); isInt {
		bitSize = strconv.IntSize
	}
	n, err := strconv.ParseInt(trimmed, 10, bitSize)
	if err != nil {
		return fmt.Errorf("invalid %s %q: %w", envName, v, err)
	}
	if n <= 0 {
		return fmt.Errorf("%s must be > 0, got %d", envName, n)
	}
	*dst = T(n)
	return nil
}

func applyAuthEnv(a *AuthConfig) error {
	setTrimmed := func(dst *string, envName string) {
		if v, ok := os.LookupEnv(envName); ok && strings.TrimSpace(v) != "" {
			*dst = strings.TrimSpace(v)
		}
	}
	setCSV := func(dst *[]string, envName string) {
		if v, ok := os.LookupEnv(envName); ok {
			*dst = splitCSV(v)
		}
	}
	setDuration := func(dst *Duration, envName string) error {
		if v, ok := os.LookupEnv(envName); ok && strings.TrimSpace(v) != "" {
			d, err := time.ParseDuration(strings.TrimSpace(v))
			if err != nil {
				return fmt.Errorf("invalid %s %q: %w", envName, v, err)
			}
			*dst = Duration{Duration: d}
		}
		return nil
	}
	setBool := func(dst *bool, envName string) error {
		if v, ok := os.LookupEnv(envName); ok && strings.TrimSpace(v) != "" {
			b, err := strconv.ParseBool(strings.TrimSpace(v))
			if err != nil {
				return fmt.Errorf("invalid %s %q: %w", envName, v, err)
			}
			*dst = b
		}
		return nil
	}

	setTrimmed(&a.Resource, "WHAT_IF_AUTH_RESOURCE")
	setTrimmed(&a.Issuer, "WHAT_IF_AUTH_ISSUER")
	setCSV(&a.AuthorizationServers, "WHAT_IF_AUTH_AUTHORIZATION_SERVERS")
	setTrimmed(&a.JWKSURI, "WHAT_IF_AUTH_JWKS_URI")
	setTrimmed(&a.IntrospectionURL, "WHAT_IF_AUTH_INTROSPECTION_URL")
	setTrimmed(&a.IntrospectionClientID, "WHAT_IF_AUTH_INTROSPECTION_CLIENT_ID")
	if v, ok := os.LookupEnv("WHAT_IF_AUTH_INTROSPECTION_CLIENT_SECRET"); ok {
		a.IntrospectionClientSecret = strings.TrimSpace(v)
	}
	if v, ok := os.LookupEnv("WHAT_IF_AUTH_INTROSPECTION_CLIENT_SECRET_FILE"); ok && strings.TrimSpace(v) != "" {
		a.IntrospectionClientSecretFile = strings.TrimSpace(v)
		if _, hasSecret := os.LookupEnv("WHAT_IF_AUTH_INTROSPECTION_CLIENT_SECRET"); !hasSecret {
			a.IntrospectionClientSecret = ""
		}
	}
	setTrimmed(&a.IntrospectionAuthMethod, "WHAT_IF_AUTH_INTROSPECTION_AUTH_METHOD")
	setCSV(&a.Audience, "WHAT_IF_AUTH_AUDIENCE")
	setCSV(&a.RequiredScopes, "WHAT_IF_AUTH_REQUIRED_SCOPES")
	setCSV(&a.ScopesSupported, "WHAT_IF_AUTH_SCOPES_SUPPORTED")
	if err := setDuration(&a.ClockSkew, "WHAT_IF_AUTH_CLOCK_SKEW"); err != nil {
		return err
	}
	if err := setDuration(&a.JWKSCacheTTL, "WHAT_IF_AUTH_JWKS_CACHE_TTL"); err != nil {
		return err
	}
	if err := setDuration(&a.IntrospectionCacheTTL, "WHAT_IF_AUTH_INTROSPECTION_CACHE_TTL"); err != nil {
		return err
	}
	if err := setBool(&a.AllowMissingExpiration, "WHAT_IF_AUTH_ALLOW_MISSING_EXPIRATION"); err != nil {
		return err
	}
	if err := setBool(&a.TrustProxyHeaders, "WHAT_IF_AUTH_TRUST_PROXY_HEADERS"); err != nil {
		return err
	}
	if err := setBool(&a.Passthrough, "WHAT_IF_AUTH_PASSTHROUGH"); err != nil {
		return err
	}
	setTrimmed(&a.PassthroughHeader, "WHAT_IF_AUTH_PASSTHROUGH_HEADER")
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
	cfg.Auth.IntrospectionClientSecret, err = loadSecret(
		cfg.Auth.IntrospectionClientSecret,
		cfg.Auth.IntrospectionClientSecretEnv,
		cfg.Auth.IntrospectionClientSecretFile,
	)
	if err != nil {
		return fmt.Errorf("auth.introspection_client_secret: %w", err)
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
	if c.MaxTotalMediaBytes <= 0 {
		c.MaxTotalMediaBytes = max(DefaultMaxTotalMediaBytes, c.MaxMediaBytes)
	}
	if c.MaxTotalMediaBytes < c.MaxMediaBytes {
		return fmt.Errorf("max_total_media_bytes (%d) must be >= max_media_bytes (%d)", c.MaxTotalMediaBytes, c.MaxMediaBytes)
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
	if err := c.normalizeMediaRoots(); err != nil {
		return err
	}
	if err := c.normalizePackDirs(); err != nil {
		return err
	}
	if c.MediaModalities != nil {
		mods, err := parseMediaModalities(c.MediaModalities)
		if err != nil {
			return err
		}
		c.MediaModalities = mods
	}
	if c.RemoteMediaTimeout.Duration <= 0 {
		c.RemoteMediaTimeout = Duration{Duration: DefaultRemoteMediaTimeout}
	}
	normHosts, err := normalizeRemoteMediaAllowHosts(c.RemoteMediaAllowHosts)
	if err != nil {
		return err
	}
	c.RemoteMediaAllowHosts = normHosts
	if c.AllowRemoteMedia && len(c.RemoteMediaAllowHosts) == 0 {
		return errors.New("allow_remote_media requires non-empty remote_media_allow_hosts")
	}
	if c.MediaUploadTTL.Duration <= 0 {
		c.MediaUploadTTL = Duration{Duration: DefaultMediaUploadTTL}
	}
	if c.MediaUploadMaxTotalBytes <= 0 {
		c.MediaUploadMaxTotalBytes = DefaultMediaUploadMaxTotalBytes
	}
	if c.MediaUploadMaxCount <= 0 {
		c.MediaUploadMaxCount = DefaultMediaUploadMaxCount
	}
	c.MediaUploadDir = strings.TrimSpace(c.MediaUploadDir)
	if c.EnableMediaUpload && c.MediaUploadMaxTotalBytes < c.MaxMediaBytes {
		return fmt.Errorf("media_upload_max_total_bytes (%d) must be >= max_media_bytes (%d)", c.MediaUploadMaxTotalBytes, c.MaxMediaBytes)
	}

	for name, tc := range c.Tiers {
		if !slices.Contains(TierOrder, name) {
			return fmt.Errorf("unknown tier %q: expected fast, accurate, or omni", name)
		}
		tc.BaseURL = strings.TrimRight(strings.TrimSpace(tc.BaseURL), "/")
		tc.Wire = strings.ToLower(strings.TrimSpace(tc.Wire))
		tc.EscalateTo = strings.ToLower(strings.TrimSpace(tc.EscalateTo))
		if tc.Wire != "" && !isValidWire(tc.Wire) {
			return fmt.Errorf("invalid wire %q for tier %s", tc.Wire, name)
		}
		if tc.MinConfidence != nil && (*tc.MinConfidence < 0 || *tc.MinConfidence > 1) {
			return fmt.Errorf("tiers.%s.min_confidence must be in [0, 1], got %g", name, *tc.MinConfidence)
		}
		if tc.EscalateMinMargin != nil && (*tc.EscalateMinMargin < 0 || *tc.EscalateMinMargin > 1) {
			return fmt.Errorf("tiers.%s.escalate_min_margin must be in [0, 1], got %g", name, *tc.EscalateMinMargin)
		}
		if tc.EscalateTo != "" {
			if !slices.Contains(TierOrder, tc.EscalateTo) {
				return fmt.Errorf("tiers.%s.escalate_to %q is not a valid tier", name, tc.EscalateTo)
			}
			if tc.EscalateTo == name {
				return fmt.Errorf("tiers.%s.escalate_to cannot reference itself", name)
			}
			if !c.HasTier(tc.EscalateTo) {
				return fmt.Errorf("tiers.%s.escalate_to target tier %q has no model configured", name, tc.EscalateTo)
			}
		}
		c.Tiers[name] = tc
	}
	if err := c.validateEscalationGraph(); err != nil {
		return err
	}
	if err := c.validateQuorums(); err != nil {
		return err
	}

	if err := c.Auth.validate(); err != nil {
		return err
	}
	c.RecordPath = strings.TrimSpace(c.RecordPath)
	c.ReplayPath = strings.TrimSpace(c.ReplayPath)
	if c.RecordPath != "" && c.ReplayPath != "" {
		return errors.New("cannot combine record and replay modes (WHAT_IF_RECORD/--record and WHAT_IF_REPLAY/--replay)")
	}
	c.Cache.Dir = strings.TrimSpace(c.Cache.Dir)
	if c.Cache.TTL.Duration < 0 {
		return fmt.Errorf("cache.ttl must be >= 0, got %s", c.Cache.TTL.Duration)
	}
	if c.Cache.TTL.Duration == 0 {
		c.Cache.TTL = Duration{Duration: DefaultCacheTTL}
	}
	if c.Cache.MaxBytes < 0 {
		return fmt.Errorf("cache.max_bytes must be >= 0, got %d", c.Cache.MaxBytes)
	}
	if c.Cache.MaxBytes == 0 {
		c.Cache.MaxBytes = DefaultCacheMaxBytes
	}
	if err := c.Telemetry.validate(); err != nil {
		return err
	}
	if err := c.Audit.validate(); err != nil {
		return err
	}
	return nil
}

func (a *AuditConfig) validate() error {
	a.Path = strings.TrimSpace(a.Path)
	if a.MaxBytes < 0 {
		return fmt.Errorf("audit.max_bytes must be >= 0, got %d", a.MaxBytes)
	}
	if a.MaxBytes == 0 {
		a.MaxBytes = DefaultAuditMaxBytes
	}
	return nil
}

func (t *TelemetryConfig) validate() error {
	t.OTLPEndpoint = strings.TrimSpace(t.OTLPEndpoint)
	if t.OTLPEndpoint == "" {
		return nil
	}
	u, err := url.Parse(t.OTLPEndpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("telemetry.otlp_endpoint must be an http/https URL with non-empty host, got %q", t.OTLPEndpoint)
	}
	t.OTLPEndpoint = strings.TrimRight(t.OTLPEndpoint, "/")
	return nil
}

var reQuorumName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

func (c *Config) validateQuorums() error {
	if len(c.Quorums) == 0 {
		return nil
	}
	names := make([]string, 0, len(c.Quorums))
	for name := range c.Quorums {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		qc := c.Quorums[name]
		if !reQuorumName.MatchString(name) {
			return fmt.Errorf("invalid quorum name %q: must match %s", name, reQuorumName.String())
		}
		if len(qc.Members) < 2 || len(qc.Members) > 5 {
			return fmt.Errorf("quorums.%s.members must contain 2 to 5 entries, got %d", name, len(qc.Members))
		}
		cleaned := make([]string, 0, len(qc.Members))
		seen := make(map[string]bool, len(qc.Members))
		for _, rawMember := range qc.Members {
			m := strings.TrimSpace(rawMember)
			if m == "" {
				return fmt.Errorf("quorums.%s.members entries must not be empty", name)
			}
			if hasQuorumPrefix(m) {
				return fmt.Errorf("quorums.%s.members cannot reference another quorum %q", name, m)
			}
			if seen[m] {
				return fmt.Errorf("quorums.%s.members contains duplicate entry %q", name, m)
			}
			seen[m] = true
			if slices.Contains(TierOrder, m) {
				if !c.HasTier(m) {
					return fmt.Errorf("quorums.%s member tier %q has no model configured", name, m)
				}
			} else {
				if len(c.AllowModels) > 0 && !slices.Contains(c.AllowModels, m) {
					return fmt.Errorf("quorums.%s member %q is not in allow_models (%s)", name, m, strings.Join(c.AllowModels, ", "))
				}
				if len(c.AllowModels) == 0 && c.LockTiers {
					return fmt.Errorf("quorums.%s member %q must be a configured tier or listed in allow_models when lock_tiers is enabled", name, m)
				}
			}
			cleaned = append(cleaned, m)
		}
		qc.Members = cleaned

		qc.MinAgreement = strings.ToLower(strings.TrimSpace(qc.MinAgreement))
		if qc.MinAgreement == "" {
			qc.MinAgreement = DefaultQuorumMinAgreement
		}
		switch qc.MinAgreement {
		case "unanimous", "majority":
		default:
			return fmt.Errorf("quorums.%s.min_agreement must be unanimous or majority, got %q", name, qc.MinAgreement)
		}
		if qc.MaxJSD != nil {
			v := *qc.MaxJSD
			if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
				return fmt.Errorf("quorums.%s.max_jsd must be in [0, 1], got %g", name, v)
			}
		}
		c.Quorums[name] = qc
	}
	return nil
}

func hasQuorumPrefix(s string) bool {
	return len(s) >= len(QuorumPrefix) && strings.EqualFold(s[:len(QuorumPrefix)], QuorumPrefix)
}

func (c Config) validateEscalationGraph() error {
	for _, start := range TierOrder {
		if _, ok := c.Tiers[start]; !ok {
			continue
		}
		visited := map[string]bool{start: true}
		cur := c.Tiers[start].EscalateTo
		for cur != "" {
			if visited[cur] {
				return fmt.Errorf("tier escalation cycle detected at %q", cur)
			}
			visited[cur] = true
			tc, ok := c.Tiers[cur]
			if !ok {
				break
			}
			cur = tc.EscalateTo
		}
	}
	return nil
}

func normalizeRemoteMediaAllowHosts(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		p := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(entry)), ".")
		if p == "" || p == "*" || p == "*." || strings.ContainsAny(p, " \t\r\n/:@\\") {
			return nil, fmt.Errorf("invalid remote_media_allow_hosts entry %q", entry)
		}
		if rest, ok := strings.CutPrefix(p, "*."); ok {
			if rest == "" || strings.Contains(rest, "*") {
				return nil, fmt.Errorf("invalid remote_media_allow_hosts wildcard %q", entry)
			}
		} else if strings.Contains(p, "*") {
			return nil, fmt.Errorf("invalid remote_media_allow_hosts wildcard %q: only leading '*.' is supported", entry)
		}
		out = append(out, p)
	}
	return out, nil
}

func (a *AuthConfig) validate() error {
	a.Resource = strings.TrimSpace(a.Resource)
	a.Issuer = strings.TrimSpace(a.Issuer)
	a.JWKSURI = strings.TrimSpace(a.JWKSURI)
	a.IntrospectionURL = strings.TrimSpace(a.IntrospectionURL)
	a.IntrospectionClientID = strings.TrimSpace(a.IntrospectionClientID)
	a.IntrospectionAuthMethod = strings.ToLower(strings.TrimSpace(a.IntrospectionAuthMethod))
	a.PassthroughHeader = strings.TrimSpace(a.PassthroughHeader)

	a.AuthorizationServers = cleanNonEmpty(a.AuthorizationServers)
	a.Audience = cleanNonEmpty(a.Audience)
	a.RequiredScopes = cleanNonEmpty(a.RequiredScopes)
	a.ScopesSupported = cleanNonEmpty(a.ScopesSupported)

	for _, pair := range []struct {
		field, val string
	}{
		{"auth.resource", a.Resource},
		{"auth.issuer", a.Issuer},
		{"auth.jwks_uri", a.JWKSURI},
		{"auth.introspection_url", a.IntrospectionURL},
	} {
		if pair.val != "" {
			if err := validateHTTPURL(pair.field, pair.val); err != nil {
				return err
			}
		}
	}
	for i, srv := range a.AuthorizationServers {
		if err := validateHTTPURL(fmt.Sprintf("auth.authorization_servers[%d]", i), srv); err != nil {
			return err
		}
	}

	if len(a.AuthorizationServers) > 0 && a.Issuer == "" && a.JWKSURI == "" && a.IntrospectionURL == "" {
		return errors.New("auth.authorization_servers requires auth.issuer, auth.jwks_uri, or auth.introspection_url")
	}

	if a.IntrospectionAuthMethod == "" {
		a.IntrospectionAuthMethod = DefaultIntrospectionAuthMethod
	}
	switch a.IntrospectionAuthMethod {
	case "client_secret_basic", "client_secret_post":
	default:
		return fmt.Errorf("invalid auth.introspection_auth_method %q: expected client_secret_basic or client_secret_post", a.IntrospectionAuthMethod)
	}

	if a.ClockSkew.Duration < 0 {
		return fmt.Errorf("auth.clock_skew must be >= 0, got %s", a.ClockSkew.Duration)
	}
	if a.JWKSCacheTTL.Duration < 0 {
		return fmt.Errorf("auth.jwks_cache_ttl must be >= 0, got %s", a.JWKSCacheTTL.Duration)
	}
	if a.IntrospectionCacheTTL.Duration < 0 {
		return fmt.Errorf("auth.introspection_cache_ttl must be >= 0, got %s", a.IntrospectionCacheTTL.Duration)
	}
	if strings.ContainsAny(a.PassthroughHeader, " \t\r\n") {
		return fmt.Errorf("invalid auth.passthrough_header %q: must not contain whitespace", a.PassthroughHeader)
	}
	return nil
}

func validateHTTPURL(field, raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid %s %q: %w", field, raw, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid %s %q: expected http or https URL with host", field, raw)
	}
	return nil
}

func cleanNonEmpty(vals []string) []string {
	if len(vals) == 0 {
		return nil
	}
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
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

func (c *Config) normalizeMediaRoots() error {
	if c.MediaRoots == nil {
		c.MediaRoots = []string{"."}
		return nil
	}
	norm, err := normalizeDirList(c.MediaRoots, "media_roots")
	if err != nil {
		return err
	}
	c.MediaRoots = norm
	return nil
}

func (c *Config) normalizePackDirs() error {
	if c.PackDirs == nil {
		return nil
	}
	norm, err := normalizeDirList(c.PackDirs, "pack_dirs")
	if err != nil {
		return err
	}
	c.PackDirs = norm
	return nil
}

func normalizeDirList(raw []string, fieldName string) ([]string, error) {
	if len(raw) == 0 {
		return raw, nil
	}
	cleaned := make([]string, 0, len(raw))
	hasNone := false
	for _, r := range raw {
		trimmed := strings.TrimSpace(r)
		if trimmed == "" {
			continue
		}
		if strings.EqualFold(trimmed, "none") {
			hasNone = true
			continue
		}
		cleaned = append(cleaned, trimmed)
	}
	switch {
	case hasNone && len(cleaned) > 0:
		return nil, fmt.Errorf(`cannot combine "none" with paths in %s`, fieldName)
	case hasNone:
		return []string{}, nil
	case len(cleaned) == 0:
		return nil, fmt.Errorf("%s contains only empty entries", fieldName)
	default:
		return cleaned, nil
	}
}

// EffectivePackDirs returns configured pack search directories (never nil).
func (c Config) EffectivePackDirs() []string {
	if c.PackDirs != nil {
		return slices.Clone(c.PackDirs)
	}
	out := make([]string, 0, 2)
	if cfgPath := DefaultConfigPath(); cfgPath != "" {
		out = append(out, filepath.Join(filepath.Dir(cfgPath), "packs"))
	}
	out = append(out, filepath.Join(".", ".what-if", "packs"))
	return out
}

func parseMediaModalities(raw []string) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	if len(raw) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]bool, len(AllMediaModalities))
	hasNone := false
	hasAll := false
	nonEmpty := 0
	for _, entry := range raw {
		tok := strings.ToLower(strings.TrimSpace(entry))
		if tok == "" {
			continue
		}
		nonEmpty++
		switch tok {
		case "none":
			hasNone = true
		case "all":
			hasAll = true
		default:
			if !slices.Contains(AllMediaModalities, tok) {
				return nil, fmt.Errorf("unknown media modality %q: expected image, audio, video, file, all, or none", entry)
			}
			seen[tok] = true
		}
	}
	if nonEmpty == 0 {
		return nil, errors.New("media_modalities contains only empty entries")
	}
	if hasNone {
		if hasAll || len(seen) > 0 {
			return nil, errors.New(`cannot combine "none" with other modalities in media_modalities`)
		}
		return []string{}, nil
	}
	if hasAll {
		return slices.Clone(AllMediaModalities), nil
	}
	out := make([]string, 0, len(seen))
	for _, mod := range AllMediaModalities {
		if seen[mod] {
			out = append(out, mod)
		}
	}
	return out, nil
}

// LocalMediaEnabled reports whether workspace filesystem paths inside media_roots are allowed.
func (c Config) LocalMediaEnabled() bool {
	return c.MediaRoots == nil || len(c.MediaRoots) > 0
}

// EffectiveMediaModalities returns the canonical enabled media modalities (never nil).
func (c Config) EffectiveMediaModalities() []string {
	if c.MediaModalities == nil {
		return slices.Clone(AllMediaModalities)
	}
	if len(c.MediaModalities) == 0 {
		return []string{}
	}
	parsed, err := parseMediaModalities(c.MediaModalities)
	if err != nil || parsed == nil {
		return []string{}
	}
	return parsed
}

// EffectiveMediaTransports returns enabled media input transports in display order (never nil).
func (c Config) EffectiveMediaTransports() []string {
	out := make([]string, 0, 3)
	if c.LocalMediaEnabled() {
		out = append(out, "local")
	}
	if c.EnableMediaUpload {
		out = append(out, "upload")
	}
	if c.AllowRemoteMedia {
		out = append(out, "remote")
	}
	return out
}

// MediaEnabled reports whether at least one media modality and one media transport are active.
func (c Config) MediaEnabled() bool {
	return len(c.EffectiveMediaModalities()) > 0 && len(c.EffectiveMediaTransports()) > 0
}

// HasTier reports whether the named semantic tier has a non-empty model configured.
func (c Config) HasTier(name string) bool {
	tc, ok := c.Tiers[name]
	return ok && strings.TrimSpace(tc.Model) != ""
}

// ConfiguredQuorumNames returns sorted configured quorum names.
func (c Config) ConfiguredQuorumNames() []string {
	if len(c.Quorums) == 0 {
		return nil
	}
	names := make([]string, 0, len(c.Quorums))
	for name := range c.Quorums {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ConfiguredQuorumTargets returns sorted "quorum:<name>" target strings.
func (c Config) ConfiguredQuorumTargets() []string {
	names := c.ConfiguredQuorumNames()
	if len(names) == 0 {
		return nil
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, QuorumPrefix+name)
	}
	return out
}

// ParseQuorumTarget checks whether requestedModel (or ModelOverride) refers to a configured "quorum:<name>".
func (c Config) ParseQuorumTarget(requestedModel string) (string, QuorumConfig, bool, error) {
	req := strings.TrimSpace(requestedModel)
	if req == "" && c.ModelOverride != "" {
		req = strings.TrimSpace(c.ModelOverride)
	}
	if !hasQuorumPrefix(req) {
		return "", QuorumConfig{}, false, nil
	}
	name := strings.TrimSpace(req[len(QuorumPrefix):])
	if name == "" {
		return "", QuorumConfig{}, true, errors.New("quorum target name must not be empty")
	}
	qc, ok := c.Quorums[name]
	if !ok {
		return "", QuorumConfig{}, true, fmt.Errorf("unknown quorum %q", name)
	}
	return name, qc, true, nil
}

// ResolveQuorumMember resolves one quorum member (tier name or allowlisted model ID).
func (c Config) ResolveQuorumMember(member string) (ResolvedTarget, error) {
	m := strings.TrimSpace(member)
	if m == "" {
		return ResolvedTarget{}, errors.New("quorum member must not be empty")
	}
	if hasQuorumPrefix(m) {
		return ResolvedTarget{}, fmt.Errorf("quorum member %q cannot reference another quorum", m)
	}
	if slices.Contains(TierOrder, m) {
		target, ok := c.resolveTierTarget(m)
		if !ok {
			return ResolvedTarget{}, fmt.Errorf("quorum member tier %q has no model configured", m)
		}
		return target, nil
	}
	if len(c.AllowModels) > 0 && !slices.Contains(c.AllowModels, m) {
		return ResolvedTarget{}, fmt.Errorf("quorum member %q is not in allow_models (%s)", m, strings.Join(c.AllowModels, ", "))
	}
	if len(c.AllowModels) == 0 && c.LockTiers {
		return ResolvedTarget{}, fmt.Errorf("quorum member %q is disallowed while lock_tiers is enabled", m)
	}
	return ResolvedTarget{
		Model:         m,
		Tier:          "",
		BaseURL:       c.BaseURL,
		APIKey:        c.APIKey,
		Wire:          c.Wire,
		MinConfidence: c.MinConfidence,
	}, nil
}

func (c Config) resolveTierTarget(name string) (ResolvedTarget, bool) {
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
		Model:             tc.Model,
		Tier:              name,
		BaseURL:           baseURL,
		APIKey:            apiKey,
		Wire:              wire,
		MinConfidence:     minConf,
		EscalateTo:        tc.EscalateTo,
		EscalateMinMargin: tc.EscalateMinMargin,
	}, true
}

// ResolveTarget selects the upstream model, endpoint, wire, and threshold for a request.
func (c Config) ResolveTarget(requestedModel string, hasAudioOrVideo bool) (ResolvedTarget, error) {
	req := strings.TrimSpace(requestedModel)
	if req == "" && c.ModelOverride != "" {
		req = strings.TrimSpace(c.ModelOverride)
	}
	if hasQuorumPrefix(req) {
		return ResolvedTarget{}, fmt.Errorf("quorum target %q is only supported for decide and what_if operations", req)
	}

	if req == "" {
		if hasAudioOrVideo {
			if target, ok := c.resolveTierTarget("omni"); ok {
				return target, nil
			}
		}
		if target, ok := c.resolveTierTarget("fast"); ok {
			return target, nil
		}
		return ResolvedTarget{}, errors.New("no default model configured: set WHAT_IF_MODEL (or tiers.fast.model) or specify a model")
	}

	if slices.Contains(TierOrder, req) {
		if target, ok := c.resolveTierTarget(req); ok {
			return target, nil
		}
		if req != "fast" {
			if target, ok := c.resolveTierTarget("fast"); ok {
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
		tierView := map[string]any{
			"model":          tc.Model,
			"base_url":       firstNonEmpty(tc.BaseURL, c.BaseURL),
			"wire":           firstNonEmpty(tc.Wire, c.Wire),
			"api_key_set":    tc.APIKey != "" || c.APIKey != "",
			"min_confidence": minConf,
		}
		if tc.EscalateTo != "" {
			tierView["escalate_to"] = tc.EscalateTo
		}
		if tc.EscalateMinMargin != nil {
			tierView["escalate_min_margin"] = *tc.EscalateMinMargin
		}
		tiers[name] = tierView
	}

	quorums := make(map[string]any, len(c.Quorums))
	for _, name := range c.ConfiguredQuorumNames() {
		qc := c.Quorums[name]
		quorums[name] = map[string]any{
			"members":            slices.Clone(qc.Members),
			"min_agreement":      qc.MinAgreement,
			"max_jsd":            qc.EffectiveMaxJSD(),
			"require_calibrated": qc.EffectiveRequireCalibrated(),
		}
	}

	vcrMode := "off"
	switch {
	case c.RecordPath != "":
		vcrMode = "record"
	case c.ReplayPath != "":
		vcrMode = "replay"
	}

	return map[string]any{
		"config_path":                  c.ConfigPath,
		"base_url":                     c.BaseURL,
		"api_key_set":                  c.APIKey != "",
		"wire":                         c.Wire,
		"min_confidence":               c.MinConfidence,
		"allow_models":                 c.AllowModels,
		"lock_tiers":                   c.LockTiers,
		"pack_dirs":                    c.EffectivePackDirs(),
		"lock_packs":                   c.LockPacks,
		"enable_spans":                 c.EnableSpans,
		"media_roots":                  c.MediaRoots,
		"local_media_enabled":          c.LocalMediaEnabled(),
		"media_modalities":             c.EffectiveMediaModalities(),
		"media_transports":             c.EffectiveMediaTransports(),
		"max_media_bytes":              c.MaxMediaBytes,
		"max_total_media_bytes":        c.MaxTotalMediaBytes,
		"max_media_count":              c.MaxMediaCount,
		"allow_remote_media":           c.AllowRemoteMedia,
		"remote_media_allow_hosts":     c.RemoteMediaAllowHosts,
		"remote_media_timeout":         c.RemoteMediaTimeout.String(),
		"enable_media_upload":          c.EnableMediaUpload,
		"media_upload_dir_set":         strings.TrimSpace(c.MediaUploadDir) != "",
		"media_upload_ttl":             c.MediaUploadTTL.String(),
		"media_upload_max_total_bytes": c.MediaUploadMaxTotalBytes,
		"media_upload_max_count":       c.MediaUploadMaxCount,
		"max_items":                    c.MaxItems,
		"max_parallel":                 c.MaxParallel,
		"timeout":                      c.Timeout.String(),
		"ffmpeg_path":                  c.FFmpegPath,
		"server_token_set":             c.ServerToken != "",
		"vcr_mode":                     vcrMode,
		"cache": map[string]any{
			"enabled":   c.Cache.Enabled && !c.NoCache,
			"dir_set":   strings.TrimSpace(c.Cache.Dir) != "",
			"ttl":       c.Cache.TTL.String(),
			"max_bytes": c.Cache.MaxBytes,
		},
		"telemetry": map[string]any{
			"metrics_enabled":       c.Telemetry.MetricsEnabled,
			"metrics_public":        c.Telemetry.MetricsPublic,
			"otlp_enabled":          strings.TrimSpace(c.Telemetry.OTLPEndpoint) != "",
			"otlp_endpoint":         redactURLCredentials(c.Telemetry.OTLPEndpoint),
			"propagate_traceparent": c.Telemetry.PropagateTraceparent,
		},
		"audit": map[string]any{
			"enabled":      strings.TrimSpace(c.Audit.Path) != "",
			"dest":         redactedAuditDest(c.Audit.Path),
			"max_bytes":    c.Audit.MaxBytes,
			"include_text": c.Audit.IncludeText,
		},
		"auth": map[string]any{
			"oauth_enabled":             c.Auth.OAuthEnabled(),
			"resource":                  c.Auth.Resource,
			"issuer":                    c.Auth.Issuer,
			"authorization_servers":     c.Auth.AuthorizationServers,
			"jwks_uri":                  c.Auth.JWKSURI,
			"introspection_url":         c.Auth.IntrospectionURL,
			"introspection_client_id":   c.Auth.IntrospectionClientID,
			"introspection_secret_set":  c.Auth.IntrospectionClientSecret != "",
			"introspection_auth_method": c.Auth.IntrospectionAuthMethod,
			"audience":                  c.Auth.Audience,
			"required_scopes":           c.Auth.RequiredScopes,
			"scopes_supported":          c.Auth.ScopesSupported,
			"clock_skew":                c.Auth.ClockSkew.String(),
			"jwks_cache_ttl":            c.Auth.JWKSCacheTTL.String(),
			"introspection_cache_ttl":   c.Auth.IntrospectionCacheTTL.String(),
			"allow_missing_expiration":  c.Auth.AllowMissingExpiration,
			"trust_proxy_headers":       c.Auth.TrustProxyHeaders,
			"passthrough":               c.Auth.Passthrough,
			"passthrough_header":        c.Auth.EffectivePassthroughHeader(strings.TrimSpace(c.ServerToken) != "" || c.Auth.OAuthEnabled()),
		},
		"tiers":   tiers,
		"quorums": quorums,
	}
}

// SanitizeError formats err while replacing configured credentials with [REDACTED].
func (c Config) SanitizeError(err error) string {
	return c.SanitizeErrorWith(err)
}

// SanitizeErrorWith formats err while replacing configured and per-request secrets with [REDACTED].
func (c Config) SanitizeErrorWith(err error, extraSecrets ...string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	for _, secret := range c.collectSecrets() {
		msg = strings.ReplaceAll(msg, secret, "[REDACTED]")
	}
	for _, secret := range extraSecrets {
		if secret != "" {
			msg = strings.ReplaceAll(msg, secret, "[REDACTED]")
		}
		if trimmed := strings.TrimSpace(secret); trimmed != "" && trimmed != secret {
			msg = strings.ReplaceAll(msg, trimmed, "[REDACTED]")
		}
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
	add(c.Auth.IntrospectionClientSecret)
	for _, tc := range c.Tiers {
		add(tc.APIKey)
	}
	if u, err := url.Parse(c.Telemetry.OTLPEndpoint); err == nil && u.User != nil {
		if pw, ok := u.User.Password(); ok {
			add(pw)
		}
	}
	return out
}

func redactURLCredentials(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	u.User = nil
	return u.String()
}

func redactedAuditDest(raw string) string {
	trimmed := strings.TrimSpace(raw)
	switch {
	case trimmed == "":
		return "off"
	case strings.EqualFold(trimmed, "stderr"):
		return "stderr"
	default:
		return "file"
	}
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
