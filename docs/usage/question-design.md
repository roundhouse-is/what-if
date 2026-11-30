---
type: Guide
title: Question design
description: "Practitioner rules for reliable decision model results: blinded evidence, atomic questions, margins, and thresholds."
status: stable
tags: [guide, calibration, prompting, thresholds]
---

# Question design

Decision models operate as fast software sensors, not conversational reasoners. Following six empirical rules prevents silent calibration drift:

1. **Send blinded raw evidence:** Put observed facts in `state` and omit the caller's hypothesis or conclusion. Editorialized context biases probabilities toward agreement.
2. **Prefer atomic `noul` questions:** Ask one property per question. Multi-option `choice` questions are sensitive to option ordering and label wording; splitting ambiguous categories into separate `noul` checks stabilizes calibration.
3. **Include an escape option in `choice`:** Always define contrastive `criteria` and include an explicit `other` or `unknown` option so the model does not force an ill-fitting choice with high probability.
4. **Keep deterministic logic in code:** Never ask a decision model to count, sum numbers, evaluate regexes, or compare dates. Extract structured signals if needed and compute in code.
5. **Gate on `top2_margin` and `0.5-0.9` review bands:** Treat confidence below `0.9` or a narrow `top2_margin` (`< 0.25`) as uncertain until calibrated on your own labeled evaluation set.
6. **Handle `uncertain: true` and `uncertain_ids` by stakes:** When evaluating search snippets or partial retrieval records, `uncertain` signals incomplete context -- fetch the full source document or re-run with `model: "accurate"`. When gating irreversible actions, fail closed and surface the ambiguity to a human.

## Automated linting and calibration verification

- **Lint before shipping (`what-if lint`):** Runs offline structural and anti-pattern rules (`Q001`-`Q008`) in zero network round-trips for missing escape options, boolean pairs modeled as `choice`, negative-polarity `noul` phrasing, deterministic regex/count prompts, leading framing, and unguarded gate IDs (pass `--strict` in CI; add `--semantic` for model checks `S001`-`S003`).
- **Calibrate on golden data (`what-if eval`):** Streams labeled JSONL cases (`--dataset`) to measure Expected Calibration Error (`ECE`), Adaptive Calibration Error (`ACE`), Brier score, log loss, AURC, and selective accuracy across `--thresholds`, emitting a recommended `min_confidence` and enforcing CI gates (`--max-ece`, `--max-brier`, `--min-coverage`) -- including offline threshold sweeps via `--replay`.
