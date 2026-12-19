package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/decide"
	"github.com/roundhouse-is/what-if/internal/media"
	"github.com/roundhouse-is/what-if/internal/pack"
	"github.com/roundhouse-is/what-if/internal/version"
	"github.com/roundhouse-is/what-if/internal/wire"
)

const maxRerankDocuments = 256

// New constructs an MCP server exposing decide, what_if, rerank, list_deciders,
// and the bundled what-if skill over the io.modelcontextprotocol/skills extension.
func New(svc *decide.Service) *mcp.Server {
	caps := &mcp.ServerCapabilities{}
	caps.AddExtension(SkillsExtensionID, map[string]any{
		"directoryRead": true,
	})

	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "what-if",
		Version: version.Version,
	}, &mcp.ServerOptions{
		Capabilities: caps,
		Instructions: serverInstructionsWithPacks(svc.Cfg, svc.FFmpegAvailable, svc.Packs),
	})

	if err := registerSkills(srv); err != nil {
		panic(fmt.Sprintf("what-if: register bundled skills: %v", err))
	}
	if err := registerPackResources(srv, svc); err != nil {
		panic(fmt.Sprintf("what-if: register pack resources: %v", err))
	}

	roAnnotations := &mcp.ToolAnnotations{
		ReadOnlyHint:    true,
		IdempotentHint:  true,
		DestructiveHint: boolPtr(false),
		OpenWorldHint:   boolPtr(true),
	}

	decideDesc := "Batch-filter, classify, triage, or score candidate items in parallel after search or retrieval without bloating context (items + filter='all'|'any'), run a loaded .what-if/packs policy gate (pack), or evaluate a state against 1..400 calibrated yes/no, classification, or severity checks (with optional multi-model quorum consensus) in one pass."
	if svc.Cfg.MediaEnabled() {
		decideDesc = fmt.Sprintf("Batch-filter, classify, triage, or score candidate items in parallel after search or retrieval without bloating context (items + filter='all'|'any'), inspect out-of-band media: %s without loading binary or base64 into context, run a loaded .what-if/packs policy gate (pack), or evaluate a state against 1..400 calibrated yes/no, classification, or severity checks (with optional multi-model quorum consensus) in one pass.", strings.Join(svc.Cfg.EffectiveMediaModalities(), ", "))
	}

	srv.AddTool(&mcp.Tool{
		Name:        "decide",
		Title:       "Decide",
		Description: decideDesc,
		InputSchema: buildDecideSchema(svc.Cfg, svc.FFmpegAvailable, svc.Packs),
		Annotations: roAnnotations,
	}, handleDecide(svc))

	srv.AddTool(&mcp.Tool{
		Name:        "what_if",
		Title:       "What-If Comparison",
		Description: "Compare 2..16 candidate plans, configs, patches, or options side-by-side against shared evaluation criteria (counterfactual state or RFC 7396 merge patch) to rank trade-offs, measure baseline deltas, and spot questions whose winning scenario flips.",
		InputSchema: buildWhatIfSchema(svc.Cfg, svc.FFmpegAvailable, svc.Packs),
		Annotations: roAnnotations,
	}, handleWhatIf(svc))

	srv.AddTool(&mcp.Tool{
		Name:        "rerank",
		Title:       "Rerank Documents",
		Description: "Use after search or retrieval to rank 1..256 candidate snippets, logs, commits, documents, or JSON records against a query before loading full sources into context (via POST /v1/rerank with automatic calibrated yes/no fallback).",
		InputSchema: buildRerankSchema(svc.Cfg),
		Annotations: roAnnotations,
	}, handleRerank(svc))

	srv.AddTool(&mcp.Tool{
		Name:        "list_deciders",
		Title:       "List Deciders",
		Description: "List configured semantic tiers, multi-model quorums, loaded .what-if/packs Decision Packs, server media capabilities, and optional live upstream decision models.",
		InputSchema: buildListDecidersSchema(svc.Cfg),
		Annotations: roAnnotations,
	}, handleListDeciders(svc))

	return srv
}

// RunStdio serves MCP requests over stdin/stdout until ctx is cancelled or EOF.
func RunStdio(ctx context.Context, svc *decide.Service) error {
	return New(svc).Run(ctx, &mcp.StdioTransport{})
}

