---
name: what-if
description: Use when triaging, classifying, filtering, or reranking batches of search results, logs, commits, diffs, or records after search or retrieval without loading them all into context; inspecting images, screenshots, audio, video, or PDFs out-of-band by path or URL; comparing 2 to 16 plans, patches, or configs side-by-side; running .what-if/packs Decision Packs or multi-model quorum second opinions before high-stakes changes; or authoring, linting, calibrating, and wiring what-if CLI workflows. Not for single short text checks deterministic code can verify directly.
---

# what-if Agent Skill

Offload bulk filtering, classification, scoring, out-of-band media inspection, side-by-side plan comparisons, and calibrated `.what-if/packs` or multi-model `quorum` gates to `what-if` instead of reading every candidate in-context or self-estimating confidence.

## When to call `what-if`

| Moment in agent work | Tool & pattern | Why call it |
|---|---|---|
| **Bulk post-search / retrieval** (batches of hits, logs, commits, records) | `rerank` (`top_n`, `return_documents: false`) or `decide` (`items` + `filter: "all" \| "any"`) | Top-scoring indices or compact `matched` + `uncertain_ids` without flooding context |
| **Batch classification / scoring** | `decide` with `items` (structured JSON objects) | Parallel yes/no (`noul`), class (`choice`), severity (`score`), or `span` (when enabled) tags in one call |
| **Out-of-band media / file check** | `decide` with `media` paths, `media://<id>` handles, or allowlisted `https://` URLs | Inspect image, screenshot, audio, video, or PDF without loading binary/base64 into context |
| **Comparing 2..16 plans, configs, or patches** | `what_if` with `base_state` + `scenarios` | Side-by-side `deltas_vs_base`, choice `flipped` flags, and `sensitivity` rankings |
| **Policy gate or calibrated second opinion** | `decide` with `pack: "<name>"` (`.what-if/packs/`) or `model: "quorum:<name>"` | Calibrated probabilities, `confidence`, `top2_margin`, `uncertain`, `pack.verdict`, and multi-model consensus an LLM cannot self-estimate |

## Core rules

1. **Reuse Decision Packs:** Check `list_deciders` or read `pack://<name>` (`resources/list` / `resources/read`); pass `pack: "<name>"` to `decide` or `what_if` instead of ad-hoc `questions`. Packs return `pack.verdict` (`"pass"` | `"fail"` | `"uncertain"` -- fail closed on `"fail"`, confirm on `"uncertain"`), mark `when`-gated answers `skipped: true` with `skipped_reason` and `uncertain: false` (never treat as false/failed), and run `stage = 2` funnels automatically on `items`.
2. **Batch and filter compactly:** Combine up to 400 checks per `questions` map and batch records via `items` (plus optional shared `state`). Set `filter: "all" | "any"` with `noul` predicates to return compact `matched` items, `uncertain_ids`, and `dropped_count` alongside `choice`/`score` tags.
3. **Keep evidence blinded and narrow:** Pass raw facts in `state`/`items` without hypotheses; run math, regexes, and date comparisons in code (or pass timestamps + ISO reference date).
   - `noul`: crisp binary assertion (`true` / `false` probability in `[0, 1]`).
   - `choice`: mutually exclusive classes (2..255 `criteria`; include `other` or `unknown`).
   - `score`: ordered scale (2..10 ascending labels).
   - `span` (`enable_spans` active): extractive text spans (`criteria: map<label, desc|null>`); not valid in `filter`.
4. **Pass media out-of-band:** Use only media types advertised in the `media` schema (`image`, `audio`, `video`, `file`): `media_roots` paths, `media://<id>` handles (`POST /_/media`; clean up via `DELETE /_/media/{id}`), or allowlisted `https://` URLs. Never inline base64 or guess unprovided local paths. Audio normalizes to 16 kHz mono WAV when `ffmpeg` is available.
5. **Omit `model` by default:** Auto-routing picks `fast` for text/image and `omni` for audio/video. Inspect tiers/quorums via `list_deciders`: pass `escalate: true` (when configured) to retry uncertain non-refused answers on `accurate`, `model: "accurate"` for deep single-model checks, or `model: "quorum:<name>"` for consensus gates (never combine `escalate: true` with a quorum or pass a quorum to `rerank`). Quorum answers add `disagreement` (base-2 JSD in `[0, 1]`), `agreement_ratio`, and `meta.quorum_votes` (plus `quorum_partial_failure` / `quorum_uncalibrated_member` warnings). On `uncertain: true` from member splits or `max_jsd` breaches, do not re-run the same quorum or cherry-pick a vote; fail closed and surface the split.
6. **Handle `uncertain: true` and `uncertain_ids` by stakes:** When confidence is below `min_confidence` (or `top2_margin < 0.15` on `choice`), do not guess:
   - **Search / snippet triage:** Fetch the full document/source to confirm, or retry with `model: "accurate"`.
   - **High-stakes / irreversible gates:** Escalate to the user or surface the ambiguity explicitly.
7. **Compare variants with `what_if`:** Pass `base_state` + 2..16 `scenarios` (`patch` RFC 7396 merge or full `state`) to get `deltas_vs_base`, `flipped` / `flips_vs_base`, and `sensitivity` rankings in one pass (`include_baseline` defaults `true` with `base_state` + `patch`; set explicitly otherwise).
8. **Keep rerank compact:** Pass `documents` (strings or objects), `top_n`, and default `return_documents: false` (falls back to chunked `noul` checks automatically if `/v1/rerank` is absent).

## Upstream errors and rate limits (no retry spirals)

- **Do not retry `429`, `529`, `5xx`, or timeouts:** `what-if` already retries transient `429`/`529` responses (marking exhaustion with `do not retry`).
- **Advisory text triage or rerank (candidates already in context):** Proceed from your own reading and tell the user `what-if` was unavailable.
- **Action, safety, or policy gates:** Fail closed; stop and report the error rather than self-approving.
- **Unread out-of-band media:** Never guess contents on error; use an explicit transcript/OCR tool or report failure.
- **Validation errors:** Fix malformed arguments at most once; never loop on invalid payloads.

## Missing modalities and degraded environments

- **Unsupported modality:** If `image`/`audio`/`video`/`file` fails or `omni` is absent in `list_deciders`, switch models, extract text upstream into `state`, or report the gap.
- **No `ffmpeg` (`scratch` container):** Supply 16 kHz mono 16-bit PCM `.wav` directly.
- **Locked tiers / packs:** When `lock_tiers` or `lock_packs` is active, use only tiers/packs returned by `list_deciders` (raw models or ad-hoc `questions` are rejected).
- **Text-only deployments:** When all media transports are off, evaluate structured text in `state` only.

## On-demand references

Read these companion files (via local path or `resources/read`) only when authoring, calibrating, or setting up CLI workflows:

- `references/packs-and-quorums.md` (`skill://what-if/references/packs-and-quorums.md`) -- Authoring or debugging Decision Packs (`when`/`pass_if`, 2-stage funnels, `Q001`-`Q008`/`S001`-`S003` lint rules) or `[quorums.<name>]` configs.
- `references/cli-workflows.md` (`skill://what-if/references/cli-workflows.md`) -- Shell pipelines, CI, and setup via CLI (`filter`, `ask`/`compare` exit codes, `lint`, `eval`, `--record`/`--replay`, `init`).
