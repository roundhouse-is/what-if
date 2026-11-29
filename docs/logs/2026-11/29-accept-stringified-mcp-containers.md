---
type: Log
title: "Accept JSON-encoded map and array arguments in MCP tools"
description: "Added tolerant unwrapping of JSON-stringified map and array tool arguments alongside clearer native-JSON schema descriptions and malformed-JSON diagnostics."
status: stable
tags: [log, mcp, compatibility]
---

# Accept JSON-encoded map and array arguments in MCP tools

Resolved client tool-call failures such as `invalid questions: expected JSON object` when an MCP caller double-serializes `questions`, `items`, `scenarios`, `media`, or `documents` as a JSON string instead of a native JSON object or array.

## Summary of changes

- Added `unwrapJSONContainer` / `unmarshalUnwrappedContainer` in `internal/mcpserver/server.go` so `decide`, `what_if`, and `rerank` unwrap valid JSON-encoded string objects (`{...}`) and arrays (`[...]`) while leaving plain string `state`/`base_state` untouched and surfacing clear errors for malformed or non-JSON strings.
- Clarified schema descriptions on `questions`, `items`, `scenarios`, and `documents` (keeping strict `object`/`array` JSON Schema types) to steer agents toward native JSON containers.
- Added `TestMCPStringifiedContainers` in `internal/mcpserver/server_test.go` and documented the behavior in `docs/reference/mcp-tools.md`.
