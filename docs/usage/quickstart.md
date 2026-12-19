---
type: Guide
title: Quickstart
description: Connect what-if to an MCP client, local llama.cpp or Roundhouse gateway, or terminal workflow.
status: stable
tags: [guide, quickstart, mcp, cli]
---

# Quickstart

Install the binary, point it at your model endpoint, and run your first probability check from the terminal or an MCP client.

## Prerequisites

- An upstream decision endpoint (`Roundhouse`, `llama.cpp`, `vLLM`, FastFlowLM, TypeSafe, OpenAI, OpenRouter, or Liquid AI).
- Optional: `ffmpeg` on `PATH` if you pass compressed audio files (`.mp3`, `.m4a`, `.ogg`, `.flac`) instead of `.wav`.

## 1. Install and verify connectivity

Install the static CLI/MCP binary with Go (or grab a prebuilt archive for Linux, macOS, or Windows from [GitHub Releases](https://github.com/roundhouse-is/what-if/releases)):

```bash
go install github.com/roundhouse-is/what-if/cmd/what-if@latest
```

Set your endpoint URL, API key, and default model, then check that everything resolves cleanly:

```bash
export WHAT_IF_BASE_URL="http://127.0.0.1:7700"
export WHAT_IF_API_KEY="$RH_KEY"
export WHAT_IF_MODEL="clef-flash"

what-if doctor
```

> [!TIP]
> Run `what-if doctor` whenever you change config or move machines. It verifies config precedence, `media_roots`, `ffmpeg` availability, and live upstream model discovery without sending any evaluation data.

## 2. Run your first check from the CLI

Ask `noul` (yes/no), `choice` (one label from a list), and `score` (ordered rating) questions in one pass:

```bash
what-if ask \
  --state "Card charged twice for March invoice." \
  --noul "urgent=Does the customer require a response today?" \
  --choice "team=Route the ticket|billing:Invoices and charges,support:Product help,other:Anything else" \
  --score "tone=Assess politeness|rude,neutral,polite"
```

Sample output:

```text
model=clef-flash  tier=fast  calibrated=true  tokens=64  latency=2.4ms
ID      TYPE    ANSWER           CONFIDENCE  UNCERTAIN
urgent  noul    true (p=0.935)   0.870       false
team    choice  billing          0.910       false
tone    score   neutral (1.120)  0.880       false
```

How to read the output:

- **`p=0.935`**: The raw probability that `urgent` is `true` (closer to `1.0` means more likely `true`; closer to `0.0` means `false`).
- **`CONFIDENCE 0.870`**: Certainty score in `[0, 1]`. For `noul`, `confidence = |2p - 1|`, measuring how far the answer sits from a 50/50 coin flip.
- **`UNCERTAIN false`**: Confidence cleared your configured threshold. When an answer falls below `min_confidence`, `uncertain` flips to `true` so your script or agent knows not to guess.

## 3. Connect via MCP (`stdio`)

Generate a secret-free MCP config for your client with `what-if init` (supports `claude-code`, `claude-desktop`, `opencode`, `cursor`, `codex`, `mcp-json`, and `config-toml`), or add the `mcpServers` block directly:

```bash
what-if init --client claude-code --write
```

Or configure `mcpServers` manually (`what-if init` writes `"${WHAT_IF_API_KEY}"` env-var references automatically):

```json
{
  "mcpServers": {
    "what-if": {
      "command": "what-if",
      "args": ["mcp"],
      "env": {
        "WHAT_IF_BASE_URL": "http://127.0.0.1:7700",
        "WHAT_IF_API_KEY": "your-api-key",
        "WHAT_IF_MODEL": "clef-flash",
        "WHAT_IF_MODEL_OMNI": "clef-omni"
      }
    }
  }
}
```

### Agent Skill discovery

Hosts that load skills from disk (or lazy-load MCP tool schemas) do not see MCP tool descriptions until after selecting `what-if`. Install the embedded skill into a local skills directory so the trigger rules stay available from the start of a session:

```bash
# Project-local skill directory (.agents/skills/what-if)
what-if init --skill --write

# User-wide skill directory
what-if init --skill --write --output ~/.agents/skills/what-if
```

Omit `--write` to print `SKILL.md` to `stdout`; pass `--force` to overwrite existing files (saving `0600` `.bak` backups).

> [!NOTE]
> MCP clients that support the `io.modelcontextprotocol/skills` extension (`directoryRead: true`) can load `what-if` guidance directly from the binary with zero local file setup.

`what-if` embeds its Agent Skill inside the compiled binary and exposes it via standard MCP resources and `skills/*` calls:

- Canonical skill URI: `skill://what-if/SKILL.md` (`text/markdown`)
- Progressive disclosure references (fetched on demand): `skill://what-if/references/packs-and-quorums.md` and `skill://what-if/references/cli-workflows.md`
- Discovery methods: `skills/list`, `skills/get`, `resources/list`, `resources/read`, and `resources/directory/read` (`skill://what-if`)

## 4. Run as an HTTP service or container

Run Streamable HTTP mode when sharing one `what-if` gateway across clients or remote hosts:

```bash
# Static bearer guard
WHAT_IF_SERVER_TOKEN="$MCP_GATEWAY_TOKEN" \
  what-if serve --listen 127.0.0.1:8790

# OAuth 2.1 Resource Server (JWKS / RFC 7662) + caller upstream key pass-through
WHAT_IF_AUTH_ISSUER="https://idp.example.com" \
WHAT_IF_AUTH_REQUIRED_SCOPES="decide:read" \
WHAT_IF_AUTH_PASSTHROUGH=true \
  what-if serve --listen 127.0.0.1:8790
```

Or run the published non-root container (`latest` scratch is `< 11 MB`; `omni` adds Alpine + `ffmpeg` for non-WAV audio):

```bash
# Minimal scratch runtime (< 11 MB, non-root UID 65532)
podman run --rm -p 8790:8790 \
  -e WHAT_IF_BASE_URL=http://host.containers.internal:7700 \
  -e WHAT_IF_API_KEY="$RH_KEY" \
  -e WHAT_IF_SERVER_TOKEN="$MCP_GATEWAY_TOKEN" \
  -v "$PWD:/work:ro" -e WHAT_IF_MEDIA_ROOTS=/work \
  ghcr.io/roundhouse-is/what-if:latest

# Omni runtime (Alpine + ffmpeg for non-WAV audio normalization)
podman run --rm -p 8790:8790 \
  -e WHAT_IF_BASE_URL=http://host.containers.internal:7700 \
  -e WHAT_IF_API_KEY="$RH_KEY" \
  ghcr.io/roundhouse-is/what-if:omni
```

> [!IMPORTANT]
> Always set `WHAT_IF_SERVER_TOKEN` or `[auth]` (OAuth 2.1) when binding beyond loopback. Non-loopback startups with unauthenticated ephemeral media uploads are refused by default.

| HTTP surface | Details |
|---|---|
| **MCP endpoint** | `http://127.0.0.1:8790/_/mcp` |
| **Liveness check** | `http://127.0.0.1:8790/healthz` |
| **Ephemeral media uploads** | When `WHAT_IF_ENABLE_MEDIA_UPLOAD=true`: `POST /_/media` (raw binary or `multipart/form-data` `file` field, returns `{"uri":"media://<id>",...}`) and `DELETE /_/media/{id}` behind inbound auth. External session sandboxes such as `agentfs mount` can also be exposed directly via `WHAT_IF_MEDIA_ROOTS`. |
| **Remote presigned URLs** | Set `WHAT_IF_ALLOW_REMOTE_MEDIA=true` and `WHAT_IF_REMOTE_MEDIA_ALLOW_HOSTS="cdn.example.com"` to permit SSRF-checked `https://` URLs in `media[]`. |
| **OAuth 2.1 metadata** | RFC 9728 Protected Resource Metadata when OAuth is enabled: `/.well-known/oauth-protected-resource` and `/.well-known/oauth-protected-resource/_/mcp`. |
| **Key pass-through** | With both inbound auth (`server_token` or `[auth]`) and `WHAT_IF_AUTH_PASSTHROUGH=true`, clients send their MCP token in `Authorization: Bearer ...` and their upstream API key in `X-Upstream-API-Key`. With pass-through alone, callers send their upstream key in `Authorization: Bearer ...`. |

See [Integrations and hooks](integrations.md) to wire Decision Packs and safety hooks, [Question design](question-design.md) for phrasing and threshold rules, and [Usage examples and demos](examples.md) for tier cascading, `compare`, `filter`, `--span`, quorums, `eval`, `lint`, VCR cassettes, and telemetry examples.
