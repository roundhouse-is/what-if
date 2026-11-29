---
name: what-if
description: Evaluate calibrated yes/no, choice, scale, counterfactual, and rerank decisions via what-if over structured state and media.
---

# what-if Agent Skill

Use `what-if` when you need calibrated probabilistic decisions (`noul`, `choice`, `score`, or `span`), fast document reranking, or multi-scenario counterfactual comparisons (`what_if`) offloaded to specialized decision models.

## Core rules

1. **Batch independent checks into one call:** Pack related checks into a single `questions` map (up to 400 per request) and pack independent records into `decide`'s `items` map instead of looping sequential calls.
2. **Keep evidence blinded and pick the narrowest type:** Put raw observed facts in `state` without caller hypotheses or conclusions, and keep arithmetic, regexes, and date math in code.
   - `noul`: crisp binary assertion (`true` / `false` probability in `[0, 1]`).
   - `choice`: mutually exclusive classification (2..255 options in `criteria`; include an `other` or `unknown` escape option).
   - `score`: ordered severity or quality scale (2..10 labels in ascending order).
3. **Pass media out-of-band:** Use only the media reference types advertised by the server's `media` schema (`image`, `audio`, `video`, or `file`): workspace-scoped paths inside `media_roots`, `media://<id>` handles from `POST /_/media` (clean up with `DELETE /_/media/{id}`), or allowlisted `https://` URLs. Never inline raw base64 blobs, and never guess local filesystem paths that were not explicitly provided. Audio files are normalized to 16 kHz mono WAV when `ffmpeg` is available.
4. **Omit `model` by default:** Automatic routing picks `fast` for text/image inputs and switches to `omni` when audio or video is attached. Call `list_deciders` to inspect configured tiers or live model capabilities, and specify `model: "accurate"` only after `uncertain: true` answers or for high-stakes reviews.
5. **Handle `uncertain: true` explicitly:** When confidence falls below `min_confidence` (or `top2_margin < 0.15` on `choice`), do not silently guess. Re-run with `model: "accurate"`, clarify missing context, or surface ambiguity.
6. **Compare variants with `what_if`:** Pass `base_state` plus 2..16 named `scenarios` (`patch` to RFC 7396 merge over `base_state`, or `state` to replace it) to detect choice flips (`flipped: true`) and rank deltas in one bounded-parallel pass.
7. **Keep rerank responses compact:** Use `rerank` with default `return_documents: false` so candidate texts stay out of agent context (falls back to chunked System One `noul` checks automatically when `/v1/rerank` is unavailable).

## Missing modalities and degraded environments

- **Unsupported modality:** If `decide` fails with a capability error for `image`, `audio`, `video`, or `file` (or no `omni` tier is available in `list_deciders`), switch to a capable model/tier, extract text upstream (OCR/transcript) into `state`, or report the gap rather than retrying the same attachment.
- **No `ffmpeg` (such as the `scratch` container):** Non-WAV audio cannot be transcoded; supply 16 kHz mono 16-bit PCM `.wav` directly.
- **Locked tiers:** When `lock_tiers` is active, pass only configured tier names returned by `list_deciders` (never raw model IDs).
- **Text-only deployments:** When neither `POST /_/media`, allowlisted `https://`, nor shared `media_roots` is available, evaluate structured text in `state` instead of fabricating paths.