func handleDecide(svc *decide.Service) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx = callContext(ctx, svc.Cfg, req.Extra)
		raw, err := parseObjectArgs(req)
		if err != nil {
			return toolError(ctx, svc.Cfg, err), nil
		}
		if err := rejectUnknownKeys(raw, "state", "media", "items", "pack", "questions", "filter", "model", "min_confidence", "escalate", "cache_key"); err != nil {
			return toolError(ctx, svc.Cfg, err), nil
		}

		var dr decide.DecideRequest
		if v, ok := raw["state"]; ok {
			dr.HasState = true
			if err := json.Unmarshal(v, &dr.State); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid state: %w", err)), nil
			}
		}
		if v, ok := raw["media"]; ok {
			if err := unmarshalUnwrappedContainer(v, '[', &dr.Media); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid media: %w", err)), nil
			}
		}
		if v, ok := raw["items"]; ok {
			if err := unmarshalUnwrappedContainer(v, '{', &dr.Items); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid items: %w", err)), nil
			}
		}
		if v, ok := raw["pack"]; ok {
			if err := json.Unmarshal(v, &dr.Pack); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid pack: %w", err)), nil
			}
		}
		if v, ok := raw["questions"]; ok {
			if err := unmarshalUnwrappedContainer(v, '{', &dr.Questions); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid questions: %w", err)), nil
			}
		}
		if v, ok := raw["filter"]; ok {
			if err := json.Unmarshal(v, &dr.Filter); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid filter: %w", err)), nil
			}
		}
		if v, ok := raw["model"]; ok {
			if err := json.Unmarshal(v, &dr.Model); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid model: %w", err)), nil
			}
		}
		if v, ok := raw["min_confidence"]; ok {
			if err := json.Unmarshal(v, &dr.MinConfidence); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid min_confidence: %w", err)), nil
			}
		}
		if v, ok := raw["escalate"]; ok {
			if err := json.Unmarshal(v, &dr.Escalate); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid escalate: %w", err)), nil
			}
		}
		if v, ok := raw["cache_key"]; ok {
			if err := json.Unmarshal(v, &dr.CacheKey); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid cache_key: %w", err)), nil
			}
		}

		single, batch, err := svc.Decide(ctx, dr)
		if err != nil {
			return toolError(ctx, svc.Cfg, err), nil
		}
		if batch != nil {
			return jsonToolResult(ctx, svc.Cfg, batch)
		}
		return jsonToolResult(ctx, svc.Cfg, single)
	}
}

func handleWhatIf(svc *decide.Service) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx = callContext(ctx, svc.Cfg, req.Extra)
		raw, err := parseObjectArgs(req)
		if err != nil {
			return toolError(ctx, svc.Cfg, err), nil
		}
		if err := rejectUnknownKeys(raw, "base_state", "include_baseline", "scenarios", "pack", "questions", "model", "min_confidence", "escalate"); err != nil {
			return toolError(ctx, svc.Cfg, err), nil
		}

		var wr decide.WhatIfRequest
		if v, ok := raw["base_state"]; ok {
			wr.HasBaseState = true
			if err := json.Unmarshal(v, &wr.BaseState); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid base_state: %w", err)), nil
			}
		}
		if v, ok := raw["include_baseline"]; ok {
			if err := json.Unmarshal(v, &wr.IncludeBaseline); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid include_baseline: %w", err)), nil
			}
		}
		if v, ok := raw["scenarios"]; ok {
			if err := unmarshalUnwrappedContainer(v, '{', &wr.Scenarios); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid scenarios: %w", err)), nil
			}
		}
		if v, ok := raw["pack"]; ok {
			if err := json.Unmarshal(v, &wr.Pack); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid pack: %w", err)), nil
			}
		}
		if v, ok := raw["questions"]; ok {
			if err := unmarshalUnwrappedContainer(v, '{', &wr.Questions); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid questions: %w", err)), nil
			}
		}
		if v, ok := raw["model"]; ok {
			if err := json.Unmarshal(v, &wr.Model); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid model: %w", err)), nil
			}
		}
		if v, ok := raw["min_confidence"]; ok {
			if err := json.Unmarshal(v, &wr.MinConfidence); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid min_confidence: %w", err)), nil
			}
		}
		if v, ok := raw["escalate"]; ok {
			if err := json.Unmarshal(v, &wr.Escalate); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid escalate: %w", err)), nil
			}
		}

		res, err := svc.WhatIf(ctx, wr)
		if err != nil {
			return toolError(ctx, svc.Cfg, err), nil
		}
		return jsonToolResult(ctx, svc.Cfg, res)
	}
}

