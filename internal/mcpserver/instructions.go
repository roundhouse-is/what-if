package mcpserver

import (
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/pack"
)

// ServerInstructions builds concise MCP initialization guidance tailored to cfg.
func ServerInstructions(cfg config.Config) string {
	return serverInstructions(cfg, lookPathFFmpeg(cfg))
}

func serverInstructions(cfg config.Config, ffmpegAvailable bool) string {
	return serverInstructionsWithPacks(cfg, ffmpegAvailable, nil)
}

func serverInstructionsWithPacks(cfg config.Config, ffmpegAvailable bool, packs *pack.Registry) string {
	var b strings.Builder
	if cfg.MediaEnabled() {
		fmt.Fprintf(&b, "what-if offloads bulk filtering, classification, scoring, %s inspection, and multi-model quorum consensus over state and media in a single calibrated pass; use it after search or retrieval to filter or rank candidates without bloating context, to compare options side-by-side, or before high-stakes actions to run Decision Packs or quorum gates.\n", strings.Join(cfg.EffectiveMediaModalities(), "/"))
	} else {
		b.WriteString("what-if offloads bulk filtering, classification, scoring, and multi-model quorum consensus over state in a single calibrated pass; use it after search or retrieval to filter or rank candidates without bloating context, to compare options side-by-side, or before high-stakes actions to run Decision Packs or quorum gates.\n")
	}
	b.WriteString("Tools:\n")
	b.WriteString("- decide: Batch-filter, classify, triage, or score items after search or retrieval (items + optional filter=\"all\"|\"any\"), run a loaded Decision Pack (pack), or evaluate 1..400 typed checks (noul, choice, score")
	if cfg.EnableSpans {
		b.WriteString(", span")
	}
	b.WriteString(") over one state")
	if cfg.MediaEnabled() {
		b.WriteString(" (+ optional media)")
	}
	b.WriteString(" with optional quorum consensus.\n")
	b.WriteString("- what_if: Compare 2..16 candidate plans, configs, patches, or state scenarios side-by-side against shared criteria to see baseline deltas, rankings, and choice flips.\n")
	b.WriteString("- rerank: Rank 1..256 candidate snippets, logs, or JSON records against a query via /v1/rerank (with calibrated noul fallback) before reading full sources into context.\n")
	b.WriteString("- list_deciders: Inspect configured model tiers, multi-model quorums, Decision Packs, media capabilities")
	if !cfg.LockTiers {
		b.WriteString(", and live upstream decision models")
	}
	b.WriteString(".\n\n")
	b.WriteString("Rules:\n")
	b.WriteString("- Batch independent checks into one questions map (or items map with filter=\"all\"|\"any\") instead of making sequential single-question calls.\n")
	if !cfg.MediaEnabled() {
		b.WriteString("- Media inputs are disabled on this server; evaluate structured text in state only.\n")
	} else {
		var sources []string
		if cfg.LocalMediaEnabled() {
			sources = append(sources, "workspace file paths")
		}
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
		b.WriteString(" in media")
		mods := cfg.EffectiveMediaModalities()
		if len(mods) < len(config.AllMediaModalities) {
			fmt.Fprintf(&b, " (enabled modalities: %s)", strings.Join(mods, ", "))
		}
		b.WriteString("; never paste raw base64 payloads or guess unprovided local paths.")
		b.WriteString(wavOnlyAudioHint(mods, ffmpegAvailable))
		b.WriteString("\n")
	}
	b.WriteString("- Respect uncertain=true answers and uncertain_ids (when confidence falls below min_confidence): during retrieval or triage, inspect the full source or retry with model=\"accurate\"; on action or safety gates, stop and ask the user.\n")
	b.WriteString("- On upstream errors, HTTP 429/5xx, or timeouts, do not retry (transient 429/529 retries already ran): proceed from your own reading for advisory text triage/rerank and say what-if was unavailable, or fail closed on action gates and unread media. Fix invalid tool arguments at most once.\n")

	tiers := cfg.ConfiguredTierNames()
	if len(tiers) > 0 {
		fmt.Fprintf(&b, "- Configured tiers: %s. Omit model for %s.", strings.Join(tiers, ", "), autoRoutingDescription(cfg))
	} else {
		b.WriteString("- Omit model for configured defaults.")
	}
	if cfg.LockTiers {
		b.WriteString(" Tier locking is active: raw model IDs are rejected.")
	}
	if quorums := cfg.ConfiguredQuorumTargets(); len(quorums) > 0 {
		fmt.Fprintf(&b, "\n- Configured quorums: %s (parallel multi-model consensus for high-stakes decide/what_if checks).", strings.Join(quorums, ", "))
	}
	if packs != nil && packs.Len() > 0 {
		fmt.Fprintf(&b, "\n- Loaded decision packs: %s (inspect schemas via pack://<name> resources; pass pack=\"<name>\" on decide/what_if).", strings.Join(packs.Names(), ", "))
	}
	if cfg.LockPacks {
		b.WriteString("\n- Pack locking is active: pass pack=\"<name>\"; ad-hoc questions are disabled.")
	}
	b.WriteString("\n- Full decision playbook skill: read skill://what-if/SKILL.md via skills/list or resources/read.")
	return b.String()
}

func lookPathFFmpeg(cfg config.Config) bool {
	bin := strings.TrimSpace(cfg.FFmpegPath)
	if bin == "" {
		bin = "ffmpeg"
	}
	_, err := exec.LookPath(bin)
	return err == nil
}

func wavOnlyAudioHint(mods []string, ffmpegAvailable bool) string {
	if ffmpegAvailable || !slices.Contains(mods, "audio") {
		return ""
	}
	return " Audio requires 16 kHz mono 16-bit PCM .wav (ffmpeg unavailable)."
}

func autoRoutingDescription(cfg config.Config) string {
	mods := cfg.EffectiveMediaModalities()
	hasAudio := cfg.MediaEnabled() && slices.Contains(mods, "audio")
	hasVideo := cfg.MediaEnabled() && slices.Contains(mods, "video")
	hasImage := cfg.MediaEnabled() && slices.Contains(mods, "image")

	avLabel := ""
	switch {
	case hasAudio && hasVideo:
		avLabel = "audio/video"
	case hasAudio:
		avLabel = "audio"
	case hasVideo:
		avLabel = "video"
	}

	if cfg.HasTier("omni") && avLabel != "" {
		fastScope := "text"
		if hasImage {
			fastScope = "text/image"
		}
		return fmt.Sprintf("automatic routing (fast for %s, omni for %s)", fastScope, avLabel)
	}
	if cfg.HasTier("fast") {
		return "the default fast tier"
	}
	return "configured defaults"
}
