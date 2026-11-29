# what-if

**Probabilities your code can branch on.** A [Roundhouse](https://roundhouse.is) project.

`what-if` is a single static Go binary providing an omni-modal Model Context Protocol (MCP) server and developer CLI for System One (`POST /v1/systemone`), OpenAI Decisions (`POST /v1/decisions`), and rerank (`POST /v1/rerank`) endpoints. It treats decision models as bounded sensors: callers pass raw evidence, local media paths, and atomic typed questions, and receive calibrated probabilities, top-two margins, and abstention flags.

It sends standard HTTP requests (`Authorization: Bearer <key>`) with zero vendor-specific request headers, working out of the box with Roundhouse, `llama.cpp`, `vLLM`, FastFlowLM, TypeSafe, OpenAI, OpenRouter, and Liquid AI.

## Tools

| Tool | Purpose |
|---|---|
| `decide` | Evaluate one state (plus optional image, audio, video, or PDF paths) or a batch of `items` against `noul`, `choice`, and `score` questions in one pass |
| `what_if` | Evaluate 2 to 16 counterfactual scenarios against one shared rubric in parallel and report score deltas and choice flips |
| `rerank` | Rank candidate passages via `POST /v1/rerank`, falling back to chunked `noul` checks on endpoints without native rerank |
| `list_deciders` | Show configured semantic tiers (`fast`, `accurate`, `omni`) and live upstream decision models |

The server also advertises the bundled `what-if` Agent Skill (`skill://what-if/SKILL.md`) via the `io.modelcontextprotocol/skills` extension (`skills/list`, `skills/get`, `resources/directory/read`) and standard MCP resources (`resources/read`) so calling agents can load usage guidance directly from the binary.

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

### Developer CLI

```bash
what-if ask \
  --state "Payouts have been failing for 3 days." \
  --noul "urgent=Does the sender need an answer today?" \
  --choice "team=Which team owns this?|billing:Payments and invoices,technical:Bugs and outages,other:Anything else"
```

## Containers and website

```bash
make build        # static binary -> bin/what-if
make image        # lightweight scratch runtime image (< 20 MB)
make image/omni   # Alpine + ffmpeg omni runtime image
make site/build   # assemble Cloudflare static site + OKF docs -> site/dist
```

## Documentation

The `docs/` directory is an Open Knowledge Format (OKF v0.2) bundle. See `docs/overview.md`, `docs/reference/mcp-tools.md`, and `docs/usage/quickstart.md`.

## License

Apache License 2.0. See [LICENSE](LICENSE).
