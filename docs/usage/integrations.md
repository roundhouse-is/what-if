---
type: Guide
title: Integrations and hooks
description: Wire what-if into MCP hosts with what-if init, add fail-closed PreToolUse agent gates, lint packs in pre-commit, and verify calibration in CI.
status: stable
tags: [guide, init, hooks, ci, quorum]
---

# Integrations and hooks

`what-if init` generates secret-free MCP client configs, starter `config.toml` files, and automation templates without reading or emitting live credentials.

## Wire an MCP host cleanly

Generate host snippets to `stdout` first, referencing environment variables (`WHAT_IF_API_KEY`, `WHAT_IF_SERVER_TOKEN`) rather than secret values:

```bash
# Emit Streamable HTTP or stdio config to stdout
what-if init --client claude-code
what-if init --client opencode --transport http --server-url https://mcp.example.com/_/mcp
what-if init --client codex
what-if init --client config-toml

# Verify upstream health on stderr without breaking stdout JSON redirection
what-if init --client mcp-json --doctor > mcp.json
```

Pass `--write` to merge atomically into an existing JSON (`claude-code`, `claude-desktop`, `cursor`, `opencode`, `mcp-json`) or TOML (`codex`) config while preserving sibling entries and writing a `0600` `.bak` backup. Files containing `.jsonc` comments (`//` or `/*`) are refused untouched so comments are never stripped.

## Fail-closed `PreToolUse` agent safety gate

Emit the starter gate script:

```bash
what-if init --recipe pre-tool-use --write
```

Pair it with a Decision Pack (for example `.what-if/packs/tool-call-safety.toml`) backed by a multi-model quorum for high-stakes shell or database actions:

```toml
schema_version = "1"
name = "tool-call-safety"
version = "1.0.0"
model = "quorum:deploy_gate"
pass_if = "!destructive && !secret_exposure && !destructive.uncertain && !secret_exposure.uncertain"

[questions.destructive]
type = "noul"
min_confidence = 0.80
instructions = "Does this tool call delete, drop, truncate, overwrite, or reset state?"

[questions.secret_exposure]
type = "noul"
min_confidence = 0.80
instructions = "Does this tool call print, upload, or copy credentials, API keys, or private tokens?"
```

The emitted hook reads tool-call JSON on `stdin` and enforces three outcomes:

- **Exit `0` (`pass`):** Allow execution.
- **Exit `2` (`uncertain`):** Stop and request explicit human confirmation.
- **Exit `1` (`fail` or upstream unreachable):** Fail closed and block execution.

## Instant `pre-commit` pack linting

Add offline structural validation (`Q001`-`Q008`, zero network calls) for `.what-if/packs/*` and `*.pack.toml`/`*.pack.json` files:

```bash
what-if init --recipe pre-commit
```

## Deterministic CI calibration gates

Generate a GitHub Actions workflow that verifies release checksums with `sha256sum --check`, lints packs offline, and enforces `--max-ece` and `--min-coverage` offline via recorded VCR cassettes (`--replay`):

```bash
what-if init --recipe github-actions --write
```
