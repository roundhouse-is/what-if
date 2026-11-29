---
type: Log
title: "Add Windows builds, CI coverage, and path handling"
description: "Added Windows amd64/arm64 release zip archives, native Windows CI tests, RFC 8089 file URI drive decoding, %AppData% default config lookup, and LF checkout rules."
status: stable
tags: [log, windows, ci, release]
---

# Add Windows builds, CI coverage, and path handling

Added first-class Windows binary packaging and fixed path, URI, and line-ending assumptions across runtime and test packages.

## Summary of changes

- Added `windows/amd64` and `windows/arm64` `.exe` zip archives in `.github/workflows/release.yml`, a native `test-windows` job (`windows-latest`) in `.github/workflows/ci.yml`, and `GOOS`/`GOARCH` forwarding to container builds in `Makefile`.
- Updated `internal/media/media.go` to normalize RFC 8089 local Windows `file:///C:/...` and `file://localhost/...` URIs into native paths while keeping remote hosts and UNC shares rejected.
- Updated `DefaultConfigPath()` in `internal/config/config.go` to check `%AppData%\what-if\config.toml` on Windows while continuing to honor `XDG_CONFIG_HOME` first across all platforms.
- Simplified `resolveBinary` in `internal/cli/doctor.go` to delegate to `exec.LookPath` so Windows `PATHEXT` lookup resolves executables consistently with `ffmpeg` transcoding.
- Updated Windows-sensitive tests in `internal/media/media_test.go` and `internal/cli/cli_test.go`, added `.gitattributes` to preserve LF bytes for embedded skills, and updated `README.md`, `site/index.html`, and `docs/reference/configuration.md`.
