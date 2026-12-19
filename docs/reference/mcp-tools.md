---
type: Reference
title: MCP tools reference
description: Input schemas, outputs, batch limits, and fallback rules for decide, what_if, rerank, and list_deciders.
status: stable
tags: [reference, mcp, schema, tools]
---

# MCP tools reference

`what-if` exposes four MCP tools over `stdio` and Streamable HTTP (`/_/mcp`). All four accept the same closed question types (`noul`, `choice`, `score`, and opt-in `span`) and return calibrated probabilities alongside confidence and `uncertain` flags.

| Tool | When to call it | Returns |
|---|---|---|
| `decide` | Batch-filter, classify, triage, or score `items` after search or retrieval without bloating context, inspect out-of-band media, run a `.what-if/packs` gate, or evaluate one `state` with optional quorum consensus | Calibrated `answers`, `confidence`, `top2_margin`, `uncertain` (or compact `matched` / `uncertain_ids` with `filter`) |
| `what_if` | Compare 2 to 16 candidate plans, configs, patches, or state options side-by-side against a baseline | Per-scenario answers, `deltas_vs_base`, `flips_vs_base`, and `sensitivity` leverage ranking |
| `rerank` | Sort 1 to 256 search hits, logs, commits, or JSON records before loading full sources into context | Relevance-sorted indices and scores (with chunked `noul` fallback if `/v1/rerank` is absent) |
| `list_deciders` | Discover tiers, multi-model quorums, `.what-if/packs` Decision Packs, and allowed media modes before calling | Configured `tiers`, `quorums`, `packs`, `lock_packs`/`lock_tiers`, `media`, and upstream models |

> [!NOTE]
> Pass structured map and array arguments (`questions`, `items`, `scenarios`, `media`, `documents`) as native JSON objects or arrays. For MCP clients that serialize dynamic objects as strings, valid JSON-encoded string equivalents are accepted as well.

## `decide`

Use after search or retrieval to filter or tag candidate items against criteria, to inspect out-of-band media, or before acting to gate one `state` against 1 to 400 typed questions in a single pass.

| Field | Type | Required | Notes |
|---|---|---|---|
| `state` | `string \| object \| array \| null` | Conditional | Evaluation subject, or shared context (`{"item": record, "context": state}`) when `items` is provided; required unless `items` or `media` is non-empty |
| `pack` | `string` | Conditional | Named Decision Pack from `pack_dirs` (cannot combine with `questions`). Optional when packs are loaded, required (and `questions` disabled) when `lock_packs = true` |
| `questions` | `map<id, Question>` | Conditional | Keys are local labels; 1 to 400 questions. Required unless `pack` is supplied; omitted when `lock_packs = true` |
| `media` | `array<string \| {path, kind?}>` | No | Omitted from `decide`/`what_if` schemas on text-only servers (`media_modalities = []` or all transports disabled). Advertises only active transports (local `media_roots` unless `[]`/`none`, `media://<id>` when `enable_media_upload = true`, allowlisted `https://` when `allow_remote_media = true`), restricts `kind` enum to configured `media_modalities`, and notes 16 kHz mono `.wav` when `ffmpeg` is absent |
| `items` | `map<id, any>` | No | Batch records (strings or structured JSON objects, up to `max_items`); sent as `{"item": record, "context": state?}` |
| `filter` | `"all" \| "any"` | No | Optional batch filter when `items` and at least one `noul` question are provided. Evaluates Kleene 3-valued logic over `noul` questions and returns compact `matched` items (with `confidence` and all question `answers`, including `choice`/`score` tags), `uncertain_ids`, and `dropped_count` instead of `results` |
| `model` | `string` | No | Omit for auto (`fast`, or `omni` when `tiers.omni` and audio/video are active); accepts tier names, configured `quorum:<name>` ensembles, or raw model ID (unless locked) |
| `min_confidence` | `number` | No | Override abstention floor in `[0, 1]` |
| `escalate` | `boolean` | No | Override tier cascading: `true` escalates uncertain answers (non-refused) to `tiers.accurate` or tier `escalate_to`; `false` disables configured escalation |
| `cache_key` | `string` | No | Mapped to standard `prompt_cache_key` on `/v1/decisions` |

