---
type: Reference
title: CLI reference
description: Subcommands, flags, input formats, and exit codes for the what-if binary.
status: stable
tags: [reference, cli, flags]
---

# CLI reference

The `what-if` binary serves both MCP hosts (`mcp`, `serve`) and direct shell workflows (`ask`, `compare`, `filter`, `eval`, `lint`, `rerank`, `models`, `doctor`, `init`). Persistent flags work across every subcommand, and exit codes distinguish normal matches, `fail` verdicts, and `uncertain` abstentions for shell scripting and hooks.

> [!TIP]
> Looking for runnable commands with captured terminal and JSON output? See [Usage examples and demos](../usage/examples.md).

## Persistent flags

| Flag | Purpose |
|---|---|
| `--config <path>` | Explicit TOML config file path |
| `--base-url <url>` | Override upstream endpoint base URL |
| `--wire <mode>` | Override wire (`auto`, `systemone`, `openai`, `openrouter`, `liquid`) |
| `--model <id-or-tier>` | Override model, semantic tier, or `quorum:<name>` |
| `--media-root <dir>` | Allowed media root directory (repeatable) |
| `--record <path>` | Record sanitized wire responses to a JSONL VCR cassette |
| `--replay <path>` | Replay wire responses deterministically offline from a JSONL VCR cassette (disables outbound HTTP) |
| `--no-cache` | Bypass local content-addressed disk response cache reads and writes |

## Subcommands

| Command | Purpose | Notable flags |
|---|---|---|
| `what-if mcp` | Run MCP server over `stdio` | Zero stdout logging; logs go to `stderr` |
| `what-if serve` | Run Streamable HTTP MCP server at `/_/mcp` | `--listen` (default `127.0.0.1:8790`) |
| `what-if ask` | Evaluate one state and optional media files | `--state` (`@file` or `-`), `--media`, `--pack`, `--noul`, `--choice`, `--score`, `--span`, `--questions-file`, `--min-confidence`, `--escalate`, `--no-escalate`, `--fail-uncertain`, `--fail-verdict`, `--json` |
| `what-if compare` | Compare 2 to 16 counterfactual scenarios | `--base-state`, `--include-baseline`, `--no-baseline`, `--scenario name=@file`, `--pack`, `--noul`, `--choice`, `--score`, `--span`, `--questions-file`, `--min-confidence`, `--escalate`, `--no-escalate`, `--fail-uncertain`, `--fail-verdict`, `--json` |
| `what-if filter` | Stream and filter `stdin` lines or JSONL records via Kleene `noul` or pack predicates | `--mode` (`all`/`any`), `--input-format` (`auto`/`lines`/`jsonl`), `--field`, `--context`, `--pack`, `--noul`, `--choice`, `--score`, `--span`, `--questions-file`, `--min-confidence`, `--escalate`, `--no-escalate`, `--invert-match` (`-v`), `--on-uncertain` (`drop`/`keep`/`stderr`/`fail`), `--annotate`, `--keep-order`, `--parallel`, `--max-line-bytes` |
| `what-if eval` | Evaluate empirical calibration (ECE, ACE, Brier, log loss, AURC) and confidence cutoffs over a JSONL dataset | `--dataset` (file or `-`), `--pack`, `--noul`, `--choice`, `--score`, `--questions-file`, `--thresholds`, `--bins`, `--target-accuracy`, `--min-confidence`, `--escalate`, `--no-escalate`, `--max-ece`, `--max-brier`, `--min-coverage`, `--parallel`, `--json` |
| `what-if lint` | Validate question schemas and decision packs offline (`Q001`-`Q008`) and optionally via model checks (`S001`-`S003`) | `--pack`, `--noul`, `--choice`, `--score`, `--span`, `--questions-file`, `--semantic`, `--min-confidence`, `--escalate`, `--no-escalate`, `--strict`, `--json` |
| `what-if rerank` | Rank documents against a query | `--query`, `--doc`, `--docs-file`, `--top-n`, `--return-documents`, `--json` |
| `what-if models` | Show configured tiers, quorums, loaded decision packs, and live upstream models | `--no-upstream`, `--json` |
| `what-if doctor` | Validate config, media roots, `ffmpeg`, and upstream connectivity | `--json` |
| `what-if init` | Emit secret-free MCP host configs, starter `config.toml`, bundled Agent Skill files, or hook/CI recipes | `--client` (`claude-code`/`claude-desktop`/`opencode`/`cursor`/`codex`/`mcp-json`/`config-toml`), `--transport` (`stdio`/`http`), `--recipe` (`pre-tool-use`/`pre-commit`/`github-actions`), `--skill`, `--server-url`, `--output`, `--write`, `--force`, `--doctor` |
| `what-if version` | Print build version, commit, and timestamp | None |

`--pack <name-or-path>` loads a Decision Pack from `pack_dirs` or an explicit `.toml`/`.json` path and is mutually exclusive with `--noul`, `--choice`, `--score`, `--span`, and `--questions-file`.

When `--span` (or a pack `span` question) is used on `ask` with a text `--state`, table output appends Unicode rune-offset span highlights (`NO_COLOR` and non-TTY safe).

## Exit codes

| Command | Exit `0` | Exit `1` | Exit `2` |
|---|---|---|---|
| `ask`, `compare` | Evaluation passed (`verdict=pass` if `--fail-verdict`) | Input/upstream error, or `--fail-verdict` received `"fail"` | `--fail-uncertain` saw `uncertain: true`, or `--fail-verdict` received `"uncertain"` |
| `filter` | One or more items emitted to `stdout` (`grep` convention) | Zero items matched cleanly | Input/upstream error, or `--on-uncertain=fail` encountered uncertainty |
| `eval` | Completed and all `--max-ece`, `--max-brier`, `--min-coverage` gates passed | Schema, parse, or I/O error | Calibration or coverage gate breached |
| `lint` | Zero `error` findings (and zero `warn` under `--strict`; `Q008` `info` never fails) | Parse or I/O error | Lint failure |
