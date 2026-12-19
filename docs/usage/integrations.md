---
type: Guide
title: Integrations and hooks
description: Wire what-if into MCP hosts with what-if init, add fail-closed PreToolUse agent gates, lint packs in pre-commit, and verify calibration in CI.
status: stable
tags: [guide, init, hooks, ci, quorum]
---

# Integrations and hooks

Moving from one-off prompts to reliable automation means saving reviewed questions, confidence floors, and pass rules in version-controlled Decision Packs (`.what-if/packs/*.toml`), then wiring hosts and hooks to enforce them. `what-if init` generates secret-free MCP client configs, starter `config.toml` files, and automation templates without reading or emitting live credentials.

## From a question to a gate

A gate you can trust takes four steps. Save the questions once, check their wording, measure them on your own cases, then run them before each tool call.

<img src="assets/question-to-gate.svg" alt="Four steps from a question to a gate. 1, Save: a pack in your repo. 2, Check: lint the wording. 3, Measure: calibration on your own cases. 4, Gate: before each tool call, where pass runs, uncertain asks a person, and fail or an unreachable endpoint blocks." width="640" height="404">

| Step | What you do |
|---|---|
| 1. Save | Put the questions, confidence floors and a pass rule in one reviewed file, `.what-if/packs/<name>.toml`. Agents call it by name over MCP. |
| 2. Check | Run `what-if lint --strict`. It flags leading or negative framing, missing "other" options, and checks that belong in code. It works offline, so it fits in `pre-commit`. See [Instant `pre-commit` pack linting](#instant-pre-commit-pack-linting). |
| 3. Measure | Run `what-if eval` on a labelled set. It reports calibration and the confidence floor that meets your accuracy target, and `--max-ece` fails CI when calibration drifts. Recorded answers replay offline. See [Deterministic CI calibration gates](#deterministic-ci-calibration-gates). |
| 4. Gate | Run `what-if init --recipe pre-tool-use`. The hook runs the pack before each tool call: on pass (`exit 0`) the call runs, and on uncertain, fail, empty payload, or an unreachable endpoint it blocks (`exit 2`) with diagnostics on `stderr`. See [Fail-closed `PreToolUse` agent safety gate](#fail-closed-pretooluse-agent-safety-gate). |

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

# Install the embedded Agent Skill so lazy-MCP hosts see triggers before loading tool schemas
what-if init --skill --write
what-if init --skill --write --output ~/.agents/skills/what-if
```

Pairing the local skill directory with the MCP client config lets hosts that do not mount `io.modelcontextprotocol/skills` (or that defer MCP tool descriptions until search) see when to call `what-if`.

Sample `stdout` for `what-if init --client claude-code` (all secrets referenced via environment variables):

```json
{
  "mcpServers": {
    "what-if": {
      "args": [
        "mcp"
      ],
      "command": "what-if",
      "env": {
        "WHAT_IF_API_KEY": "${WHAT_IF_API_KEY}",
        "WHAT_IF_BASE_URL": "http://127.0.0.1:7700"
      }
    }
  }
}
```

Sample `stderr` diagnostics when `--doctor` is combined with `init`:

```text
CHECK             STATUS  DETAIL
config            ok      source=config.toml wire=auto base_url=http://127.0.0.1:7700
api_key           ok      configured (redacted)
auth              ok      modes=static
media_roots       ok      1 root(s) verified
media_modalities  ok      modalities=image,audio,video,file transports=local
ffmpeg            warn    not found (WAV audio and images work; MP3/FLAC/OGG transcoding disabled)
upstream          ok      http://127.0.0.1:7700 reachable (3 decision model(s))
```

Pass `--write` to merge atomically into an existing JSON (`claude-code`, `claude-desktop`, `cursor`, `opencode`, `mcp-json`) or TOML (`codex`) config while preserving sibling entries and writing a `0600` `.bak` backup.

> [!TIP]
> `--write` checks for `.jsonc` comments (`//` or `/*`) before touching any file and refuses edits rather than stripping your comments.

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
pass_if = "!destructive && !secret_exposure"

[questions.destructive]
type = "noul"
min_confidence = 0.80
instructions = "Does this tool call delete, drop, truncate, overwrite, or reset state?"

[questions.secret_exposure]
type = "noul"
min_confidence = 0.80
instructions = "Does this tool call print, upload, or copy credentials, API keys, or private tokens?"
```

The emitted hook reads tool-call JSON on `stdin` and fails closed using two exit codes:

- **Exit `0` (`pass`):** Allow execution.
- **Exit `2` (`uncertain`, `fail`, empty payload, or upstream/config error):** Fail closed and block execution with diagnostics on `stderr` (for `uncertain`, `stderr` instructs the host to request human confirmation). Exit `1` is avoided because Claude Code, Cursor, and Gemini CLI treat `exit 1` as non-blocking (fail-open).

> [!IMPORTANT]
> **Bare predicates already propagate uncertainty.** Under Strong Kleene 3-valued logic (`true && unknown == unknown`, `false && unknown == false`), `!destructive && !secret_exposure` automatically evaluates to `verdict="uncertain"` when any answer is uncertain, refused, or skipped and the remaining answers are false. Appending `&& !destructive.uncertain` turns that case into `verdict="fail"` (hard block) instead of `uncertain`.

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
