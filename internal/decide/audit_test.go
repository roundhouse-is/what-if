package decide

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/roundhouse-is/what-if/internal/audit"
	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/media"
	"github.com/roundhouse-is/what-if/internal/telemetry"
	"github.com/roundhouse-is/what-if/internal/wire"
)

func writeAuditTestPNG(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "img.png")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	return p
}

func readAuditEntries(t *testing.T, path string) []audit.Entry {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read audit log %q: %v", path, err)
	}
	var entries []audit.Entry
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var e audit.Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("decode audit line %q: %v", line, err)
		}
		entries = append(entries, e)
	}
	return entries
}

func TestServiceAuditLedgerRedactionAndErrorSanitization(t *testing.T) {
	const secretKey = "audit-upstream-secret-token"
	var failNext bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failNext {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream failure using ` + secretKey + `"}}`))
			return
		}
		switch r.URL.Path {
		case "/v1/rerank":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "rerank-m",
				"results": []map[string]any{
					{"index": 0, "relevance_score": 0.91, "document": map[string]any{"text": "confidential-doc-text"}},
				},
				"usage": map[string]int64{"input_tokens": 4, "output_tokens": 0},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "clef-flash",
				"answers": map[string]any{
					"evidence": map[string]any{
						"type": "span",
						"spans": []map[string]any{
							{"label": "secret_quote", "text": "raw-sensitive-quote", "start": 0, "end": 19, "score": 0.9},
						},
					},
				},
				"usage": map[string]int64{"input_tokens": 12, "output_tokens": 4},
			})
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	pngPath := writeAuditTestPNG(t, dir)
	auditPath := filepath.Join(dir, "ledger.jsonl")

	// 1. Default include_text=false strips raw state, spans[].text, rerank query/docs, and sanitizes secrets.
	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.APIKey = secretKey
	cfg.Wire = "systemone"
	cfg.EnableSpans = true
	cfg.MediaRoots = []string{dir}
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	cfg.Audit = config.AuditConfig{
		Path:        auditPath,
		MaxBytes:    1 << 20,
		IncludeText: false,
	}

	svc := NewService(cfg)
	if err := svc.InitObservability(); err != nil {
		t.Fatalf("InitObservability: %v", err)
	}

	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	ctx := WithCaller(context.Background(), "cli")
	ctx = telemetry.WithIncomingTraceparent(ctx, "00-"+traceID+"-00f067aa0ba902b7-01")

	qs := wire.NewOrderedMap[wire.Question]()
	sc := wire.NewOrderedMap[any]()
	sc.Set("secret_quote", nil)
	qs.Set("evidence", wire.Question{Type: "span", Instructions: "Find quote", SpanCriteria: sc})

	if _, _, err := svc.Decide(ctx, DecideRequest{
		State:     "raw-sensitive-quote in user input",
		HasState:  true,
		Media:     []media.Input{{Path: pngPath}},
		Questions: qs,
	}); err != nil {
		t.Fatalf("Decide failed: %v", err)
	}

	if _, err := svc.Rerank(ctx, "confidential-query", []string{"confidential-doc-text"}, nil, true, ""); err != nil {
		t.Fatalf("Rerank failed: %v", err)
	}

	scenarios := wire.NewOrderedMap[ScenarioInput]()
	scenarios.Set("s1", ScenarioInput{State: "raw-sensitive-quote scenario-1", HasState: true})
	scenarios.Set("s2", ScenarioInput{State: "raw-sensitive-quote scenario-2", HasState: true})
	if _, err := svc.WhatIf(ctx, WhatIfRequest{Scenarios: scenarios, Questions: qs}); err != nil {
		t.Fatalf("WhatIf failed: %v", err)
	}

	failNext = true
	_, _, err := svc.Decide(ctx, DecideRequest{
		State:     "error-case",
		HasState:  true,
		Questions: qs,
	})
	if err == nil {
		t.Fatal("expected Decide failure")
	}

	if err := svc.Close(); err != nil {
		t.Fatalf("svc.Close: %v", err)
	}

	rawBytes, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	rawText := string(rawBytes)
	for _, forbidden := range []string{
		"raw-sensitive-quote",
		"confidential-query",
		"confidential-doc-text",
		secretKey,
	} {
		if strings.Contains(rawText, forbidden) {
			t.Fatalf("audit ledger with include_text=false leaked %q:\n%s", forbidden, rawText)
		}
	}
	if !strings.Contains(rawText, "[REDACTED]") {
		t.Fatalf("expected sanitized [REDACTED] error in audit log:\n%s", rawText)
	}

	entries := readAuditEntries(t, auditPath)
	if len(entries) != 4 {
		t.Fatalf("expected 4 audit entries (decide, rerank, what_if, failed decide), got %d", len(entries))
	}
	if entries[0].TraceID != traceID || entries[0].Caller != "cli" || entries[0].Op != "decide" {
		t.Fatalf("unexpected first audit entry header: %+v", entries[0])
	}
	if !strings.HasPrefix(entries[0].StateSHA256, "sha256:") || len(entries[0].MediaSHA256) != 1 || !strings.HasPrefix(entries[0].MediaSHA256[0], "sha256:") {
		t.Fatalf("expected state_sha256 and media_sha256 digests, got %+v", entries[0])
	}
	if entries[1].Op != "rerank" || !strings.HasPrefix(entries[1].StateSHA256, "sha256:") {
		t.Fatalf("unexpected rerank audit entry: %+v", entries[1])
	}
	if entries[2].Op != "what_if" || entries[2].ItemCount != 2 {
		t.Fatalf("unexpected what_if audit entry: %+v", entries[2])
	}
	if entries[3].Error == "" || strings.Contains(entries[3].Error, secretKey) {
		t.Fatalf("unexpected failed entry Error field: %q", entries[3].Error)
	}

	// 2. include_text=true retains raw state and span text.
	failNext = false
	textAuditPath := filepath.Join(dir, "ledger-text.jsonl")
	cfg.Audit = config.AuditConfig{
		Path:        textAuditPath,
		IncludeText: true,
	}
	svcText := NewService(cfg)
	if err := svcText.InitObservability(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svcText.Decide(ctx, DecideRequest{
		State:     "raw-sensitive-quote kept",
		HasState:  true,
		Questions: qs,
	}); err != nil {
		t.Fatalf("Decide include_text=true failed: %v", err)
	}
	_ = svcText.Close()

	keptBytes, err := os.ReadFile(textAuditPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(keptBytes), "raw-sensitive-quote") {
		t.Fatalf("expected include_text=true to retain state/span text, got:\n%s", keptBytes)
	}

	// 3. Failed batch Decide and failed named-pack WhatIf preserve resolved pack version/sha256, item_count, and nil usage.
	packDir := t.TempDir()
	mustWritePackFile(t, packDir, "audpack.toml", `
schema_version = "1"
name = "audpack"
version = "3.4.5"

[questions.ok]
type = "noul"
instructions = "OK?"
`)
	failAuditPath := filepath.Join(dir, "ledger-pack-fail.jsonl")
	failCfg := config.Default()
	failCfg.MaxItems = 1
	failCfg.PackDirs = []string{packDir}
	failCfg.Audit = config.AuditConfig{Path: failAuditPath}
	failSvc := NewService(failCfg)
	if err := failSvc.InitPacks(); err != nil {
		t.Fatal(err)
	}
	if err := failSvc.InitObservability(); err != nil {
		t.Fatal(err)
	}

	items := wire.NewOrderedMap[any]()
	items.Set("a", "first")
	items.Set("b", "second")
	if _, _, err := failSvc.Decide(ctx, DecideRequest{Pack: "audpack", Items: items}); err == nil {
		t.Fatal("expected batch max_items error")
	}

	oneScenario := wire.NewOrderedMap[ScenarioInput]()
	oneScenario.Set("only_one", ScenarioInput{State: "s1", HasState: true})
	if _, err := failSvc.WhatIf(ctx, WhatIfRequest{Pack: "audpack", Scenarios: oneScenario}); err == nil {
		t.Fatal("expected too few scenarios error")
	}
	_ = failSvc.Close()

	failEntries := readAuditEntries(t, failAuditPath)
	if len(failEntries) != 2 {
		t.Fatalf("expected 2 failure audit entries, got %d", len(failEntries))
	}
	batchErrEntry := failEntries[0]
	if batchErrEntry.Op != "decide_batch" || batchErrEntry.ItemCount != 2 || batchErrEntry.Usage != nil ||
		batchErrEntry.Pack == nil || batchErrEntry.Pack.Version != "3.4.5" || batchErrEntry.Pack.SHA256 == "" || batchErrEntry.Error == "" {
		t.Fatalf("unexpected failed batch audit entry: %+v", batchErrEntry)
	}
	wiErrEntry := failEntries[1]
	if wiErrEntry.Op != "what_if" || wiErrEntry.ItemCount != 1 || wiErrEntry.Usage != nil ||
		wiErrEntry.Pack == nil || wiErrEntry.Pack.Version != "3.4.5" || wiErrEntry.Pack.SHA256 == "" || wiErrEntry.Error == "" {
		t.Fatalf("unexpected failed what_if audit entry: %+v", wiErrEntry)
	}
}
