# what-if

Single static Go binary (`what-if`) exposing an omni-modal Model Context Protocol (MCP) server and developer CLI over standard System One (`POST /v1/systemone`), OpenAI Decisions (`POST /v1/decisions`), and rerank (`POST /v1/rerank`) endpoints, with zero-header first-class support for Roundhouse.

## Invariants

1. **Standard wires only:** Never require or inject custom `x-roundhouse-*` request headers. Authenticate with standard `Authorization: Bearer <key>` and opportunistically read response headers.
2. **Scoped out-of-band media:** Media paths are validated against `media_roots` via `EvalSymlinks`, sniffed by magic bytes, optionally transcoded to 16 kHz mono 16-bit PCM WAV via `ffmpeg`, and encoded right before HTTP egress. Raw base64 payloads never enter agent context or logs.
3. **Secrets stay out of outputs:** API keys and server tokens never appear in logs, errors, `Redacted()` views, docs, commits, or test fixtures.
4. **Harness-neutral repository:** Do not commit tool-specific files or ad-hoc helper scripts. Keep automation in `Makefile`, `.pre-commit-config.yaml`, and `.github/workflows/`.
5. **Docs move with the change:** `docs/` is an OKF v0.2 bundle. Update `docs/` and add a `docs/logs/YYYY-MM/` entry in the same change when adding or altering concepts, schemas, or CLI contracts.
6. **Public-ready content:** Never commit hostnames, absolute home paths, private URLs, or AI attribution trailers. Use Conventional Commits (summary <= 52 chars).

## Layout

```text
cmd/what-if/      Cobra CLI entrypoint (`mcp`, `serve`, `ask`, `compare`, `rerank`, `models`, `doctor`)
internal/         config, media, wire adapters, decide service, mcpserver, cli, version
skills/what-if/   Open AgentSkills skill (`SKILL.md`) for agent callers
docs/             OKF v0.2 documentation bundle
site/             Static landing site, Cloudflare Worker config, and okf-wiki theme
Containerfile     Multi-stage container (`scratch` default runtime + `alpine` omni variant)
```

## Verification

Run before finishing any change:

```bash
make hooks/install # install pre-commit and commit-msg hooks once per clone
make hooks/run     # run all pre-commit hygiene, fmt, lint, vet, tidy, and docs hooks
make check         # fmt/check, vet, tidy/check, lint, go test -short, okf validate
make check/race    # full -race test suite + lint + docs check
make site/build    # render OKF docs with theme and assemble Cloudflare site dist
```
