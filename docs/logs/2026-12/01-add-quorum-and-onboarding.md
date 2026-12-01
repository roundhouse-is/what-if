---
type: Log
title: "Add opt-in quorum consensus, what-if init, and hook/CI recipes"
description: "Added opt-in multi-model quorum targets (quorum:<name>), secret-free what-if init host config generator, fail-closed agent/Git/CI recipes, and integration documentation."
status: stable
tags: [log, quorum, init, hooks, ci, cli, mcp]
---

# Add opt-in quorum consensus, what-if init, and hook/CI recipes

Implemented opt-in multi-model consensus and frictionless host/pipeline onboarding across `internal/config`, `internal/wire`, `internal/decide`, `internal/telemetry`, `internal/mcpserver`, `internal/cli`, `skills/what-if`, and the OKF documentation bundle.

## Summary of changes

- **Opt-in multi-model quorum consensus (`[quorums.<name>]`):** Added validated 2-5 member ensembles (`unanimous` or `majority`, configurable `max_jsd` and `require_calibrated`) invoked via `quorum:<name>` across `decide`, `what_if`, Decision Packs, and `stage2_model` batch funnels. Computes linear probability pools and base-2 normalized Jensen-Shannon divergence, propagates refusals and calibration guards cleanly, respects per-member cross-origin passthrough isolation, bounds telemetry labels (`tier="quorum"`, `wire="quorum"`), exposes `quorums[]` via `list_deciders` and `what-if models`, and permits `quorum:<name>` on `decide`/`what_if` under `lock_tiers` while rejecting it on `rerank`.
- **Host & recipe onboarding (`what-if init`):** Added secret-free generators for `claude-code`, `claude-desktop`, `opencode`, `cursor`, `codex`, `mcp-json`, and starter `config-toml` (with atomic `.bak`-guarded JSON/TOML `--write` merges, strict JSONC comment refusal, and `--doctor` diagnostics isolated to `stderr`), plus `--recipe` templates for fail-closed `pre-tool-use` gates, offline `pre-commit` pack linting, and checksum-verified `github-actions` calibration workflows.
- **Usage & reference documentation:** Added `docs/usage/integrations.md`, updated `docs/usage/index.md`, `docs/reference/{cli,configuration,mcp-tools}.md`, and `skills/what-if/SKILL.md`.
