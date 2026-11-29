---
type: Log
title: "Migrate repository to roundhouse-is/what-if and add release automation"
description: "Moved module and links to roundhouse-is/what-if, upgraded Go dependencies and Alpine base image, pinned GitHub Actions to commit SHAs, and configured Dependabot and Release Please."
status: stable
tags: [log, ci, release, dependencies]
---

# Migrate repository to roundhouse-is/what-if and add release automation

Updated project module paths, container images, GitHub Actions workflows, and documentation to target the canonical `https://github.com/roundhouse-is/what-if` repository.

## Summary of changes

- Updated `go.mod`, internal Go imports, `Makefile`, `Containerfile` (bumping `alpine:3.22` to `alpine:3.24`), docs, Agent Skill metadata, and landing site links to `github.com/roundhouse-is/what-if` and `ghcr.io/roundhouse-is/what-if`.
- Upgraded Go module dependencies to the latest compatible versions via `go get -u ./...` and `go mod tidy`.
- Pinned all actions in `.github/workflows/{ci,release,site}.yml` to verified commit SHAs and added `.github/dependabot.yml` for Go modules, GitHub Actions, and Docker images.
- Added Release Please (`release-please-config.json`, `.release-please-manifest.json` starting at `0.0.0`, and `.github/workflows/release-please.yml`) chaining directly into `.github/workflows/release.yml` on tag release creation.
