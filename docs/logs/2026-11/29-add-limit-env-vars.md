---
type: Log
title: "Add environment variable overrides for media and batch limits"
description: "Wired WHAT_IF_MAX_MEDIA_BYTES, WHAT_IF_MAX_MEDIA_COUNT, WHAT_IF_MAX_ITEMS, and WHAT_IF_MAX_PARALLEL into config loading with positive integer validation and unit tests."
status: stable
tags: [log, config, media]
---

# Add environment variable overrides for media and batch limits

Closed an environment-configuration gap where top-level media and batch limits worked via `config.toml` but had no `WHAT_IF_*` environment variable overrides.

## Summary of changes

- Added `WHAT_IF_MAX_MEDIA_BYTES`, `WHAT_IF_MAX_MEDIA_COUNT`, `WHAT_IF_MAX_ITEMS`, and `WHAT_IF_MAX_PARALLEL` parsing in `internal/config/config.go`, rejecting non-numeric or non-positive (`<= 0`) overrides explicitly.
- Added `TestLimitEnvOverrides` in `internal/config/config_test.go` covering valid overrides, `Redacted()` output, non-positive/invalid rejection, and upload total-quota cross-field checks.
- Documented the four environment variables in `docs/reference/configuration.md`.
