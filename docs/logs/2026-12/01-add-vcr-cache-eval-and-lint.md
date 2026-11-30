---
type: Log
title: "Add VCR cassettes, wire cache, calibration eval, and question linter"
description: "Added wire-layer VCR record/replay, os.OpenRoot content-addressed wire cache, streaming what-if eval calibration metrics and CI gates, and what-if lint static and semantic rules."
status: stable
tags: [log, wire, cache, eval, lint, cli]
---

# Add VCR cassettes, wire cache, calibration eval, and question linter

Implemented calibration and deterministic-testing capabilities across `internal/config`, `internal/wire`, `internal/eval`, `internal/lint`, `internal/decide`, `internal/cli`, and the OKF documentation bundle.

## Summary of changes

- **Wire VCR record/replay and local cache:** Added normalized threshold- and secret-free request digests, fail-closed JSONL VCR cassettes (`--record` / `--replay`, `WHAT_IF_RECORD` / `WHAT_IF_REPLAY`), and an opt-in `os.OpenRoot` disk response cache (`[cache]`, `WHAT_IF_CACHE_*`, `--no-cache`, `meta.cache_hit`) operating below `decide.EnrichReply`.
- **Golden-set calibration evaluator:** Added `internal/eval` and `what-if eval` streaming JSONL datasets into ECE, ACE, Brier score, log loss, AURC, selective accuracy threshold curves, `min_confidence` recommendations, and CI exit-2 gates (`--max-ece`, `--max-brier`, `--min-coverage`).
- **Question design linter:** Added `internal/lint` and `what-if lint` enforcing instant offline checks (`Q001`-`Q008`), `--strict` CI gating, and opt-in model-backed checks (`S001`-`S003` via `--semantic`).