Filter behavior (`filter` over `noul` questions):
- `filter: "all"`: matches items where every `noul` question is confidently true; drops items where any `noul` question is confidently false; lists remaining borderline items in `uncertain_ids`.
- `filter: "any"`: matches items where at least one `noul` question is confidently true; drops items where every `noul` question is confidently false; lists remaining borderline items in `uncertain_ids`.

Question kinds:

| Type | Shape | Notes |
|---|---|---|
| `noul` | `{type: "noul", instructions, criteria?: {true?, false?}, min_confidence?}` | Yes/no probability in `[0, 1]` with `confidence = \|2p - 1\|` |
| `choice` | `{type: "choice", instructions, criteria: map<opt, desc\|null> (2..255), min_confidence?}` | Mutually exclusive options; include `other` or `unknown` |
| `score` | `{type: "score", instructions, criteria: string[] (2..10, lowest first), min_confidence?}` | Ordered rating scale returning weighted numeric `score` |
| `span` | `{type: "span", instructions, criteria: map<label, desc\|null>}` | Extractive text spans when `enable_spans = true` |

## `what_if`

Evaluate 2 to 16 named counterfactual scenarios against one shared `questions` rubric in bounded parallel.

| Field | Type | Required | Notes |
|---|---|---|---|
| `base_state` | `any` | No | Shared baseline state |
| `include_baseline` | `boolean` | No | Evaluate `base_state` as a baseline anchor for signed deltas and sensitivity ranking (defaults to `true` when `base_state` and any scenario `patch` are set) |
| `scenarios` | `map<id, Scenario>` | Yes | 2 to 16 entries; each `{state?, patch?, media?, model?}` |
| `pack` | `string` | Conditional | Named Decision Pack from `pack_dirs` (mutually exclusive with `questions`; required when `lock_packs = true`) |
| `questions` | `map<id, Question>` | Conditional | Shared question rubric when `pack` is omitted |
| `model` | `string` | No | Default model, tier, or configured `quorum:<name>` for scenarios that omit `model` |
| `min_confidence` | `number` | No | Call-level abstention floor |
| `escalate` | `boolean` | No | Override tier cascading across scenario evaluations |

Returns per-scenario enriched answers, optional `baseline`, a `comparison` map (`min`, `max`, `max_delta`, `ranking`, `picks`, `flipped`, `min_margin`, plus `baseline_value` / `baseline_pick`, signed `deltas_vs_base`, and `flips_vs_base` when baseline runs), and a `sensitivity` ranking (`max_leverage`, `mean_leverage`, `flip_count`, `flipped_questions`), alongside top-level `model`, `tier`, `usage`, and `meta.latency_ms`.

## `rerank`

Rank candidate strings or structured JSON objects against a query after search or retrieval. Calls `POST /v1/rerank` directly and falls back on HTTP `404`/`405`/`501` to chunked 64-document `noul` checks on `POST /v1/systemone`.

| Field | Type | Required | Notes |
|---|---|---|---|
| `query` | `string` | Yes | Query string or rubric |
| `documents` | `Array<string \| object>` | Yes | 1 to 256 candidate strings or structured JSON objects (objects serialize deterministically with key order preserved) |
| `top_n` | `integer` | No | Limit returned results |
| `return_documents` | `boolean` | No | Defaults to `false` to preserve agent context |
| `model` | `string` | No | Target model or tier |

## Response telemetry envelope

All tool responses (`decide` single, `decide` batch/filter, `what_if`, and `rerank`) normalize top-level `model`, `tier` (when resolved via a configured tier or `quorum`), `usage` (`input_tokens`, `output_tokens`, `total_tokens`), and `meta.latency_ms`. When opt-in tier cascading triggers, escalated answers carry `escalated_from`, `meta.escalated` / `meta.initial_tier` / `meta.escalated_questions` are populated on single results, and `meta.escalated_count` reports re-evaluated items on batches. When a `quorum:<name>` ensemble runs, `tier` and `meta.wire` are `"quorum"`, each answer adds `disagreement` (normalized base-2 JSD) and `agreement_ratio`, and `meta.quorum` / `meta.quorum_votes` capture individual member responses. Local disk cache hits set `meta.cache_hit: true`.

