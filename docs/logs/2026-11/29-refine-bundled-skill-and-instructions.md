---
type: Log
title: "Tighten bundled skill and server instructions media guidance"
description: "Updated the embedded what-if Agent Skill, MCP server instructions, and decide tool summary to cover out-of-band media handles, blinded evidence, batch items, and unprovided path discipline."
status: stable
tags: [log, mcp, skill]
---

# Tighten bundled skill and server instructions media guidance

Aligned `skills/what-if/SKILL.md`, `ServerInstructions`, and the `decide` MCP tool description with recent remote media, batch `items`, and question-design practices.

## Summary of changes

- Updated `skills/what-if/SKILL.md` to reference schema-advertised media modes (`media_roots`, `media://<id>`, allowlisted `https://`), require explicit paths/handles without guessing local filesystem paths, cover `items` batching, blinded raw evidence, `choice` escape options, `list_deciders`, and compact `rerank` (`return_documents: false`).
- Updated `internal/mcpserver/instructions.go` and `internal/mcpserver/server.go` to drop stale "local media" wording and warn against guessing unprovided local paths.
- Added `TestServerInstructionsMediaModes` in `internal/mcpserver/skills_test.go` covering all four `(enable_media_upload, allow_remote_media)` combinations.
- Added an inline "Missing modalities and degraded environments" fallback section to `skills/what-if/SKILL.md` covering unsupported modalities, missing `ffmpeg` (WAV-only audio), locked tiers, and text-only deployments.
