---
type: Log
title: "Rework docs guides with visuals and callouts"
description: "Added light/dark SVG diagrams, callouts, plain-language decision model introductions, grouped configuration tables, unclipped Mermaid diagrams, and table wrapping fixes across docs/."
status: stable
tags: [log, docs, guides, visuals]
---

# Rework documentation guides with visuals, callouts, and plain-language introductions

Reworked the `docs/` pages so readers new to decision models can understand `what-if` quickly while retaining every CLI flag, config key, schema field, formula, and captured demo output.

## Summary of changes

- Added two light/dark SVG diagrams in `docs/usage/assets/`: `chat-vs-decision.svg` (contrasting open-ended chat generation against single-pass decision scoring) and `confidence-bands.svg` (illustrating `noul` `confidence = |2p - 1|`, `min_confidence` abstention bands, and `choice` `top2_margin`).
- Updated [Overview](../../overview.md) and the docs landing page (`docs/index.md`) with a `Where to start` routing table, plain-language explanation of decision models, a four-type question summary table (`noul`, `choice`, `score`, `span`), a compact unclipped Mermaid diagram, and callout cards (`[!NOTE]`, `[!TIP]`, `[!IMPORTANT]`).
- Reorganized [Quickstart](../../usage/quickstart.md) into four numbered setup steps (`go install` + `what-if doctor`, first `what-if ask` output walkthrough, `what-if init` MCP setup + Skills discovery, and HTTP/container table), and expanded [Question design](../../usage/question-design.md) with confidence-band guidance, an Avoid-vs-Prefer phrasing table, and a calibration metrics glossary (`ECE`/`ACE`, Brier score, log loss, `AURC`).
- Added task jump navigation, plain-language lead-ins, and callouts to [Usage examples and demos](../../usage/examples.md) and [Integrations and hooks](../../usage/integrations.md), and updated [System architecture](../../architecture/system.md) with a compact wire-routing Mermaid diagram, a `Plain meaning` column in sensor math, and a wire-caching callout.
- Added summary tables and callouts to [MCP tools reference](../../reference/mcp-tools.md) and [CLI reference](../../reference/cli.md), grouped the 66 `WHAT_IF_*` environment variables into five scannable subsections in [Configuration reference](../../reference/configuration.md), and prevented mid-word identifier breaks in rendered tables via `site/theme/tokens.wiki.css`.
