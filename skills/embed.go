package skills

import "embed"

// FS embeds the bundled Agent Skill directory so it travels with the MCP server binary.
//
//go:embed what-if
var FS embed.FS
