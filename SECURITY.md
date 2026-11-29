# Security Policy

## Threat model and boundaries

- **Out-of-band media containment:** All file paths passed in `media` are resolved with `filepath.Abs` and `filepath.EvalSymlinks` and verified to reside inside configured `media_roots`. Non-regular files (FIFOs, sockets, device nodes) and files exceeding `max_media_bytes` are rejected.
- **Zero base64 leakage:** Media contents are sniffed by magic bytes and encoded only immediately before outbound HTTP requests. Logs, telemetry, and error messages report type and byte count only.
- **No unauthenticated HTTP exposure by default:** `what-if serve` binds to `127.0.0.1:8790` by default. Remote deployments should set `WHAT_IF_SERVER_TOKEN` (validated via constant-time comparison) or terminate TLS behind an authenticated gateway.
- **Secret handling:** API keys are read from environment variables or files, redacted in diagnostic views, and never written to stderr or tool output.

## Reporting a vulnerability

Please open a private security advisory on the repository host or contact the maintainers directly rather than filing a public issue with exploit details.
