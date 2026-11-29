---
type: Log
title: "Add opt-in remote HTTPS media fetch and authenticated upload endpoints"
description: "Added SSRF-protected allowlisted HTTPS media fetching, authenticated ephemeral POST /_/media uploads contained with os.OpenRoot, and multi-tenant owner scoping."
status: stable
tags: [log, media, security, http, mcp]
---

# Add opt-in remote HTTPS media fetch and authenticated upload endpoints

Enabled remote MCP agents to reference media without inlining base64 payloads into JSON-RPC context windows, while keeping both remote fetches and HTTP uploads disabled by default.

## Summary of changes

- Added SSRF-safe `RemoteFetcher` (`allow_remote_media`, `remote_media_allow_hosts`, `remote_media_timeout`) validating HTTPS-only schemes, exact or `*.suffix` host allowlists, dial-time private/link-local/metadata IP blocking, redirect checks, query token redaction, and `max_media_bytes` caps.
- Added kernel-contained `UploadStore` using `os.OpenRoot` (`enable_media_upload`, `media_upload_dir`, `media_upload_ttl`, `media_upload_max_total_bytes`, `media_upload_max_count`) issuing CSPRNG `media://<id>` handles bound to the caller's `UserID`.
- Mounted `POST /_/media` and `DELETE /_/media/{id}` behind the shared HTTP auth middleware in `what-if serve`, refusing unauthenticated upload startup on non-loopback addresses, and added a writable `/tmp` directory to the `scratch` container image.
- Updated `ADR 0002`, configuration and tool reference docs, quickstart guide, and bundled `skills/what-if/SKILL.md`.
