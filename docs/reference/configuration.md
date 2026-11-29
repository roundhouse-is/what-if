---
type: Reference
title: Configuration reference
description: Configuration file schema, environment variable overrides, tier resolution, and media policy settings.
status: stable
tags: [reference, config, env, toml]
---

# Configuration reference

Settings resolve in order: CLI flags, then `WHAT_IF_*` environment variables, then `${XDG_CONFIG_HOME:-~/.config}/what-if/config.toml` (or `--config`), then built-in defaults.

## Environment variables

| Variable | Default | Purpose |
|---|---|---|
| `WHAT_IF_CONFIG` | empty | Explicit TOML config file path (overrides XDG default) |
| `WHAT_IF_BASE_URL` | `http://127.0.0.1:7700` | Upstream API base URL |
| `WHAT_IF_API_KEY` | empty | Bearer token (`Authorization: Bearer <key>`) |
| `WHAT_IF_API_KEY_FILE` | empty | Path to file containing bearer token |
| `WHAT_IF_WIRE` | `auto` | `auto`, `systemone`, `openai`, `openrouter`, or `liquid` |
| `WHAT_IF_MODEL` | empty | Default / `fast` tier model (`WHAT_IF_MODEL_FAST` alias) |
| `WHAT_IF_MODEL_ACCURATE` | empty | `accurate` tier model |
| `WHAT_IF_MODEL_OMNI` | empty | `omni` tier model (auto-selected for audio/video) |
| `WHAT_IF_MIN_CONFIDENCE` | `0.0` | Default abstention threshold (`[0, 1]`) |
| `WHAT_IF_ALLOW_MODELS` | empty | Comma-separated allowlist for raw model overrides |
| `WHAT_IF_LOCK_TIERS` | `false` | Restrict tool schemas and calls to configured tiers only |
| `WHAT_IF_ENABLE_SPANS` | `false` | Enable `span` / `roundhouse.span` question support |
| `WHAT_IF_MEDIA_ROOTS` | `$PWD` | Path-separator-delimited allowlist for local media files |
| `WHAT_IF_FFMPEG_PATH` | `ffmpeg` | Path or binary name for non-WAV audio transcoding |
| `WHAT_IF_FFMPEG_TIMEOUT` | `30s` | Maximum runtime per `ffmpeg` transcode invocation |
| `WHAT_IF_SERVER_TOKEN` | empty | Optional bearer token guarding HTTP `/_/mcp` |
| `WHAT_IF_TIMEOUT` | `60s` | Per-request upstream HTTP timeout |

## Example `config.toml`

```toml
base_url = "http://127.0.0.1:7700"
api_key_env = "RH_KEY"
wire = "auto"
lock_tiers = false
media_roots = ["."]
max_media_bytes = 26214400
max_media_count = 8
max_items = 200
max_parallel = 8
ffmpeg_path = "ffmpeg"
ffmpeg_timeout = "30s"
server_token_env = "WHAT_IF_SERVER_TOKEN"
# server_token_file = "/run/secrets/mcp_token"

[tiers.fast]
model = "clef-flash"
min_confidence = 0.70

[tiers.accurate]
model = "clef-27b"
min_confidence = 0.75

[tiers.omni]
model = "clef-omni"
min_confidence = 0.70
```

Each `[tiers.<name>]` section may override `base_url`, `api_key`, `api_key_env`, `api_key_file`, `wire`, and `min_confidence` independently for heterogeneous backends.