func handleRerank(svc *decide.Service) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx = callContext(ctx, svc.Cfg, req.Extra)
		raw, err := parseObjectArgs(req)
		if err != nil {
			return toolError(ctx, svc.Cfg, err), nil
		}
		if err := rejectUnknownKeys(raw, "query", "documents", "top_n", "return_documents", "model"); err != nil {
			return toolError(ctx, svc.Cfg, err), nil
		}

		var (
			query           string
			rawDocs         []json.RawMessage
			topN            *int
			returnDocuments bool
			model           string
		)
		if v, ok := raw["query"]; ok {
			if err := json.Unmarshal(v, &query); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid query: %w", err)), nil
			}
		}
		if v, ok := raw["documents"]; ok {
			if err := unmarshalUnwrappedContainer(v, '[', &rawDocs); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid documents: %w", err)), nil
			}
		}
		if v, ok := raw["top_n"]; ok {
			if err := json.Unmarshal(v, &topN); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid top_n: %w", err)), nil
			}
		}
		if v, ok := raw["return_documents"]; ok {
			if err := json.Unmarshal(v, &returnDocuments); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid return_documents: %w", err)), nil
			}
		}
		if v, ok := raw["model"]; ok {
			if err := json.Unmarshal(v, &model); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid model: %w", err)), nil
			}
		}
		if len(rawDocs) > maxRerankDocuments {
			return toolError(ctx, svc.Cfg, fmt.Errorf("documents count %d exceeds maximum %d", len(rawDocs), maxRerankDocuments)), nil
		}
		documents, err := decide.NormalizeRerankDocuments(rawDocs)
		if err != nil {
			return toolError(ctx, svc.Cfg, err), nil
		}
		res, err := svc.Rerank(ctx, query, documents, topN, returnDocuments, model)
		if err != nil {
			return toolError(ctx, svc.Cfg, err), nil
		}
		return jsonToolResult(ctx, svc.Cfg, res)
	}
}

type listDecidersArgs struct {
	IncludeUpstream *bool `json:"include_upstream,omitempty"`
}

func handleListDeciders(svc *decide.Service) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx = callContext(ctx, svc.Cfg, req.Extra)
		raw, err := parseObjectArgsOptional(req)
		if err != nil {
			return toolError(ctx, svc.Cfg, err), nil
		}
		if err := rejectUnknownKeys(raw, "include_upstream"); err != nil {
			return toolError(ctx, svc.Cfg, err), nil
		}
		var in listDecidersArgs
		if req.Params != nil && len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &in); err != nil {
				return toolError(ctx, svc.Cfg, fmt.Errorf("invalid arguments: %w", err)), nil
			}
		}
		includeUpstream := true
		if in.IncludeUpstream != nil {
			includeUpstream = *in.IncludeUpstream
		}
		res, err := svc.ListDeciders(ctx, includeUpstream)
		if err != nil {
			return toolError(ctx, svc.Cfg, err), nil
		}
		return jsonToolResult(ctx, svc.Cfg, res)
	}
}

func parseObjectArgs(req *mcp.CallToolRequest) (map[string]json.RawMessage, error) {
	if req == nil || req.Params == nil || len(req.Params.Arguments) == 0 {
		return nil, errors.New("tool arguments object is required")
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(req.Params.Arguments, &raw); err != nil {
		return nil, fmt.Errorf("arguments must be a JSON object: %w", err)
	}
	if raw == nil {
		return nil, errors.New("tool arguments must be a JSON object")
	}
	return raw, nil
}

func parseObjectArgsOptional(req *mcp.CallToolRequest) (map[string]json.RawMessage, error) {
	if req == nil || req.Params == nil || len(req.Params.Arguments) == 0 {
		return map[string]json.RawMessage{}, nil
	}
	return parseObjectArgs(req)
}

func rejectUnknownKeys(raw map[string]json.RawMessage, allowed ...string) error {
	set := make(map[string]struct{}, len(allowed))
	for _, k := range allowed {
		set[k] = struct{}{}
	}
	for k := range raw {
		if _, ok := set[k]; !ok {
			return fmt.Errorf("unknown argument %q", k)
		}
	}
	return nil
}

func unwrapJSONContainer(raw json.RawMessage, wantDelim byte) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return raw, nil
	}
	var encoded string
	if err := json.Unmarshal(trimmed, &encoded); err != nil {
		return nil, err
	}
	inner := bytes.TrimSpace([]byte(encoded))
	wantName := "object"
	if wantDelim == '[' {
		wantName = "array"
	}
	if len(inner) == 0 || inner[0] != wantDelim {
		return nil, fmt.Errorf("expected JSON %s (got string; pass a native JSON %s)", wantName, wantName)
	}
	if !json.Valid(inner) {
		return nil, fmt.Errorf("malformed JSON %s string (check matching braces/quotes, or pass a native JSON %s)", wantName, wantName)
	}
	return json.RawMessage(inner), nil
}

