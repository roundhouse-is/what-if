---
type: Log
title: "Add usage examples and captured CLI/MCP demo outputs"
description: "Added end-to-end usage examples and sanitized binary demo outputs across docs/usage/examples.md, quickstart.md, and integrations.md."
status: stable
tags: [log, docs, examples, demos]
---

# Add usage examples and captured CLI/MCP demo outputs

Expanded usage documentation with runnable command examples and sanitized outputs captured from the built `what-if` binary.

## Summary of changes

- Created `docs/usage/examples.md` covering `ask`, tier cascading, `--span` terminal highlights, counterfactual `compare`, streaming `filter`, `--record`/`--replay` VCR cassettes, calibration `eval`, static and `--semantic` question `lint`, Decision Packs (`models` / `--pack`), multi-model `quorum:<name>` consensus, `rerank`, and Streamable HTTP MCP / `/_/metrics` / NDJSON audit ledger samples.
- Linked `docs/usage/examples.md` from `docs/usage/index.md` and `docs/usage/quickstart.md`.
- Added captured CLI demo output to `docs/usage/quickstart.md` and `what-if init` JSON/`--doctor` demo output to `docs/usage/integrations.md`.
