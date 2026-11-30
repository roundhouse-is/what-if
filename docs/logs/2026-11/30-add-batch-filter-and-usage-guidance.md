---
type: Log
title: "Add batch filter, structured rerank, uniform usage, and error guidance"
description: "Documented decide.filter ('all'/'any'), structured JSON object documents in rerank, uniform model/tier/usage/latency telemetry, exhausted retry messaging, and stakes-aware uncertain and error handling."
status: stable
tags: [log, mcp, skill, decide, rerank]
---

# Add batch filter, structured rerank, uniform usage, and error guidance

Updated tool schemas, wire normalization, CLI outputs, the bundled Agent Skill, and reference docs to support retrieval filtering, structured candidate inputs, uniform cost telemetry, and retry-safe error fallbacks.

## Summary of changes

- **Usage-driven tool discovery:** Updated MCP descriptions for `decide`, `what_if`, and `rerank`, `ServerInstructions`, and `skills/what-if/SKILL.md` to surface post-search/retrieval triage, batch routing, action gating, counterfactual checks, and out-of-band media inspection.
- **Batch `filter` mode on `decide`:** Added `filter: "all" | "any"` using Kleene 3-valued logic over `noul` predicates, returning compact `matched` entries (with `confidence` and all question answers), `uncertain_ids`, and `dropped_count` in [MCP tools reference](../../reference/mcp-tools.md).
- **Structured `rerank.documents`:** Accepted `string | object` elements in MCP `rerank.documents` and CLI `--docs-file` JSON arrays while preserving object key order and keeping date/arithmetic filtering in caller code.
- **Uniform telemetry envelope:** Normalized `Usage.TotalTokens` (`InputTokens + OutputTokens`), populated top-level `model`, `tier`, `calibrated`, `usage`, and `meta.latency_ms` across `BatchDecideResult`, `WhatIfResult`, and `RerankReply` (including `prompt_tokens` and `noul` fallback), and added `tokens`/`latency` to CLI table headers.
- **Stakes-aware `uncertain` and no-retry guidance:** Annotated exhausted `429`/`529` errors with `(retries exhausted after N attempts; do not retry)` in `internal/wire/client.go`, and updated `ServerInstructions`, `skills/what-if/SKILL.md`, and [Question design](../../usage/question-design.md) to distinguish retrieval source fetching vs. action-gate escalation and advisory reading vs. fail-closed gate errors.
