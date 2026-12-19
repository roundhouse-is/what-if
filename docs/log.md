# Change log

Changes to this documentation bundle: pages added, deprecated, or restructured. Software releases and code changes belong in `CHANGELOG.md`.

## 2026-12-19

* **Security**: [December 2026](logs/2026-12/19-harden-local-media-openroot-and-total-cap.md) - Migrated local media loading to `os.OpenRoot` with temp-file audio transcode staging and added `max_total_media_bytes` (`WHAT_IF_MAX_TOTAL_MEDIA_BYTES`, default `50 MiB`).
* **Security fix**: [December 2026](logs/2026-12/19-gate-oauth-forwarded-proto.md) - Gated `X-Forwarded-Proto: https` trust in RFC 9728 OAuth resource URL derivation behind opt-in `auth.trust_proxy_headers` (default `false`, env `WHAT_IF_AUTH_TRUST_PROXY_HEADERS`).
* **Fix**: [December 2026](logs/2026-12/19-fix-pre-tool-use-gate-and-kleene-docs.md) - Changed `pre-tool-use.sh` to fail closed with `exit 2` on fail, uncertain, empty stdin, and errors instead of fail-open `exit 1`, and corrected Strong Kleene `pass_if` uncertainty docs.
* **Feature**: [December 2026](logs/2026-12/19-improve-skill-discovery-and-init.md) - Sharpened MCP tool and server trigger text, rewrote `skills/what-if/SKILL.md` around capability gaps, and added `what-if init --skill` for local skill directory installation.

## 2026-12-01

* **Feature**: [December 2026](logs/2026-12/01-progressive-disclosure-skill.md) - Adopted progressive disclosure for `skills/what-if/` with compact runtime `SKILL.md` and on-demand `references/packs-and-quorums.md` and `references/cli-workflows.md`.
* **Documentation**: [December 2026](logs/2026-12/01-add-usage-examples-and-demos.md) - Added `docs/usage/examples.md` and captured CLI/MCP/telemetry demo outputs across usage guides.
* **Feature**: [December 2026](logs/2026-12/01-add-quorum-and-onboarding.md) - Added opt-in `[quorums.<name>]` multi-model consensus (`quorum:<name>`), secret-free `what-if init` host/config generators, fail-closed `pre-tool-use`/`pre-commit`/`github-actions` recipes, and integration documentation.
* **Feature**: [December 2026](logs/2026-12/01-add-packs-telemetry-and-audit.md) - Added TOML/JSON Decision Packs with Kleene `when`/`pass_if` evaluation and 2-stage batch funnels, Prometheus `/_/metrics`, async OTLP/HTTP JSON tracing, and opt-in `0600` NDJSON decision audit logging.
* **Feature**: [December 2026](logs/2026-12/01-add-vcr-cache-eval-and-lint.md) - Added wire-layer VCR record/replay, `os.OpenRoot` local cache, `what-if eval` empirical calibration evaluator, and `what-if lint` question design linter.

## 2026-11-29

* **Migration**: [November 2026](logs/2026-11/29-migrate-repo-and-release-automation.md) - Migrated module and docs to `roundhouse-is/what-if`, upgraded dependencies, pinned GitHub Actions SHAs, and added Dependabot and Release Please.
* **Feature**: [November 2026](logs/2026-11/29-add-oauth-and-passthrough-auth.md) - Added OAuth 2.1 Resource Server verification (JWKS + RFC 7662), RFC 9728 discovery metadata, and caller key pass-through for `what-if serve`.
* **Feature**: [November 2026](logs/2026-11/29-enable-skills-over-mcp.md) - Exposed bundled `skills/what-if/SKILL.md` over `io.modelcontextprotocol/skills` and MCP resources.
* **Implementation**: [November 2026](logs/2026-11/29-implement-v0-1-and-site.md) - Initial v0.1 binary, MCP server, CLI, Cloudflare site, OKF theme, lightweight containers, and CI/CD workflows.

## 2026-11-01

* **Creation**: [November 2026](logs/2026-11/) - Initial OKF v0.2 documentation bundle for `what-if-mcp`.
