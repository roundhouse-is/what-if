---
type: Log
title: "Harden local media loading with os.OpenRoot and total byte budget"
description: "Migrated local media reads to kernel-confined os.OpenRoot with temp-file staging for audio transcoding and added a 50 MiB max_total_media_bytes cap."
status: stable
tags: [log, media, security, config]
---

# Harden local media loading with os.OpenRoot and total byte budget

Hardened local filesystem media reads against path-to-file-descriptor TOCTOU races and bounded cumulative per-call media payloads across all transports.

## Summary of changes

- Migrated local media file loading in `internal/media/media.go` to `os.OpenRoot`, deriving root-relative candidates lexically without calling `EvalSymlinks` on target file paths, inspecting `f.Stat()` on the confined file descriptor, and rejecting escaping symlinks and traversal atomically.
- Staged non-WAV local audio bytes already read from the `os.Root`-confined descriptor into a private temp file (`what-if-local-*`) before invoking `ffmpeg` transcoding and removed the staged file immediately after transcoding.
- Added `max_total_media_bytes` (`WHAT_IF_MAX_TOTAL_MEDIA_BYTES`, default `52428800` / `50 MiB`, validated `>= max_media_bytes`) across config loading, `Redacted()` output, `decide.NewService`, and `media.Loader.LoadAll` across local, `https://`, and `media://` transports.
- Updated [Configuration reference](../../reference/configuration.md) with `WHAT_IF_MAX_TOTAL_MEDIA_BYTES` and `max_total_media_bytes`.
