# Decisions

Architecture decision records for `what-if-mcp`, one decision per file.

- [ADR 0001: Standard wires and unified tier selector](0001-standard-wires-and-unified-tiers.md) - Route via standard HTTP contracts without custom headers and unify tier + raw model selection.
- [ADR 0002: Out-of-band media loading and containment](0002-out-of-band-media-loading.md) - Accept scoped file paths instead of inline base64 in MCP tool arguments.
- [ADR 0003: Composable HTTP authentication and key pass-through](0003-http-auth-and-passthrough.md) - Serve RFC 9728 metadata, JWKS/RFC 7662 OAuth verification, static bearer tokens, and same-origin caller key pass-through.
