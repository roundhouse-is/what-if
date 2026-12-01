---
type: Guide
title: Question design
description: "Practitioner rules for reliable decision model results: blinded evidence, atomic questions, margins, and thresholds."
status: stable
tags: [guide, calibration, prompting, thresholds]
---

# Question design

Decision models operate as fast software sensors, not conversational partners. Asking clean, neutral questions and pairing them with an explicit confidence floor prevents silent misclassifications when evidence is weak or ambiguous.

## How probability, confidence, and abstention relate

For a yes/no (`noul`) question, the model returns a probability `p` in `[0, 1]`. Values near `0.50` mean the model is guessing like a coin flip, so `what-if` computes `confidence = |2p - 1|` and flags any score below your `min_confidence` floor as `uncertain: true`.

<img src="assets/confidence-bands.svg" alt="Probability and confidence scale for noul questions when min_confidence is 0.70. Probabilities from 0.00 to 0.15 are confident false and drop or block. Probabilities from 0.15 to 0.85 have confidence below 0.70 and flag uncertain: true to escalate or ask a person. Probabilities from 0.85 to 1.00 are confident true and pass or act. For multi-option choice, top2_margin equals p1 minus p2." width="640" height="310">

- **`noul` confidence:** Distance from `0.50`, scaled to `[0, 1]` (`|2p - 1|`). At `min_confidence = 0.70`, probabilities inside `(0.15, 0.85)` become `uncertain: true`.
- **`choice` margin (`top2_margin`):** Difference `p1 - p2` between the top two options. Even if option A wins at `0.52`, a narrow `top2_margin` (`0.04` against `0.48`) shows the model is split between the top two labels.

## Six rules for reliable questions

1. **Send blinded raw evidence:** Put observed facts in `state` and omit the caller's hypothesis or conclusion. Editorialized context biases probabilities toward agreement.
2. **Prefer atomic `noul` questions:** Ask one property per question. Multi-option `choice` questions are sensitive to option ordering and label wording; splitting ambiguous categories into separate `noul` checks stabilizes calibration.
3. **Include an escape option in `choice`:** Always define contrastive `criteria` and include an explicit `other` or `unknown` option so the model does not force an ill-fitting choice with high probability.
4. **Keep deterministic logic in code:** Never ask a decision model to count, sum numbers, evaluate regexes, or compare dates. Extract structured signals if needed and compute in code.
5. **Gate on `top2_margin` and `0.5-0.9` review bands:** Treat confidence below `0.9` or a narrow `top2_margin` (`< 0.25`) as uncertain until calibrated on your own labeled evaluation set.
6. **Handle `uncertain: true` and `uncertain_ids` by stakes:** When evaluating search snippets or partial retrieval records, `uncertain` signals incomplete context: fetch the full source document or re-run with `model: "accurate"`. When gating irreversible actions, fail closed and surface the ambiguity to a human.

| Rule | Avoid (chat prompt habit) | Prefer (decision question) |
|---|---|---|
| Blinded evidence | `"Verify that this PR is safe as the author claims"` | Pass raw diff in `state`, ask `"Does this diff change auth checks?"` |
| One property per check | `"Is this code clean, tested, and backwards-compatible?"` | Separate `noul` questions: `clean`, `has_tests`, `breaking_change` |
| Escape option in `choice` | `low \| medium \| high` | `low \| medium \| high \| other` with clear descriptions |
| Code vs model | `"Are there more than 3 retries in this log?"` | Count retries in code; ask model `"Do these retries show a retry storm?"` |

> [!TIP]
> Run `what-if lint --strict` in pre-commit or CI to catch wording traps (`Q001`-`Q008` offline, plus optional `--semantic` checks `S001`-`S003`) before deploying a question set.

## Automated linting and calibration verification

- **Lint before shipping (`what-if lint`):** Runs offline structural and anti-pattern rules (`Q001`-`Q008`) in zero network round-trips for missing escape options, boolean pairs modeled as `choice`, negative-polarity `noul` phrasing, deterministic regex/count prompts, leading framing, and unguarded gate IDs (pass `--strict` in CI; add `--semantic` for model checks `S001`-`S003`).
- **Calibrate on golden data (`what-if eval`):** Streams labeled JSONL cases (`--dataset`) to measure calibration and selective accuracy across `--thresholds`, emitting a recommended `min_confidence` and enforcing CI gates (`--max-ece`, `--max-brier`, `--min-coverage`), including offline threshold sweeps via `--replay`.

### Calibration metrics in `what-if eval`

| Metric | Plain meaning | Better when |
|---|---|---|
| **Selective accuracy** | Accuracy on the items the model answered without abstaining | Higher (approaches `1.0`) |
| **Coverage** | Share of items confident enough to answer above the threshold | Higher at your accuracy target |
| **ECE / ACE** | How closely predicted probabilities match real-world hit rates (`0.80` should be right ~80% of the time) | Lower (closer to `0.0`) |
| **Brier score** | Mean squared gap between predicted probability and `0`/`1` truth | Lower (closer to `0.0`) |
| **Log loss** | Cross-entropy penalty that heavily penalizes confident wrong predictions | Lower (closer to `0.0`) |
| **AURC** | Area under the risk-coverage curve across all confidence cutoffs | Lower (closer to `0.0`) |
