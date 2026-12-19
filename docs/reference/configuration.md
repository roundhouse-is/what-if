---
type: Reference
title: Configuration reference
description: Configuration file schema, environment variable overrides, tier resolution, and media policy settings.
status: stable
tags: [reference, config, env, toml]
---

# Configuration reference

Settings resolve in order: CLI flags, then `WHAT_IF_*` environment variables, then `${XDG_CONFIG_HOME:-~/.config}/what-if/config.toml` on Linux/macOS or `%AppData%\what-if\config.toml` on Windows (honoring `XDG_CONFIG_HOME` when set, or `--config`), then built-in defaults.

> [!TIP]
> **Minimal setup:** For most local runs, only `WHAT_IF_BASE_URL`, `WHAT_IF_API_KEY`, and `WHAT_IF_MODEL` are needed. Run `what-if init --client config-toml` to print a clean starter `config.toml`, then verify it with `what-if doctor`.

## Environment variables

### Core and model tiers

| Variable | Default | Purpose |
|---|---|---|
| `WHAT_IF_CONFIG` | empty | Explicit TOML config file path (overrides default platform config path) |
| `WHAT_IF_BASE_URL` | `http://127.0.0.1:7700` | Upstream API base URL |
| `WHAT_IF_API_KEY` | empty | Bearer token (`Authorization: Bearer <key>`) |
| `WHAT_IF_API_KEY_FILE` | empty | Path to file containing bearer token |
| `WHAT_IF_WIRE` | `auto` | `auto`, `systemone`, `openai`, `openrouter`, or `liquid` |
| `WHAT_IF_MODEL` | empty | Default / `fast` tier model (`WHAT_IF_MODEL_FAST` alias) |
| `WHAT_IF_MODEL_ACCURATE` | empty | `accurate` tier model |
| `WHAT_IF_MODEL_OMNI` | empty | `omni` tier model (auto-selected for audio/video) |
| `WHAT_IF_ESCALATE_TO` | empty | Target tier for opt-in `fast` tier cascading (e.g. `accurate`) |
| `WHAT_IF_ESCALATE_MIN_MARGIN` | empty | Choice `top2_margin` floor in `[0, 1]` triggering `fast` tier cascading |
| `WHAT_IF_MIN_CONFIDENCE` | `0.0` | Default abstention threshold (`[0, 1]`) |
| `WHAT_IF_ALLOW_MODELS` | empty | Comma-separated allowlist for raw model overrides |
| `WHAT_IF_LOCK_TIERS` | `false` | Restrict tool schemas and calls to configured tiers only |
| `WHAT_IF_MAX_ITEMS` | `200` | Maximum batch `items` entries per `decide` call |
| `WHAT_IF_MAX_PARALLEL` | `8` | Maximum concurrent upstream requests in batch `items` and `what_if` |
| `WHAT_IF_TIMEOUT` | `60s` | Per-request upstream HTTP timeout |

### Decision packs and spans

| Variable | Default | Purpose |
|---|---|---|
| `WHAT_IF_PACK_DIRS` | OS config `packs`, `./.what-if/packs` | OS path-list of `.toml`/`.json` Decision Pack directories (`none` or `[]` disables) |
| `WHAT_IF_LOCK_PACKS` | `false` | Restrict `decide` and `what_if` schemas and calls to loaded Decision Packs only |
| `WHAT_IF_ENABLE_SPANS` | `false` | Enable `span` / `roundhouse.span` question support |

### Media and uploads

