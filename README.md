# what-if

**Probabilities your code can branch on.** A [Roundhouse](https://roundhouse.is) project.

[Website](https://what-if.roundhouse.is/) · [Docs](https://what-if.roundhouse.is/docs/) · [Releases](https://github.com/roundhouse-is/what-if/releases)

`what-if` is a single static Go binary providing an omni-modal Model Context Protocol (MCP) server and developer CLI for System One (`POST /v1/systemone`), OpenAI Decisions (`POST /v1/decisions`), and rerank (`POST /v1/rerank`) endpoints. It treats decision models as bounded sensors: callers pass raw evidence, local media paths, and atomic typed questions, and receive calibrated probabilities, top-two margins, and abstention flags.

It sends standard HTTP requests (`Authorization: Bearer <key>`) with zero vendor-specific request headers, working out of the box with Roundhouse, `llama.cpp`, `vLLM`, FastFlowLM, TypeSafe, OpenAI, OpenRouter, and Liquid AI.

## Tools

| Tool | Purpose |
|---|---|
| `decide` | Evaluate one state (plus optional image, audio, video, or PDF paths) or a batch of `items` against `noul`, `choice`, and `score` questions in one pass |
| `what_if` | Evaluate 2 to 16 counterfactual scenarios against one shared rubric in parallel and report score deltas and choice flips |
| `rerank` | Rank candidate passages via `POST /v1/rerank`, falling back to chunked `noul` checks on endpoints without native rerank |
| `list_deciders` | Show configured semantic tiers (`fast`, `accurate`, `omni`) and live upstream decision models |

The server also advertises the bundled `what-if` Agent Skill (`skill://what-if/SKILL.md`) via the `io.modelcontextprotocol/skills` extension (`skills/list`, `skills/get`, `resources/directory/read`) and standard MCP resources (`resources/read`), and `what-if init --skill --write` installs the same embedded skill into `.agents/skills/what-if` (or `--output <dir>`) for hosts that discover skills from disk.

## Install

```bash
go install github.com/roundhouse-is/what-if/cmd/what-if@latest
```

Prebuilt binaries for Linux, macOS, and Windows are on [GitHub Releases](https://github.com/roundhouse-is/what-if/releases). Container images are `ghcr.io/roundhouse-is/what-if:latest` (scratch, non-root) and `ghcr.io/roundhouse-is/what-if:omni` (Alpine with `ffmpeg`).

## Quickstart

### MCP (`stdio`)

```bash
export WHAT_IF_BASE_URL="http://127.0.0.1:7700"
export WHAT_IF_API_KEY="$RH_KEY"
export WHAT_IF_MODEL="clef-flash"
export WHAT_IF_MODEL_OMNI="clef-omni"

what-if mcp
```

### MCP (Streamable HTTP)

```bash
what-if serve --listen 127.0.0.1:8790
# Endpoint: http://127.0.0.1:8790/_/mcp
```

In HTTP mode, require a static server token (`WHAT_IF_SERVER_TOKEN`) or OAuth 2.1 (JWKS or RFC 7662 introspection), and optionally let each caller pass through their own upstream key. See [HTTP auth composition](docs/reference/configuration.md#http-auth-composition).

### Developer CLI

```bash
what-if ask \
  --state "Payouts have been failing for 3 days." \
  --noul "urgent=Does the sender need an answer today?" \
  --choice "team=Which team owns this?|billing:Payments and invoices,technical:Bugs and outages,other:Anything else"
```

## Build from source

```bash
make build        # static binary -> bin/what-if
make image        # lightweight scratch runtime image (< 11 MB)
make image/omni   # Alpine + ffmpeg omni runtime image
make site/build   # landing page + rendered OKF docs -> site/dist
```

Cloudflare Workers Builds runs `make site/build` and deploys the site from `main`; see `docs/contribution/development.md`.

## Documentation

Read the docs at [what-if.roundhouse.is/docs](https://what-if.roundhouse.is/docs/). The source in `docs/` is an Open Knowledge Format (OKF v0.2) bundle; start with `docs/overview.md`, `docs/reference/mcp-tools.md`, and `docs/usage/quickstart.md`.

## License

Apache License 2.0. See [LICENSE](LICENSE).