Upstream HTTP `429` and `529` responses are retried internally with backoff (`MaxRetries = 3`); exhausted retries append `(retries exhausted after N attempts; do not retry)` so callers do not trigger retry spirals.

## `list_deciders`

List configured semantic tiers (`fast`, `accurate`, `omni`), configured multi-model quorums (`quorums`, exposed as `quorum:<name>`), loaded Decision Pack summaries (`packs`, plus `lock_packs` flag), the server's `media` capability summary (`enabled`, `modalities`, `transports`, `ffmpeg_available`), and, unless `lock_tiers = true`, live decision models from `GET /v1/models` (filtering by `caps.decision` or `capabilities` when Roundhouse metadata is present, with fallback to `/typesafe/v1/models` and `/v1/systemone/models`). When `lock_tiers = true`, `decide` and `what_if` accept configured tier names and `quorum:<name>` targets (`rerank` rejects quorum targets).

## Decision packs and HTTP observability

- **Decision Pack resources (`pack://<name>`):** Each validated `.toml` or `.json` pack loaded from `pack_dirs` is registered as a read-only `application/json` MCP resource at `pack://<name>` via `resources/list` and `resources/read`, returning canonical deterministic JSON (including `sha256`, question rubrics, `when` conditions, `stage` / `stage2_model`, and `pass_if`). Evaluating with a pack adds `pack` (`name`, `version`, `sha256`, `verdict`: `"pass"`, `"fail"`, or `"uncertain"`) and marks gated follow-up answers with `skipped: true`, `skipped_reason`, and `uncertain: false`. In `items` batch mode, packs defining `stage = 2` run stage-1 triage first and evaluate stage-2 questions only for passing items.
- **Metrics and trace context on `what-if serve`:** When `telemetry.metrics_enabled = true`, `GET /_/metrics` exposes bounded-cardinality Prometheus metrics (`whatif_requests_total`, `whatif_answers_total`, `whatif_confidence`, `whatif_top2_margin`, `whatif_upstream_duration_seconds`, `whatif_upstream_retries_total`, `whatif_cache_events_total`, `whatif_otlp_spans_dropped_total`) under `/_/mcp` auth middleware unless `telemetry.metrics_public = true`. Valid W3C `Traceparent` headers on `/_/mcp` propagate trace context into OTLP spans and opt-in outbound requests without custom request headers.

## Bundled skill (Skills over MCP)

`what-if` implements the MCP Skills extension (`io.modelcontextprotocol/skills`, SEP-2640) with `directoryRead: true`, embedding [the `what-if` Agent Skill](https://github.com/roundhouse-is/what-if/tree/main/skills/what-if/SKILL.md) with progressive disclosure directly inside the binary (`SKILL.md` for core MCP runtime rules plus on-demand `references/packs-and-quorums.md` and `references/cli-workflows.md`). For hosts that do not implement `io.modelcontextprotocol/skills`, run `what-if init --skill --write` (default `.agents/skills/what-if`, override with `--output <dir>`) to install the same embedded tree on disk.

| Method | Request Params | Response / Contract |
|---|---|---|
| `skills/list` | `{cursor?}` | Catalog containing `skill://what-if/SKILL.md`, parsed YAML `frontmatter`, `resources[]` covering `SKILL.md` and `references/*.md` with `size` and `"sha256:<hex>"` digest, `ttlMs: 300000`, `cacheScope: "public"` |
| `skills/get` | `{uri}` | Single `skill` manifest entry matching `uri`, or JSON-RPC `-32602` (`ResourceNotFound`) when absent |
| `resources/list` | `{cursor?}` | Lists `skill://what-if/SKILL.md`, `skill://what-if/references/cli-workflows.md`, and `skill://what-if/references/packs-and-quorums.md` (`mimeType: "text/markdown"`, byte `size`) |
| `resources/read` | `{uri}` | Returns embedded Markdown text for `skill://what-if/SKILL.md` or any `skill://what-if/references/*.md`, or `-32602` when absent |
| `resources/directory/read` | `{uri, cursor?}` | Returns direct children under `skill://what-if` (including `references/` as `inode/directory`) and `skill://what-if/references` (with or without trailing `/`), or `-32602` when absent |
