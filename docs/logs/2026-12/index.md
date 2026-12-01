# December 2026

* **Feature**: [Add Decision Packs, telemetry metrics/traces, and audit ledger](01-add-packs-telemetry-and-audit.md) - Added TOML/JSON Decision Packs (`pack://<name>`, `lock_packs`, Kleene `when`/`pass_if`, 2-stage batch funnels), Prometheus `/_/metrics` with OTLP/HTTP JSON tracing (`telemetry.*`), and opt-in `0600` NDJSON decision audit ledger (`audit.*`).
* **Feature**: [Add VCR cassettes, wire cache, calibration eval, and question linter](01-add-vcr-cache-eval-and-lint.md) - Added wire-layer VCR record/replay (`--record`/`--replay`), opt-in `os.OpenRoot` response caching (`[cache]` / `--no-cache`), streaming golden-set calibration evaluation (`what-if eval`), and static/semantic question linting (`what-if lint`).