| Variable | Default | Purpose |
|---|---|---|
| `WHAT_IF_MEDIA_ROOTS` | `$PWD` | OS path-list allowlist (`:` on Unix, `;` on Windows) for local media files; set to `none` (or TOML `[]`) to disable local paths |
| `WHAT_IF_MEDIA_MODALITIES` | `image,audio,video,file` | Comma-separated subset of `image,audio,video,file`, `all`, or `none` (text-only) |
| `WHAT_IF_MAX_MEDIA_BYTES` | `26214400` | Maximum bytes per media file, remote fetch, or uploaded artifact (`25 MiB`) |
| `WHAT_IF_MAX_TOTAL_MEDIA_BYTES` | `52428800` | Maximum cumulative media payload bytes per call across all transports (`50 MiB`; must be `>= max_media_bytes`) |
| `WHAT_IF_MAX_MEDIA_COUNT` | `8` | Maximum media attachments per `decide` or scenario call |
| `WHAT_IF_ALLOW_REMOTE_MEDIA` | `false` | Opt-in allowlisted `https://` remote media fetching with SSRF protection |
| `WHAT_IF_REMOTE_MEDIA_ALLOW_HOSTS` | empty | Comma-separated hostnames or `*.suffix` patterns allowed when `allow_remote_media = true` |
| `WHAT_IF_REMOTE_MEDIA_TIMEOUT` | `15s` | HTTP timeout for allowlisted remote media fetches |
| `WHAT_IF_ENABLE_MEDIA_UPLOAD` | `false` | Opt-in `POST /_/media` and `DELETE /_/media/{id}` ephemeral `media://<id>` uploads |
| `WHAT_IF_MEDIA_UPLOAD_DIR` | system temp dir | Backing directory for `os.OpenRoot` upload storage |
| `WHAT_IF_MEDIA_UPLOAD_TTL` | `15m` | Expiration lifetime for uploaded `media://<id>` artifacts |
| `WHAT_IF_MEDIA_UPLOAD_MAX_TOTAL_BYTES` | `268435456` | Total active byte cap across ephemeral uploads (`256 MiB`) |
| `WHAT_IF_MEDIA_UPLOAD_MAX_COUNT` | `128` | Maximum active uploaded artifacts |
| `WHAT_IF_FFMPEG_PATH` | `ffmpeg` | Path or binary name for non-WAV audio transcoding |
| `WHAT_IF_FFMPEG_TIMEOUT` | `15s` | Maximum runtime per `ffmpeg` transcode invocation |

### HTTP server and OAuth 2.1

| Variable | Default | Purpose |
|---|---|---|
| `WHAT_IF_SERVER_TOKEN` | empty | Optional bearer token guarding HTTP `/_/mcp` |
| `WHAT_IF_SERVER_TOKEN_FILE` | empty | Path to file containing HTTP `/_/mcp` static bearer token |
| `WHAT_IF_AUTH_RESOURCE` | empty | Explicit RFC 9728 `resource` URL (defaults from request host when unset) |
| `WHAT_IF_AUTH_TRUST_PROXY_HEADERS` | `false` | Trust `X-Forwarded-Proto: https` when deriving RFC 9728 OAuth resource URLs (set only behind a trusted reverse proxy) |
| `WHAT_IF_AUTH_ISSUER` | empty | Expected `iss` claim and RFC 8414 / OIDC discovery base URL |
| `WHAT_IF_AUTH_AUTHORIZATION_SERVERS` | empty | Comma-separated Authorization Server URLs advertised in RFC 9728 metadata |
| `WHAT_IF_AUTH_JWKS_URI` | empty | Explicit JWKS endpoint for local asymmetric JWT verification (`RS*`/`PS*`/`ES*`/`EdDSA`) |
| `WHAT_IF_AUTH_INTROSPECTION_URL` | empty | RFC 7662 token introspection endpoint for opaque tokens |
| `WHAT_IF_AUTH_INTROSPECTION_CLIENT_ID` | empty | Client ID authenticating introspection calls |
| `WHAT_IF_AUTH_INTROSPECTION_CLIENT_SECRET` | empty | Client secret authenticating introspection calls |
| `WHAT_IF_AUTH_INTROSPECTION_CLIENT_SECRET_FILE` | empty | Path to file containing introspection client secret |
| `WHAT_IF_AUTH_INTROSPECTION_AUTH_METHOD` | `client_secret_basic` | Introspection client auth: `client_secret_basic` or `client_secret_post` |
| `WHAT_IF_AUTH_AUDIENCE` | empty | Comma-separated accepted `aud` values (defaults to `auth.resource` when set) |
| `WHAT_IF_AUTH_REQUIRED_SCOPES` | empty | Comma-separated scopes required on inbound bearer tokens |
| `WHAT_IF_AUTH_SCOPES_SUPPORTED` | empty | Comma-separated scopes advertised in RFC 9728 metadata |
| `WHAT_IF_AUTH_CLOCK_SKEW` | `30s` | Allowed `exp`/`nbf` clock skew tolerance |
| `WHAT_IF_AUTH_JWKS_CACHE_TTL` | `15m` | In-memory JWKS cache TTL (`0s` disables caching) |
| `WHAT_IF_AUTH_INTROSPECTION_CACHE_TTL` | `30s` | Positive introspection cache TTL (`0s` disables caching) |
| `WHAT_IF_AUTH_ALLOW_MISSING_EXPIRATION` | `false` | Allow verified tokens that omit an `exp` claim |
| `WHAT_IF_AUTH_PASSTHROUGH` | `false` | Forward caller-supplied upstream API keys from HTTP MCP requests |
| `WHAT_IF_AUTH_PASSTHROUGH_HEADER` | empty | Override pass-through header (default: `X-Upstream-API-Key` with A/B, `Authorization` standalone) |

