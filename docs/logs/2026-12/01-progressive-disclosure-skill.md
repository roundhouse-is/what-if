---
type: Log
title: "Adopt progressive disclosure for the bundled Agent Skill"
description: "Tightened skills/what-if/SKILL.md for runtime MCP guidance and split Decision Pack/quorum authoring and CLI workflows into on-demand references/."
status: stable
tags: [log, skills, mcp, progressive-disclosure]
---

# Adopt progressive disclosure for the bundled Agent Skill

Updated the embedded `what-if` Agent Skill (`skills/what-if/`) to cover runtime Decision Pack verdicts, `when`-skipped answers, `span` questions, quorum `disagreement`/`agreement_ratio` semantics, and baseline `what_if` defaults while moving heavy authoring and CLI cookbook material into on-demand `references/*.md` files.

## Summary of changes

- Tightened `skills/what-if/SKILL.md` to stay under 60 lines / 7 KiB with core MCP runtime rules and lazy-load triggers for companion references.
- Added `skills/what-if/references/packs-and-quorums.md` covering Decision Pack schema, Strong Kleene `when`/`pass_if` expression grammar, lint rules (`Q001`-`Q008`, `S001`-`S003`), and `[quorums.<name>]` tuning/diagnostics.
- Added `skills/what-if/references/cli-workflows.md` covering `filter`, `ask`/`compare` exit codes, `lint`, `eval`, `--record`/`--replay` VCR workflows, and `what-if init`.
- Expanded `internal/mcpserver/skills_test.go` to verify `skills/list`, `skills/get`, `resources/list`, `resources/read`, `resources/directory/read`, SHA-256 digests, and compact byte/line budgets across all embedded skill files.
- Updated `docs/reference/mcp-tools.md` and `docs/usage/quickstart.md` to document the `skill://what-if/references/` resources.
