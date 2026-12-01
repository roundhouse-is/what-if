---
type: Architecture
title: System architecture
description: Internal package layout, wire routing rules, sensor enrichment math, and transport modes in what-if.
status: stable
tags: [architecture, wires, mcp, media]
---

# System architecture

Every `what-if` request flows through three stages: (1) config and tier resolution alongside root-contained media loading and `ffmpeg` WAV normalization, (2) standard HTTP egress (`POST /v1/systemone`, `POST /v1/decisions`, or `POST /v1/rerank`) with retry, disk caching, or VCR record/replay, and (3) confidence/margin enrichment, Kleene pack masking (`when`/`pass_if`), Prometheus/OTLP telemetry, and redacted audit logging.

## Package layout

`what-if` is organized into pure, testable Go packages under `internal/`:

| Package | Responsibility |
|---|---|
| `internal/config` | Precedence loader (defaults, TOML, env, flags), unified tier/model resolver, secret redaction |
| `internal/auth` | OAuth 2.1 Resource Server verifier (RFC 8414/OIDC discovery, asymmetric JWKS/JWT, RFC 7662 introspection, RFC 9728 metadata) |
| `internal/pack` | `os.OpenRoot` TOML/JSON Decision Pack loader, Kleene 3-valued `when`/`pass_if` compiler and evaluator |
| `internal/media` | Root-contained file resolution, magic-byte sniffer, bounded `ffmpeg` PCM WAV audio transcoder |
| `internal/wire` | HTTP client with 429/529 retry backoff, 16 MiB cap, wire adapters, observer hooks, VCR cassettes, and `os.OpenRoot` local cache |
| `internal/telemetry` | Bounded-cardinality Prometheus `/_/metrics` registry, W3C `Traceparent` helpers, async OTLP/HTTP JSON exporter |
| `internal/audit` | Opt-in `0600` append-only NDJSON decision ledger with `.1` rotation and privacy-preserving SHA-256 redaction |
| `internal/decide` | Pre-flight validation, pack masking and 2-stage batch funnels, `items` / `what_if` fan-out, JSON merge patches, `top2_margin`, and `min_confidence` abstention |
| `internal/eval` | Streaming golden-set calibration evaluator computing Brier score, log loss, ECE/ACE, AURC, and selective accuracy cutoffs |
| `internal/lint` | Zero-network question design linter (`Q001`-`Q008`) plus opt-in sensor-backed checks (`S001`-`S003`) |
| `internal/mcpserver` | `stdio` and Streamable HTTP (`/_/mcp`, `/_/metrics`) server, Skills over MCP, `pack://<name>` resources, embedded instructions, and dynamic locked schemas |
| `internal/cli` | Cobra commands (`mcp`, `serve`, `ask`, `compare`, `filter`, `eval`, `lint`, `rerank`, `models`, `doctor`, `version`) |
| `skills` | Embedded `what-if` Agent Skill (`skill://what-if/SKILL.md`) compiled into the binary via Go `embed.FS` |

## Wire selection and portability

When `wire` is set to `auto`, `what-if` selects the standard upstream endpoint based on payload features (OpenRouter maps `/api/v1/systemone` or `/api/alpha/decisions`; Liquid AI maps `/decisions/v1/systemone`):

```mermaid
flowchart TD
  Wire{"wire setting"} -->|"openrouter"| OR["OpenRouter<br/>/api/v1/systemone"]
  Wire -->|"liquid"| LQ["Liquid AI<br/>decisions v1"]
  Wire -->|"auto"| Auto{"cache_key +<br/>text/image?"}
  Wire -->|"openai"| OAI["OpenAI<br/>/v1/decisions"]
  Wire -->|"systemone"| S1["System One<br/>/v1/systemone"]
  Auto -->|"yes"| OAI
  Auto -->|"no"| S1
```

All requests send only standard `Authorization: Bearer <key>` and `Content-Type: application/json`. Roundhouse-specific diagnostics (`x-roundhouse-request-id`, `x-roundhouse-warning`, `x-roundhouse-dropped-fields`) are read opportunistically from response headers without requiring custom request headers.

> [!NOTE]
> **Why VCR cassettes and `[cache]` stay valid across threshold changes:** `internal/wire` sits below `decide.EnrichReply`. Request digests hash normalized model, wire, state, media SHA-256 digests, and question schemas while excluding credentials, hostnames, `cache_key`, and per-question `min_confidence`. You can sweep `--min-confidence` offline in `what-if eval` or `ask`/`compare`/`filter`, and `--replay` blocks outbound HTTP sockets fail-closed.

## Sensor enrichment math

