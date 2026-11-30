---
type: Log
title: "Add tier cascading, streaming filter, span highlights, and baseline sensitivity"
description: "Added opt-in selective tier cascading, baseline delta and leverage sensitivity in what_if/compare, streaming what-if filter CLI, and Unicode span terminal highlights."
status: stable
tags: [log, decide, cli, mcp, what-if]
---

# Add tier cascading, streaming filter, span highlights, and baseline sensitivity

Implemented sensor-loop and CLI improvements across `internal/config`, `internal/decide`, `internal/mcpserver`, `internal/cli`, `skills/what-if/SKILL.md`, and the reference docs.

## Summary of changes

- **Opt-in tier cascading:** Added `[tiers.<name>].escalate_to` and `escalate_min_margin` (`WHAT_IF_ESCALATE_TO`, `WHAT_IF_ESCALATE_MIN_MARGIN`), per-call `escalate` on MCP `decide`/`what_if` and `--escalate`/`--no-escalate` on CLI, selective re-evaluation of uncertain/low-margin non-refused questions (and `uncertain_ids` in filtered batches), refusal preservation, modality checks, and cross-origin pass-through guards.
- **Baseline deltas and sensitivity:** Evaluated `base_state` automatically when scenario patches are present (overrideable via `include_baseline` / `--include-baseline` / `--no-baseline`), adding signed `deltas_vs_base`, `flips_vs_base`, and normalized cross-question `sensitivity` leverage rankings in [MCP tools reference](../../reference/mcp-tools.md).
- **Streaming semantic filter:** Added `what-if filter` in [CLI reference](../../reference/cli.md) using bounded-memory ordered workers over `stdin` lines or JSONL (`--field`, `--context`, `--mode`, `--invert-match`, `--on-uncertain`, `--annotate`) with `grep`-compatible `0`/`1`/`2` exit codes.
- **CLI span highlighting:** Added `--span` to question flags and rendered Unicode rune-offset `rustc`-style terminal underlines on `ask` (`NO_COLOR` and non-TTY safe).