func unmarshalUnwrappedContainer(raw json.RawMessage, wantDelim byte, dst any) error {
	unwrapped, err := unwrapJSONContainer(raw, wantDelim)
	if err != nil {
		return err
	}
	return json.Unmarshal(unwrapped, dst)
}

func callContext(ctx context.Context, cfg config.Config, extra *mcp.RequestExtra) context.Context {
	owner := callerOwner(ctx, extra, cfg)
	ctx = media.WithOwner(ctx, owner)
	caller := owner
	if caller == "local" {
		if extra != nil && extra.Header != nil {
			caller = "mcp-http"
		} else {
			caller = "mcp-stdio"
		}
	}
	ctx = decide.WithCaller(ctx, caller)
	if !cfg.Auth.Passthrough || extra == nil || extra.Header == nil {
		return ctx
	}
	hasInbound := strings.TrimSpace(cfg.ServerToken) != "" || cfg.Auth.OAuthEnabled()
	if key := extractPassthroughKey(extra.Header, cfg.Auth, hasInbound); key != "" {
		return decide.WithUpstreamAPIKey(ctx, key)
	}
	return ctx
}

func extractPassthroughKey(headers http.Header, cfg config.AuthConfig, hasInboundAuth bool) string {
	headerName := cfg.EffectivePassthroughHeader(hasInboundAuth)
	if headerName == "" || headers == nil {
		return ""
	}
	raw := strings.TrimSpace(headers.Get(headerName))
	if raw == "" {
		return ""
	}
	const prefix = "Bearer "
	if len(raw) >= len(prefix) && strings.EqualFold(raw[:len(prefix)], prefix) {
		return strings.TrimSpace(raw[len(prefix):])
	}
	if strings.EqualFold(headerName, "Authorization") {
		return ""
	}
	return raw
}

func jsonToolResult(ctx context.Context, cfg config.Config, v any) (*mcp.CallToolResult, error) {
	encoded, err := json.Marshal(v)
	if err != nil {
		return toolError(ctx, cfg, fmt.Errorf("encode result: %w", err)), nil
	}
	var structured map[string]any
	if err := json.Unmarshal(encoded, &structured); err != nil {
		return toolError(ctx, cfg, fmt.Errorf("structure result: %w", err)), nil
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(encoded)},
		},
		StructuredContent: structured,
	}, nil
}

func toolError(ctx context.Context, cfg config.Config, err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{
			&mcp.TextContent{Text: cfg.SanitizeErrorWith(err, decide.UpstreamAPIKeyFromContext(ctx))},
		},
	}
}

func applyPackSchema(props map[string]any, baseRequired []string, cfg config.Config, packs *pack.Registry) []string {
	hasPacks := packs != nil && packs.Len() > 0
	if hasPacks {
		desc := "Optional named Decision Pack loaded from pack_dirs (cannot be combined with questions; inspect via pack://<name> resources)."
		if cfg.LockPacks {
			desc = "Required named Decision Pack loaded from pack_dirs while lock_packs is enabled (inspect via pack://<name> resources)."
		}
		props["pack"] = map[string]any{
			"type":        "string",
			"enum":        packs.Names(),
			"description": desc,
		}
	} else if cfg.LockPacks {
		props["pack"] = map[string]any{
			"type":        "string",
			"enum":        []string{},
			"description": "Named Decision Pack required while lock_packs is enabled (no packs currently loaded).",
		}
	}

	required := make([]string, 0, len(baseRequired)+1)
	required = append(required, baseRequired...)
	switch {
	case cfg.LockPacks:
		delete(props, "questions")
		required = append(required, "pack")
	case !hasPacks:
		required = append(required, "questions")
	}
	return required
}

