---
type: Log
title: "Configure media modalities, local root opt-out, and capability-aware schemas"
description: "Added media_modalities (WHAT_IF_MEDIA_MODALITIES), media_roots opt-out ([] or none), zero-network startup ffmpeg and tier checks for MCP descriptions/schemas, and media capabilities in list_deciders."
status: stable
tags: [log, config, media, mcp, cli]
---

# Configure media modalities, local root opt-out, and capability-aware schemas

Added explicit deployment controls for media modalities and local filesystem media paths, and tailored MCP tool descriptions, schemas, instructions, and diagnostics to reflect active capabilities without probing upstream APIs during session initialization.

## Summary of changes

- Added `media_modalities` and `WHAT_IF_MEDIA_MODALITIES` (default `image,audio,video,file`; accepts subset, `all`, or `none`) plus explicit `media_roots = []` / `["none"]` / `WHAT_IF_MEDIA_ROOTS=none` opt-out for remote HTTP deployments in `internal/config/config.go`.
- Enforced `DisableLocal` and `AllowedModalities` across `media.Loader`, `media.RemoteFetcher`, `media.UploadStore` (`ErrUploadDisallowedModality` -> HTTP `415`), and `decide.Service`.
- Tailored `ServerInstructions`, `decide`/`what_if` input schemas (`media` omission when text-only, narrowed `kind` enum, active transport list, WAV-only hint when `ffmpeg` is missing, and accurate `omni` routing text), and extended `ListDecidersResult` with `media` (`enabled`, `modalities`, `transports`, `ffmpeg_available`).
- Updated `what-if doctor` and `what-if models` diagnostics and synced `docs/reference/configuration.md` and `docs/reference/mcp-tools.md`.
