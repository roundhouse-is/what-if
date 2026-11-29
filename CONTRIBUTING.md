# Contributing

Thank you for contributing to `what-if`.

## Development workflow

1. Keep changes focused and atomic. Use Conventional Commits with a subject line of 52 characters or fewer.
2. Update `docs/` and add a log entry under `docs/logs/YYYY-MM/` in the same change whenever you add or change user-facing behavior, configuration, CLI flags, or schemas.
3. Run the verification suite before opening a pull request:

```bash
make hooks/install # install pre-commit and commit-msg git hooks
make hooks/run     # run all pre-commit hooks across the repository
make lint/fix      # run golangci-lint with autofixes
make check         # format check, go vet, tidy check, golangci-lint, short tests, OKF docs validation
make check/race    # full race-detector test suite + lint + OKF docs validation
make site/build    # render OKF docs and assemble static site into site/dist/
```

## Code standards

- Standard library HTTP, TLS, and JSON primitives are preferred over external dependencies.
- Never log secrets, API keys, or raw base64 media payloads.
- Media loaders must validate paths against configured `media_roots` after symlink resolution.
- Keep committed prose, code comments, and docs free of em-dashes, en-dashes, machine-local paths, and private hostnames.
