---
type: Log
title: "v0.1 implementation, site theme, containers, and CI/CD"
description: "Implemented the what-if MCP server and CLI in Go, built the Cerulean Steel site and OKF theme, and added minimal container images and GitHub workflows."
status: stable
tags: [log, release, implementation, site, containers, ci]
---

# v0.1 implementation, site theme, containers, and CI/CD

Completed the initial Go implementation, MCP transport layer, developer CLI, landing page, OKF theme, container packaging, and CI/CD workflows for `what-if-mcp`.

## Summary of changes

- Implemented `internal/config`, `internal/media`, `internal/wire`, `internal/decide`, `internal/mcpserver`, and `internal/cli` with `cmd/what-if` entrypoint and bundled `skills/what-if/SKILL.md`.
- Added `--choice id=instructions|opt:desc` support alongside bare `opt1,opt2` option syntax to align CLI flags with documented examples.
- Built `site/theme/` (Cerulean Steel accent, self-hosted IBM Plex Sans and IBM Plex Mono, geometric decision-fork SVG mark) and static Cloudflare Workers site under `site/`.
- Added multi-stage `Containerfile` producing a default non-root `scratch` `runtime` image alongside an `alpine:3.22` `omni` variant with `ffmpeg`, plus `.github/workflows/{ci,release,site}.yml`.
