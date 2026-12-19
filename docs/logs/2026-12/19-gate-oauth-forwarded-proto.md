---
type: Log
title: "Gate OAuth X-Forwarded-Proto trust behind auth.trust_proxy_headers"
description: "Prevented untrusted X-Forwarded-Proto headers from rewriting derived RFC 9728 OAuth resource URLs by gating proxy header trust behind auth.trust_proxy_headers (default false)."
status: stable
tags: [log, auth, oauth, security, config]
---

# Gate OAuth X-Forwarded-Proto trust behind auth.trust_proxy_headers

Added an opt-in `auth.trust_proxy_headers` setting (environment variable `WHAT_IF_AUTH_TRUST_PROXY_HEADERS`, default `false`) so `what-if serve` ignores spoofed `X-Forwarded-Proto: https` headers when deriving RFC 9728 protected resource URLs unless explicitly deployed behind a trusted reverse proxy.

## Summary of changes

- Added `AuthConfig.TrustProxyHeaders` (`toml:"trust_proxy_headers"`, env `WHAT_IF_AUTH_TRUST_PROXY_HEADERS`, default `false`) and exposed `"trust_proxy_headers"` in `Config.Redacted()["auth"]`.
- Updated `deriveRequestResourceURL` in `internal/mcpserver/http.go` to require `trustProxy == true` before honoring `X-Forwarded-Proto: https`, passing `cfg.TrustProxyHeaders` and `cfg.Auth.TrustProxyHeaders` from `protectedResourceMetadataHandler` and `oauthMiddleware`.
- Added regression tests in `internal/config/proxy_headers_test.go` and `internal/mcpserver/proxy_proto_test.go` covering defaults, TOML and env overrides, invalid env rejection, `Redacted()` output, spoofed header handling, and explicit `auth.resource` precedence.
- Documented `WHAT_IF_AUTH_TRUST_PROXY_HEADERS` in [Configuration reference](../../reference/configuration.md).
