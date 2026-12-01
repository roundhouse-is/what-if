---
name: what-if
description: Use after search or retrieval to filter, tag, or rerank results, before acting to gate decisions, or to inspect media and counterfactual variants via calibrated decision models.
---

# what-if Agent Skill

Use `what-if` after search or retrieval to filter, tag, or rank many candidates, before acting to gate risky steps, or to inspect media and counterfactual scenarios (`what_if`) via calibrated decision models (`noul`, `choice`, `score`, or `span`).

## When to call `what-if`

| Moment in agent work | Tool & pattern | What you get back |
|---|---|---|
| **Post-search / retrieval** | `rerank` (`top_n`, `return_documents: false`) or `decide` (`items` + `filter`) | Top-scoring hits or compact `matched` + `uncertain_ids` without reading every full page |
| **Batch triage / routing** | `decide` with `items` (structured JSON objects) + optional `filter: "all" \| "any"` | Parallel `noul`/`choice`/`score` answers; `filter` drops confident mismatches |
| **Pre-action gate** | `decide` over `state` with `noul` and `choice` checks | Calibrated probabilities, `confidence`, `top2_margin`, and `uncertain` |
| **Choosing between variants** | `what_if` with `base_state` + 2..16 `scenarios` | Cross-scenario ranking, `max_delta`, and choice `flipped` flags |
| **Media check** | `decide` with out-of-band `media` paths/handles | Inspection of image, audio, video, or PDF without loading base64 into context |

## Core rules

1. **Reuse Decision Packs when available:** Check `list_deciders` or read `pack://<name>` resources (`resources/list` / `resources/read`); pass `pack: "<name>"` to `decide` or `what_if` instead of repeating ad-hoc rubrics (mutually exclusive with `questions`).
2. **Batch independent checks and filter compactly:** Pack related checks into one `questions` map (up to 400 per request) and pass multiple records in `decide`'s `items` map (strings or structured JSON objects, with optional shared context in `state`) instead of looping sequential calls. Set `filter: "all"` or `"any"` with `noul` predicates to receive only compact `matched` items, `uncertain_ids`, and `dropped_count` while keeping `choice`/`score` tags in the same call.
3. **Keep evidence blinded and pick the narrowest type:** Put raw observed facts in `state`/`items` without caller hypotheses or conclusions, and keep arithmetic, regexes, and date comparisons in code (for example, filter dates deterministically in code or pass raw timestamps plus an ISO reference date in `state`).
   - `noul`: crisp binary assertion (`true` / `false` probability in `[0, 1]`).
   - `choice`: mutually exclusive classification (2..255 options in `criteria`; include an `other` or `unknown` escape option).
   - `score`: ordered severity or quality scale (2..10 labels in ascending order).
4. **Pass media out-of-band:** Use only the media reference types advertised by the server's `media` schema (`image`, `audio`, `video`, or `file`): workspace-scoped paths inside `media_roots`, `media://<id>` handles from `POST /_/media` (clean up with `DELETE /_/media/{id}`), or allowlisted `https://` URLs. Never inline raw base64 blobs, and never guess local filesystem paths that were not explicitly provided. Audio files are normalized to 16 kHz mono WAV when `ffmpeg` is available.
5. **Omit `model` by default:** Automatic routing picks `fast` for text/image inputs and switches to `omni` when audio or video is attached. Call `list_deciders` to inspect configured tiers, configured `quorum:<name>` ensembles, or live model capabilities; pass `escalate: true` (when configured) to retry only uncertain non-refused questions on `accurate`, specify `model: "accurate"` for deep single-model reviews, or specify `model: "quorum:<name>"` for high-stakes consensus gates (do not combine `escalate: true` with a quorum or pass a quorum to `rerank`).
6. **Handle `uncertain: true` and `uncertain_ids` by stakes:** When confidence falls below `min_confidence` (or `top2_margin < 0.15` on `choice`), do not silently guess.
   - **During search, retrieval, or snippet triage:** Snippets are partial evidence; fetch the full document/source to confirm, or re-run with `model: "accurate"`.
   - **On high-stakes or irreversible action gates:** Escalate to the user or surface the ambiguity explicitly.
7. **Compare variants with `what_if`:** Pass `base_state` plus 2..16 named `scenarios` (`patch` to RFC 7396 merge over `base_state`, or `state` to replace it) to detect baseline `deltas_vs_base`, choice flips (`flipped: true` / `flips_vs_base`), and normalized `sensitivity` rankings in one bounded-parallel pass.
8. **Keep rerank responses compact:** Use `rerank` with `documents` (strings or structured JSON objects), `top_n`, and default `return_documents: false` so candidate texts stay out of agent context (falls back to chunked System One `noul` checks automatically when `/v1/rerank` is unavailable).

## Upstream errors and rate limits (no retry spirals)

- **Do not retry upstream `429`, `529`, `5xx`, or timeout errors:** `what-if` already retries transient `429`/`529` responses internally (and marks exhausted retries with `do not retry`). Retrying from the agent amplifies load without fixing capacity.
- **Advisory text triage or rerank (candidates already in context):** Proceed from your own reading of the retrieved text and explicitly tell the user that `what-if` was unavailable.
- **Action, safety, or policy gates:** Fail closed; stop and report the upstream error to the user rather than self-approving.
- **Unread out-of-band media (`audio`, `video`, binary files):** Never guess media contents on error; fall back to an explicit transcript/OCR tool or report that the media check failed.
- **Caller validation errors:** If `what-if` rejects malformed arguments (for example stringified JSON or an invalid question `type`), fix the call at most once; never loop on the same invalid payload.

## Missing modalities and degraded environments

- **Unsupported modality:** If `decide` fails with a capability error for `image`, `audio`, `video`, or `file` (or no `omni` tier is available in `list_deciders`), switch to a capable model/tier, extract text upstream (OCR/transcript) into `state`, or report the gap rather than retrying the same attachment.
- **No `ffmpeg` (such as the `scratch` container):** Non-WAV audio cannot be transcoded; supply 16 kHz mono 16-bit PCM `.wav` directly.
- **Locked tiers:** When `lock_tiers` is active, pass only configured tier names returned by `list_deciders` (never raw model IDs).
- **Locked packs:** When `lock_packs` is active, pass `pack` from loaded packs returned by `list_deciders` (`ad-hoc` `questions` are disabled).
- **Text-only deployments:** When neither `POST /_/media`, allowlisted `https://`, nor shared `media_roots` is available, evaluate structured text in `state` instead of fabricating paths.
