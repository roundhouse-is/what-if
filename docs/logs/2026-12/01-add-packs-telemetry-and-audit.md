---
type: Log
title: "Add Decision Packs, telemetry metrics/traces, and audit ledger"
description: "Added TOML/JSON Decision Packs with Kleene when/pass_if evaluation and 2-stage batch funnels, Prometheus metrics and async OTLP/HTTP JSON tracing, and an opt-in 0600 NDJSON decision audit ledger."
status: stable
tags: [log, packs, telemetry, otlp, prometheus, audit, mcp, cli]
---

# Add Decision Packs, telemetry metrics/traces, and audit ledger

Implemented reusable Decision Packs, zero-dependency observability, and opt-in audit logging across `internal/pack`, `internal/telemetry`, `internal/audit`, `internal/config`, `internal/wire`, `internal/decide`, `internal/eval`, `internal/mcpserver`, `internal/cli`, `skills/what-if`, and the OKF documentation bundle.

## Summary of changes

- **Decision Packs and conditional funnels:** Added `internal/pack` for `os.OpenRoot` TOML/JSON pack loading, DAG dependency validation, Kleene 3-valued `when` applicability masking and `pass_if` verdicts, canonical SHA-256 digests, single-pass masking with escalation/cache preservation, and batch `stage = 2` item funnels (`stage2_model`), exposed via `pack://<name>` MCP resources, `pack` / `lock_packs` schemas, and CLI `--pack` / `--fail-verdict` flags across `ask`, `compare`, `filter`, `eval`, `lint`, and `models`.
- **Prometheus metrics and OTLP/HTTP JSON tracing:** Added `internal/telemetry` exposing bounded-cardinality metrics at `GET /_/metrics` (protected by inbound HTTP auth unless `telemetry.metrics_public = true`), incoming W3C `Traceparent` parsing on `/_/mcp`, opt-in upstream `Traceparent` forwarding, and async 1024-span batch export to `<telemetry.otlp_endpoint>/v1/traces`.
- **Opt-in NDJSON audit ledger:** Added `internal/audit` writing append-only NDJSON entries (`0600` rotating `.1` files or `"stderr"`) with caller identity, trace IDs, SHA-256 input/media digests, sanitized errors, and raw text omission (`include_text = false` default).
