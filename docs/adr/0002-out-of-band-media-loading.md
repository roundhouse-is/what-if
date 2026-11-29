---
type: Decision
title: "ADR 0002: Out-of-band media loading and containment"
description: Why agents pass scoped workspace paths instead of base64 media payloads, and how audio transcoding works safely.
status: stable
tags: [adr, security, media, omnimodal]
---

# ADR 0002: Out-of-band media loading and containment

## Context

Omni-modal decision models accept images, audio clips, video clips, and PDFs. Passing base64-encoded media inside MCP JSON arguments bloats the agent's context window by tens of thousands of tokens and risks arbitrary local file exfiltration if paths are not strictly bounded.

## Decision

1. **Out-of-band references only on MCP tools:** Callers pass file paths or `file://` URIs in `media[]` by default. Raw base64 strings are rejected by MCP inputs.
2. **Containment and sniffing:** Every local path is resolved via `filepath.Abs` and `filepath.EvalSymlinks` and verified to sit inside configured `media_roots` as a regular file under `max_media_bytes`. Formats are sniffed from magic bytes, never extensions.
3. **Opt-in remote HTTPS fetch (`allow_remote_media = true`):** Remote HTTP deployments holding presigned object URLs may enable HTTPS fetches restricted to `remote_media_allow_hosts` (exact hostnames or `*.suffix`, never `*`), with dial-time DNS/IP SSRF blocking (loopback, private, link-local, metadata, CGNAT, multicast), redirect allowlist enforcement, credential stripping on redirect, query redaction in errors/metadata, and size caps before decoding. Unencrypted `http://` URLs are always rejected.
4. **Opt-in ephemeral HTTP uploads (`enable_media_upload = true`):** Agents with no shared filesystem or bucket may upload bytes via `POST /_/media` (receiving an opaque `media://<id>` handle) and clean up with `DELETE /_/media/{id}` behind the same inbound auth middleware as `/_/mcp` (non-loopback unauthenticated startup is refused). Uploads are validated on ingest (`max_media_bytes` + magic-byte sniff), isolated inside Go's kernel-enforced `os.OpenRoot` with CSPRNG IDs, bound to the caller's `UserID`, and bounded by TTL plus byte/count quotas. We chose stdlib `os.OpenRoot` over embedding an in-process SQLite VFS (such as `agentfs/sdk/go`) to keep the scratch binary small (`< 11 MB`) and preserve seekable files for `ffmpeg`; operators needing CoW audit trails may mount an external `agentfs` session under `WHAT_IF_MEDIA_ROOTS`.
5. **Bounded WAV transcoding:** Non-WAV audio (`mp3`, `m4a`, `ogg`, `flac`, `webm`) is transcoded via `ffmpeg` to 16 kHz mono 16-bit PCM WAV under a strict timeout and output byte limit, with a clear actionable error when `ffmpeg` is unavailable.

## Consequences

- Agent context overhead stays negligible regardless of media duration or resolution, whether files come from local disk, shared storage, `POST /_/media`, or presigned HTTPS URLs.
- Symlink traversal, private-network SSRF, and cross-tenant handle reuse are blocked by default.
- HTTP `POST /_/media` aligns directly with the emerging out-of-band HTTP upload pattern tracked by MCP `io.modelcontextprotocol/files` once standardized.
- Audio/video payloads work uniformly across `clef-omni` and `lfm3-d1-omni` / `d1.2` engines.