func buildDecideSchema(cfg config.Config, ffmpegAvailable bool, packs *pack.Registry) map[string]any {
	props := map[string]any{
		"state": map[string]any{
			"description": "Structured JSON value, string, or null representing the evaluation subject (or shared context when items is provided).",
		},
		"items":     itemsSchema(cfg),
		"questions": questionsSchema(cfg),
		"filter": map[string]any{
			"type":        "string",
			"enum":        []string{"all", "any"},
			"description": "Optional batch filter over noul questions when items is supplied: 'all' keeps items where every noul is confidently true, 'any' keeps items where at least one noul is confidently true; returns compact matched items, uncertain_ids, and dropped_count.",
		},
		"model": modelPropertySchema(cfg, true),
		"min_confidence": map[string]any{
			"type":        "number",
			"minimum":     0,
			"maximum":     1,
			"description": "Optional abstention threshold in [0, 1].",
		},
		"escalate": map[string]any{
			"type":        "boolean",
			"description": "Optional override for tier cascading: true escalates uncertain answers to tiers.accurate (or tier escalate_to), false disables configured tier escalation.",
		},
		"cache_key": map[string]any{
			"type":        "string",
			"description": "Optional prefix cache key forwarded as prompt_cache_key on /v1/decisions.",
		},
	}
	if cfg.MediaEnabled() {
		props["media"] = mediaArraySchema(cfg, ffmpegAvailable)
	}
	required := applyPackSchema(props, nil, cfg, packs)
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties":           props,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func buildWhatIfSchema(cfg config.Config, ffmpegAvailable bool, packs *pack.Registry) map[string]any {
	scenarioProps := map[string]any{
		"state": map[string]any{"description": "Explicit scenario state replacing base_state."},
		"patch": map[string]any{"description": "RFC 7396 JSON merge patch applied over base_state."},
		"model": modelPropertySchema(cfg, true),
	}
	scenariosDesc := "2 to 16 named scenarios as a native JSON object; each provides either state or RFC 7396 merge patch over base_state, plus optional model."
	if cfg.MediaEnabled() {
		scenarioProps["media"] = mediaArraySchema(cfg, ffmpegAvailable)
		scenariosDesc = "2 to 16 named scenarios as a native JSON object; each provides either state or RFC 7396 merge patch over base_state, plus optional media/model."
	}
	props := map[string]any{
		"base_state": map[string]any{
			"description": "Optional shared baseline JSON state before per-scenario patches.",
		},
		"include_baseline": map[string]any{
			"type":        "boolean",
			"description": "Evaluate base_state as a baseline anchor for signed deltas_vs_base, flips_vs_base, and sensitivity ranking (defaults to true when base_state and at least one scenario patch are present).",
		},
		"scenarios": map[string]any{
			"type":          "object",
			"minProperties": decide.MinWhatIfScenarios,
			"maxProperties": decide.MaxWhatIfScenarios,
			"description":   scenariosDesc,
			"additionalProperties": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties":           scenarioProps,
			},
		},
		"questions": questionsSchema(cfg),
		"model":     modelPropertySchema(cfg, true),
		"min_confidence": map[string]any{
			"type":        "number",
			"minimum":     0,
			"maximum":     1,
			"description": "Optional abstention threshold in [0, 1].",
		},
		"escalate": map[string]any{
			"type":        "boolean",
			"description": "Optional override for tier cascading across scenarios.",
		},
	}
	required := applyPackSchema(props, []string{"scenarios"}, cfg, packs)
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             required,
		"properties":           props,
	}
}

func buildRerankSchema(cfg config.Config) map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"query", "documents"},
		"properties": map[string]any{
			"query": map[string]any{
				"type":        "string",
				"minLength":   1,
				"description": "Query string or relevance criterion.",
			},
			"documents": map[string]any{
				"type":        "array",
				"minItems":    1,
				"maxItems":    maxRerankDocuments,
				"description": "Candidate documents (1..256) as strings or structured JSON objects.",
				"items": map[string]any{
					"oneOf": []any{
						map[string]any{"type": "string"},
						map[string]any{"type": "object"},
					},
				},
			},
			"top_n": map[string]any{
				"type":        "integer",
				"minimum":     1,
				"description": "Maximum number of ranked hits to return.",
			},
			"return_documents": map[string]any{
				"type":        "boolean",
				"default":     false,
				"description": "Echo matched document text alongside index and score.",
			},
			"model": modelPropertySchema(cfg, false),
		},
	}
}

