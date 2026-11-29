package mcpserver

import (
	"fmt"
	"strings"

	"github.com/roundhouse-is/what-if/internal/config"
)

// ServerInstructions builds concise MCP initialization guidance tailored to cfg.
func ServerInstructions(cfg config.Config) string {
	var b strings.Builder
	b.WriteString("what-if evaluates structured, calibrated decisions over state and media in a single pass.\n")
	b.WriteString("Tools:\n")
	b.WriteString("- decide: Evaluate 1..400 typed questions (noul, choice, score")
	if cfg.EnableSpans {
		b.WriteString(", span")
	}
	b.WriteString(") over one state (+ optional media) or a batch items map.\n")
	b.WriteString("- what_if: Compare 2..16 candidate scenarios against one shared question rubric to see ranking deltas and choice flips.\n")
	b.WriteString("- rerank: Rank 1..256 documents against a query via /v1/rerank with automatic System One noul fallback.\n")
	b.WriteString("- list_deciders: Inspect configured model tiers")
	if !cfg.LockTiers {
		b.WriteString(" and live upstream decision models")
	}
	b.WriteString(".\n\n")
	b.WriteString("Rules:\n")
	b.WriteString("- Batch independent checks into one questions map instead of making sequential single-question calls.\n")
	sources := []string{"workspace file paths"}
	if cfg.EnableMediaUpload {
		sources = append(sources, "media://<id> handles from POST /_/media")
	}
	if cfg.AllowRemoteMedia {
		sources = append(sources, "allowlisted https:// URLs")
	}
	b.WriteString("- Pass ")
	switch len(sources) {
	case 1:
		b.WriteString(sources[0])
	case 2:
		b.WriteString(sources[0] + " or " + sources[1])
	default:
		b.WriteString(strings.Join(sources[:len(sources)-1], ", ") + ", or " + sources[len(sources)-1])
	}
	b.WriteString(" in media; never paste raw base64 payloads or guess unprovided local paths.\n")
	b.WriteString("- Respect uncertain=true answers (when confidence is below min_confidence): escalate, ask for missing context, or retry with model=\"accurate\".\n")

	tiers := cfg.ConfiguredTierNames()
	if len(tiers) > 0 {
		fmt.Fprintf(&b, "- Configured tiers: %s. Omit model for automatic routing (fast for text/image, omni for audio/video).", strings.Join(tiers, ", "))
	} else {
		b.WriteString("- Omit model for configured defaults.")
	}
	if cfg.LockTiers {
		b.WriteString(" Tier locking is active: raw model IDs are rejected.")
	}
	b.WriteString("\n- Full decision playbook skill: read skill://what-if/SKILL.md via skills/list or resources/read.")
	return b.String()
}