### VCR, cache, telemetry, and audit

| Variable | Default | Purpose |
|---|---|---|
| `WHAT_IF_RECORD` | empty | JSONL VCR cassette path to record normalized wire replies |
| `WHAT_IF_REPLAY` | empty | JSONL VCR cassette path for offline deterministic replay |
| `WHAT_IF_CACHE_ENABLED` | `false` | Enable `os.OpenRoot` content-addressed local disk cache for calibrated wire replies |
| `WHAT_IF_CACHE_DIR` | user cache dir | Override local disk cache directory (defaults to `<UserCacheDir>/what-if/cache`) |
| `WHAT_IF_CACHE_TTL` | `24h` | Entry expiration TTL for local disk wire cache (`> 0`) |
| `WHAT_IF_CACHE_MAX_BYTES` | `268435456` | Maximum disk cache budget in bytes (`256 MiB`) before oldest eviction |
| `WHAT_IF_METRICS_ENABLED` | `false` | Enable Prometheus `GET /_/metrics` endpoint in `what-if serve` |
| `WHAT_IF_METRICS_PUBLIC` | `false` | Allow unauthenticated `GET /_/metrics` scrapes even when HTTP auth is enabled |
| `WHAT_IF_OTLP_ENDPOINT` | empty | Optional OTLP/HTTP JSON collector base URL (`http://` or `https://`; appends `/v1/traces`) |
| `WHAT_IF_PROPAGATE_TRACEPARENT` | `false` | Emit W3C `Traceparent` headers on outbound upstream HTTP calls |
| `WHAT_IF_AUDIT_PATH` | empty | Opt-in append-only NDJSON audit ledger path (`0600` file or `"stderr"`) |
| `WHAT_IF_AUDIT_MAX_BYTES` | `104857600` | Maximum audit ledger bytes (`100 MiB`) before rotating to `<path>.1` |
| `WHAT_IF_AUDIT_INCLUDE_TEXT` | `false` | Retain raw `state`, `query`, `documents`, and `spans[].text` in audit entries |

## Example `config.toml`