| Primitive | Plain meaning | Reported fields | Formula |
|---|---|---|---|
| `noul` | Yes/no certainty vs 50/50 | `noul`, `confidence`, `uncertain` | `confidence = \|2 * noul - 1\|` |
| `choice` | Gap between top two labels | `choice`, `confidence`, `top2_margin`, `uncertain`, `probabilities` | `top2_margin = p1 - p2`; fallback `confidence = (N * p1 - 1) / (N - 1)` |
| `score` | Expected value along ordered scale | `score`, `confidence`, `legend`, `uncertain`, `probabilities` | Weighted index `sum(i * p_i)` over ordered levels `0..L-1` |
| `span` | Character-indexed phrase spans | `spans[]` (`label`, `text`, `start`, `end`, `score`) | Opt-in via `enable_spans`; Unicode code point offsets |

Abstention precedence: question `min_confidence` overrides call `min_confidence`, which overrides the resolved tier `min_confidence`. If `x-roundhouse-warning` contains `uncalibrated`, `calibrated` is set to `false` in the tool response.

Opt-in tier cascading (`tiers.<name>.escalate_to` or per-call `escalate: true`) re-evaluates only uncertain or low-margin non-refused questions (or `uncertain_ids` in filtered batches) on the escalation tier in one bounded second pass, skipping mismatched audio/video targets and cross-origin keyless pass-through calls. When `what_if` compares RFC 7396 patches against `base_state`, `base_state` is evaluated alongside scenarios to compute signed `deltas_vs_base`, `flips_vs_base`, and normalized leverage `sensitivity`.

## Skills over MCP

During `initialize`, `internal/mcpserver` declares both `resources` and `extensions["io.modelcontextprotocol/skills"] = {"directoryRead": true}` (SEP-2640). Clients inspect frontmatter and SHA-256 content digests via `skills/list` or `skills/get` before lazily fetching `skill://what-if/SKILL.md` via `resources/read` (or browsing `skill://what-if` via `resources/directory/read`), avoiding context bloat unless an agent invokes the skill.

## HTTP authentication and caller key pass-through

When `what-if serve` runs over HTTP, inbound authentication and outbound caller key pass-through compose independently:

1. **Static bearer (`server_token`):** Constant-time bearer comparison for headless automation and reverse-proxy deployments.
2. **OAuth 2.1 Resource Server (`[auth]`):** Publishes RFC 9728 metadata at `/.well-known/oauth-protected-resource` and `/.well-known/oauth-protected-resource/_/mcp`, verifies asymmetric JWS tokens (`RS*`, `PS*`, `ES*`, `EdDSA`) via JWKS (rejecting `alg:none` and `HS*`), introspects opaque tokens via RFC 7662 without falling back from invalid JWS signatures, and binds Streamable HTTP sessions to `TokenInfo.UserID`. Static `server_token` remains accepted alongside OAuth when both are configured.
3. **Caller key pass-through (`auth.passthrough`):** Reads the caller's upstream key from `req.Extra.Header` inside MCP tool handlers (`X-Upstream-API-Key` when combined with static or OAuth inbound auth, `Authorization: Bearer` when standalone) and forwards it only to requests targeting the default `base_url`, never to cross-origin tier backends, while scrubbing passed-through secrets from returned errors.

## Decision packs and conditional funnels

`internal/pack` loads validated TOML and JSON packs using `os.OpenRoot`, compiles `when` and `pass_if` predicates against Kleene 3-valued logic (treating refused, uncertain, and skipped answers as `Unknown`), rejects dependency cycles, forward references, and invalid stage ordering at load time, and computes content digests over canonical JSON. During single-state and counterfactual calls, all questions evaluate in one wire call while `when` masks inapplicable follow-ups cleanly (`skipped: true`, `uncertain: false`) before escalation and verdict evaluation. Batch `items` runs defining `stage = 2` questions evaluate stage-1 triage first and execute stage-2 questions (with optional `stage2_model`) only on items whose stage-2 predicates hold `True`.

## Observability and audit ledger

`internal/telemetry` exports bounded-cardinality Prometheus counters and histograms (`whatif_requests_total`, `whatif_answers_total`, `whatif_confidence`, `whatif_top2_margin`, `whatif_upstream_duration_seconds`, `whatif_upstream_retries_total`, `whatif_cache_events_total`, `whatif_otlp_spans_dropped_total`) via `GET /_/metrics`, parses incoming W3C `Traceparent` headers on `/_/mcp`, propagates `Traceparent` upstream when `telemetry.propagate_traceparent = true`, and batches spans asynchronously (1024-span queue) over OTLP/HTTP JSON to `<otlp_endpoint>/v1/traces` without recording raw payloads or credentials. When `audit.path` is configured, `internal/audit` writes append-only NDJSON entries (`0600` files with `.1` rotation or `"stderr"`) capturing caller identity, trace ID, SHA-256 input/media digests, sanitized answers, token usage, and redacted errors, omitting `state`, `query`, `documents`, and `spans[].text` by default unless `audit.include_text = true`.
