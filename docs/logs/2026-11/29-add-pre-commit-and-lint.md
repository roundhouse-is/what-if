---
type: Log
title: "Add pre-commit hooks and container-backed golangci-lint"
description: "Configured pre-commit autofixers and hygiene gates, added container-backed lint/fix and hook targets to the Makefile, and simplified hex upload ID validation to satisfy staticcheck QF1001."
status: stable
tags: [log, ci, lint, pre-commit]
---

# Add pre-commit hooks and container-backed golangci-lint

Aligned local development gates with GitHub Actions CI so formatting, `golangci-lint`, `go vet`, `go mod tidy`, OKF validation, and public-repo hygiene checks run automatically on commit.

## Summary of changes

- Simplified hex character range validation in `internal/media/store.go` (`isValidUploadID`) to resolve `staticcheck` `QF1001` in CI.
- Added bounded Podman container fallback (`docker.io/golangci/golangci-lint:v2.15.0`) for `make lint` and added `make lint/fix`, `make tidy`, `make hooks/install`, and `make hooks/run`, wiring `lint` into `make check` and `make check/race`.
- Added `.pre-commit-config.yaml` with standard file/format autofixers, `gofmt`, `golangci-lint --fix`, `go vet`, `go mod tidy -diff`, `okf validate docs/`, conventional commits, and checks rejecting em-dashes, en-dashes, machine home paths, and AI trailers.
- Updated `AGENTS.md`, `CONTRIBUTING.md`, and `docs/contribution/development.md` with pre-commit and lint usage.
