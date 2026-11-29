---
type: Log
title: "Enable Skills over MCP for the bundled what-if skill"
description: "Embedded skills/what-if/SKILL.md into the binary and exposed it via the io.modelcontextprotocol/skills extension alongside standard MCP resources."
status: stable
tags: [log, mcp, skills, resources]
---

# Enable Skills over MCP for the bundled what-if skill

Exposed the bundled `skills/what-if/SKILL.md` Agent Skill directly from the `what-if` MCP server using the `io.modelcontextprotocol/skills` extension (SEP-2640).

## Summary of changes

- Added `skills/embed.go` using Go `embed.FS` and included `skills/` in `Containerfile`, `.containerignore`, `Makefile`, and CI `gofmt` checks.
- Implemented `internal/mcpserver/skills.go` declaring capability `extensions["io.modelcontextprotocol/skills"] = {"directoryRead": true}`, registering `skill://what-if/SKILL.md` via `resources/list` and `resources/read`, and serving `skills/list`, `skills/get`, and `resources/directory/read` with SHA-256 content digests.
- Updated `docs/overview.md`, `docs/architecture/system.md`, `docs/usage/quickstart.md`, `docs/reference/mcp-tools.md`, `README.md`, and `site/index.html`.
