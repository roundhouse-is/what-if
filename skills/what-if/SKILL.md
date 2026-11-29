---
name: what-if
description: Evaluate calibrated yes/no, choice, scale, counterfactual, and rerank decisions via what-if over structured state and local media.
---

# what-if Agent Skill

Use `what-if` when you need calibrated probabilistic decisions (`noul`, `choice`, `score`, or `span`), fast document reranking, or multi-scenario counterfactual comparisons (`what_if`) offloaded to specialized decision models.

## Core rules

1. **Batch independent checks into one call:** Pack related questions into a single `questions` map (up to 400 per request) instead of making sequential single-question calls.
2. **Use the narrowest question type:**
   - `noul`: crisp binary assertion (`true` / `false` probability in `[0, 1]`).
   - `choice`: mutually exclusive classification (2..255 options in `criteria`).
   - `score`: ordered severity or quality scale (2..10 labels in ascending order).
3. **Pass media out-of-band:** Supply workspace-scoped file paths in `media` (`image`, `audio`, `video`, or `file`), or `media://<id>` handles from `POST /_/media` and allowlisted `https://` URLs when enabled on HTTP servers. Never inline raw base64 blobs into prompts or tool arguments. Audio files are normalized to 16 kHz mono WAV when `ffmpeg` is available.
4. **Omit `model` by default:** Automatic routing picks `fast` for text/image inputs and switches to `omni` when audio or video is attached. Specify `model: "accurate"` only after `uncertain: true` answers or for high-stakes reviews.
5. **Handle `uncertain: true` explicitly:** When confidence falls below `min_confidence` (or `margin < 0.15` on `choice`), do not silently guess. Re-run with `model: "accurate"`, clarify missing context, or surface ambiguity.
6. **Compare variants with `what_if`:** Pass `base_state` plus 2..16 named `scenarios` (`patch` or `state`) to detect choice flips (`flipped: true`) and rank deltas in one bounded-parallel pass.
