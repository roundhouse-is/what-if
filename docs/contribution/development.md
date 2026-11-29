---
type: Guide
title: Development guide
description: How to build, test, validate OKF documentation, and verify containers locally.
status: stable
tags: [contribution, build, testing, containers]
---

# Development guide

## Running checks

The `Makefile` uses host `go` when available and transparently falls back to a cgroup-bounded rootless `docker.io/library/golang:1.26` Podman container when Go is not installed on the host.

```bash
make check        # fmt/check, vet, tidy/check, fast tests, okf validate
make check/race   # full -race test suite + okf validate
make build        # compile static ./bin/what-if binary
make site/build   # render OKF docs and assemble Cloudflare site/dist
make image        # build minimal scratch container image
make image/omni   # build Alpine + ffmpeg container image
```

## Updating documentation

Whenever configuration keys, CLI commands, or MCP schemas change:

1. Update the affected files under `docs/`.
2. Add a dated log entry under `docs/logs/YYYY-MM/` and ensure its month index links to it.
3. Run `make docs/check` to confirm `okf validate docs/` passes with zero errors.