func buildListDecidersSchema(cfg config.Config) map[string]any {
	desc := "Query upstream /v1/models when unlocked."
	if cfg.LockTiers {
		desc = "Upstream catalog is suppressed while lock_tiers is enabled."
	}
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"include_upstream": map[string]any{
				"type":        "boolean",
				"default":     true,
				"description": desc,
			},
		},
	}
}

func modelPropertySchema(cfg config.Config, includeQuorums bool) map[string]any {
	tiers := cfg.ConfiguredTierNames()
	var quorums []string
	if includeQuorums {
		quorums = cfg.ConfiguredQuorumTargets()
	}
	if cfg.LockTiers {
		allowed := make([]string, 0, len(tiers)+len(quorums))
		allowed = append(allowed, tiers...)
		allowed = append(allowed, quorums...)
		desc := "Optional tier name. Tier locking is active; raw model IDs are disabled."
		if len(quorums) > 0 {
			desc = "Optional tier or quorum target name. Tier locking is active; raw model IDs are disabled."
		}
		return map[string]any{
			"type":        "string",
			"enum":        allowed,
			"description": desc,
		}
	}
	routing := autoRoutingDescription(cfg)
	targets := make([]string, 0, len(tiers)+len(quorums))
	targets = append(targets, tiers...)
	targets = append(targets, quorums...)
	desc := fmt.Sprintf("Optional tier name or explicit upstream model ID. Omit for %s.", routing)
	if len(targets) > 0 {
		desc = fmt.Sprintf("Optional tier/quorum name (%s) or upstream model ID. Omit for %s.", strings.Join(targets, ", "), routing)
	}
	return map[string]any{
		"type":        "string",
		"description": desc,
	}
}

func mediaArraySchema(cfg config.Config, ffmpegAvailable bool) map[string]any {
	var sources []string
	if cfg.LocalMediaEnabled() {
		sources = append(sources, "local paths inside media_roots")
	}
	if cfg.EnableMediaUpload {
		sources = append(sources, "uploaded media://<id> handles")
	}
	if cfg.AllowRemoteMedia {
		sources = append(sources, "allowlisted https:// URLs")
	}
	mods := cfg.EffectiveMediaModalities()
	desc := fmt.Sprintf("Optional %s media references (%s) or {path, kind?} objects.", strings.Join(mods, "/"), strings.Join(sources, ", "))
	desc += wavOnlyAudioHint(mods, ffmpegAvailable)
	return map[string]any{
		"type":        "array",
		"description": desc,
		"items": map[string]any{
			"oneOf": []any{
				map[string]any{"type": "string"},
				map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"path"},
					"properties": map[string]any{
						"path": map[string]any{"type": "string"},
						"kind": map[string]any{"type": "string", "enum": mods},
					},
				},
			},
		},
	}
}

func itemsSchema(cfg config.Config) map[string]any {
	out := map[string]any{
		"type":        "object",
		"description": "Optional keyed JSON object of independent records (strings or structured JSON objects such as search hits, tickets, or diffs) to evaluate concurrently against the shared questions (pass as a native JSON object).",
	}
	if cfg.MaxItems > 0 {
		out["maxProperties"] = cfg.MaxItems
	}
	return out
}

func questionsSchema(cfg config.Config) map[string]any {
	types := []string{"noul", "choice", "score"}
	if cfg.EnableSpans {
		types = append(types, "span")
	}
	return map[string]any{
		"type":          "object",
		"minProperties": 1,
		"maxProperties": decide.MaxQuestions,
		"description":   `1 to 400 named decision questions evaluated in one pass. Pass as a native JSON object mapping question IDs to {type, instructions, criteria?, min_confidence?}, e.g. {"urgent":{"type":"noul","instructions":"Needs same-day reply?"}} (do not JSON-stringify).`,
		"additionalProperties": map[string]any{
			"type":     "object",
			"required": []string{"type", "instructions"},
			"properties": map[string]any{
				"type": map[string]any{
					"type": "string",
					"enum": types,
				},
				"instructions": map[string]any{
					"description": "Question prompt or evaluation instruction.",
				},
				"criteria": map[string]any{
					"description": "noul: {true, false}; choice: map<option, desc|null>; score: ordered array lowest..highest.",
				},
				"min_confidence": map[string]any{
					"type":    "number",
					"minimum": 0,
					"maximum": 1,
				},
			},
		},
	}
}

func boolPtr(v bool) *bool { return &v }

// Ensure imports used purely via schema/request alignment remain referenced consistently.
var (
	_ media.Input
	_ wire.Question
)
