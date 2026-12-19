---
type: Log
title: "Improve agent skill triggers and add what-if init --skill"
description: "Sharpened MCP tool and server trigger text, rewrote SKILL.md around capability gaps, and added what-if init --skill to export the bundled skill to local skill directories."
status: stable
tags: [log, skills, mcp, cli, init]
---

# Improve agent skill triggers and add what-if init --skill

Updated MCP discovery copy, the bundled `what-if` Agent Skill, and CLI onboarding so agent hosts that lazy-load MCP tool schemas or do not mount `io.modelcontextprotocol/skills` can discover when to call `what-if`.

## Summary of changes

- Rewrote `decide`, `what_if`, `rerank`, `list_deciders`, and `ServerInstructions` copy around bulk filtering, classification, scoring, out-of-band media inspection, side-by-side plan comparisons, `.what-if/packs` gates, and multi-model `quorum` consensus without renaming any tool.
- Rewrote `skills/what-if/SKILL.md` frontmatter and routing table around capability gaps and explicit boundaries (`Not for`), keeping jargon (`noul`, `RFC 7396`) out of frontmatter.
- Added `what-if init --skill` (prints `SKILL.md` to `stdout`, or writes `SKILL.md` and `references/*.md` into `.agents/skills/what-if` or `--output <dir>` with `--write`, pre-flighting collisions before writing and backing up overwritten files with `--force`).
- Updated [CLI reference](../../reference/cli.md), [MCP tools reference](../../reference/mcp-tools.md), [Quickstart](../../usage/quickstart.md), [Integrations and hooks](../../usage/integrations.md), [Overview](../../overview.md), and `README.md`.