```toml
base_url = "http://127.0.0.1:7700"
api_key_env = "RH_KEY"
wire = "auto"
lock_tiers = false
lock_packs = false
# pack_dirs = ["./.what-if/packs"]
media_roots = ["."]
# media_roots = [] # or ["none"] to disable local filesystem media paths on remote HTTP servers
media_modalities = ["image", "audio", "video", "file"]
# media_modalities = [] # or ["none"] for text-only deployments
max_media_bytes = 26214400
max_total_media_bytes = 52428800
max_media_count = 8
allow_remote_media = false
remote_media_allow_hosts = ["assets.example.com", "*.cdn.example.com"]
remote_media_timeout = "15s"
enable_media_upload = false
media_upload_ttl = "15m"
media_upload_max_total_bytes = 268435456
media_upload_max_count = 128
max_items = 200
max_parallel = 8
ffmpeg_path = "ffmpeg"
ffmpeg_timeout = "15s"
server_token_env = "WHAT_IF_SERVER_TOKEN"
# server_token_file = "/run/secrets/mcp_token"

[tiers.fast]
model = "clef-flash"
min_confidence = 0.70
# escalate_to = "accurate"
# escalate_min_margin = 0.15

[tiers.accurate]
model = "clef-27b"
min_confidence = 0.75

[tiers.omni]
model = "clef-omni"
min_confidence = 0.70

[quorums.deploy_gate]
members = ["fast", "accurate"]
min_agreement = "unanimous"
max_jsd = 0.15
require_calibrated = true

[auth]
resource = "https://mcp.example.com/_/mcp"
issuer = "https://idp.example.com"
jwks_uri = "https://idp.example.com/.well-known/jwks.json"
introspection_url = "https://idp.example.com/oauth2/introspect"
introspection_client_id = "what-if-rs"
introspection_client_secret_env = "WHAT_IF_AUTH_INTROSPECTION_CLIENT_SECRET"
required_scopes = ["decide:read"]
passthrough = true
# passthrough_header = "X-Upstream-API-Key"

[cache]
enabled = false
# dir = "/var/cache/what-if"
ttl = "24h"
max_bytes = 268435456

[telemetry]
metrics_enabled = false
metrics_public = false
# otlp_endpoint = "http://127.0.0.1:4318"
propagate_traceparent = false

[audit]
# path = "/var/log/what-if/decision-audit.jsonl" # or "stderr"
max_bytes = 104857600
include_text = false
```

Each `[tiers.<name>]` section may override `base_url`, `api_key`, `api_key_env`, `api_key_file`, `wire`, `min_confidence`, `escalate_to`, and `escalate_min_margin` independently for heterogeneous backends. Cycles and self-references in `escalate_to` are rejected on load.

Each `[quorums.<name>]` section registers an opt-in parallel ensemble target referenced as `model = "quorum:<name>"` in `decide` and `what_if`:

- `members`: 2 to 5 distinct configured tiers or allowlisted model IDs (nested `quorum:` references are rejected; when `lock_tiers = true`, non-tier members must appear in `allow_models`).
- `min_agreement`: `"unanimous"` (default; fails closed if any member errors or disagrees) or `"majority"` (tolerates partial failure as long as `floor(K/2)+1` members succeed and agree).
- `max_jsd`: ceiling in `[0, 1]` on base-2 normalized Jensen-Shannon divergence (default `0.15`); exceeding it flips `uncertain: true`.
- `require_calibrated`: default `true`; forces `uncertain: true` and warns `quorum_uncalibrated_member` if any member omits calibration.

When `telemetry.metrics_enabled = true`, `GET /_/metrics` shares the same inbound auth middleware as `/_/mcp` unless `telemetry.metrics_public = true`.

## HTTP auth composition

| Enabled Modes | Inbound Check on `/_/mcp` | Metadata Endpoints | Upstream Key Source |
|---|---|---|---|
| **Static (`server_token`)** | Constant-time `Authorization: Bearer` | None | Configured `api_key` |
| **OAuth 2.1 (`auth.*`)** | JWKS/JWT + RFC 7662 + static `server_token` (if set) | `/.well-known/oauth-protected-resource` and `/.well-known/oauth-protected-resource/_/mcp` | Configured `api_key` |
| **Pass-through (`auth.passthrough`)** | Standalone: requires `Authorization: Bearer <key>` (unless custom header set); binds session to hashed key | None unless OAuth is also enabled | Caller header (`X-Upstream-API-Key` when static/OAuth is active, `Authorization` standalone) for default `base_url` calls only |
