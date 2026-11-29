# November 2026

* **Feature**: [Add Windows builds, CI coverage, and path handling](29-add-windows-support.md) - Added `windows/amd64` and `windows/arm64` zip archives, native Windows CI, Windows `file://` URI and `%AppData%` config resolution, and `.gitattributes` LF rules.
* **Migration**: [Migrate repository to roundhouse-is/what-if and add release automation](29-migrate-repo-and-release-automation.md) - Switched module and site URLs to `roundhouse-is/what-if`, upgraded dependencies, pinned Action SHAs, and added Dependabot and Release Please.
* **Feature**: [Add composable OAuth 2.1 Resource Server and caller key pass-through](29-add-oauth-and-passthrough-auth.md) - Composable static bearer, JWKS/JWT + RFC 7662 OAuth 2.1 Resource Server auth, RFC 9728 discovery metadata, and same-origin caller key pass-through.
* **Change**: [Polish the brand, landing page and docs theme](29-polish-brand-and-site.md) - Shared agync design language, fork mark, one palette for landing and docs, and a rewritten landing page.
* **Feature**: [Enable Skills over MCP for the bundled what-if skill](29-enable-skills-over-mcp.md) - Embedded `skills/what-if/SKILL.md` in the binary and exposed `io.modelcontextprotocol/skills` methods (`skills/list`, `skills/get`, `resources/directory/read`) plus standard MCP resources.
* **Implementation**: [v0.1 implementation, site theme, containers, and CI/CD](29-implement-v0-1-and-site.md) - Implemented Go core, MCP server, CLI, Agent Skill, Cloudflare landing site, OKF theme, lightweight containers, and GitHub workflows.
* **Creation**: [Bootstrap what-if documentation](29-bootstrap-what-if-docs.md) - Created initial OKF v0.2 bundle covering overview, architecture, ADRs, reference, usage, and contribution guides.
