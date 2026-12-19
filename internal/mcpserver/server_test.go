package mcpserver

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/decide"
	"github.com/roundhouse-is/what-if/internal/wire"
)

func TestMCPInMemoryEndToEnd(t *testing.T) {
	dir := t.TempDir()
	pngPath := writeSamplePNG(t, dir, "sample.png")
	wavPath := writeSampleWAV(t, dir, "sample.wav")

	const secretKey = "super-secret-upstream-key"
	var sawRoundhouseReqHeader bool

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k := range r.Header {
			if strings.HasPrefix(strings.ToLower(k), "x-roundhouse") {
				sawRoundhouseReqHeader = true
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-roundhouse-request-id", "req-mcp-123")
		w.Header().Set("x-roundhouse-latency-ms", "4.5")

		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"clef-flash","caps":{"decision":true}},{"id":"clef-omni","caps":{"decision":true}}]}`))
		case r.Method == "POST" && r.URL.Path == "/v1/rerank":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"not found"}}`))
		case r.Method == "POST" && r.URL.Path == "/v1/systemone":
			var req struct {
				Model     string          `json:"model"`
				State     any             `json:"state"`
				Questions json.RawMessage `json:"questions"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)

			var qs map[string]struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(req.Questions, &qs)

			answers := make(map[string]any, len(qs))
			for id, q := range qs {
				switch q.Type {
				case "choice":
					pick := "approve"
					probs := map[string]float64{"approve": 0.85, "reject": 0.15}
					conf := 0.85
					if strings.Contains(toJSONString(req.State), "drop") {
						pick = "reject"
						probs = map[string]float64{"approve": 0.20, "reject": 0.80}
						conf = 0.80
					}
					answers[id] = map[string]any{
						"type":          "choice",
						"choice":        pick,
						"confidence":    conf,
						"probabilities": probs,
					}
				default:
					prob := 0.90
					switch id {
					case "d0":
						prob = 0.25
					case "d1":
						prob = 0.95
					}
					answers[id] = map[string]any{
						"type": "noul",
						"noul": prob,
					}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model":   req.Model,
				"answers": answers,
				"usage":   map[string]int64{"input_tokens": 12, "output_tokens": 4},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	cfg := config.Config{
		BaseURL:       upstream.URL,
		APIKey:        secretKey,
		Wire:          "systemone",
		MinConfidence: 0.65,
		MediaRoots:    []string{dir},
		MaxMediaBytes: 5 << 20,
		MaxMediaCount: 8,
		MaxItems:      16,
		MaxParallel:   4,
		Timeout:       config.Duration{Duration: 5 * time.Second},
		FFmpegTimeout: config.Duration{Duration: 5 * time.Second},
		Tiers: map[string]config.TierConfig{
			"fast": {Model: "clef-flash"},
			"omni": {Model: "clef-omni"},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ct, st := mcp.NewInMemoryTransports()
	svc := decide.NewService(cfg)
	srv := New(svc)
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		_ = srv.Run(ctx, st)
	}()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	defer func() { _ = session.Close() }()

	toolsRes, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(toolsRes.Tools) != 4 {
		t.Fatalf("expected 4 tools, got %d", len(toolsRes.Tools))
	}

	// 1. decide with PNG + WAV inside media_roots -> should auto-route to omni.
	decRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"state": "inspect media",
			"media": []any{pngPath, wavPath},
			"questions": map[string]any{
				"clear": map[string]any{
					"type":         "noul",
					"instructions": "Is the recording clear?",
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CallTool(decide): %v", err)
	}
	if decRes.IsError {
		t.Fatalf("decide returned tool error: %s", toolText(decRes))
	}
	var decPayload struct {
		Model   string         `json:"model"`
		Tier    string         `json:"tier"`
		Meta    map[string]any `json:"meta"`
		Answers map[string]any `json:"answers"`
	}
	mustDecodeToolJSON(t, decRes, &decPayload)
	if decPayload.Model != "clef-omni" || decPayload.Tier != "omni" {
		t.Fatalf("expected auto omni routing, got model=%q tier=%q", decPayload.Model, decPayload.Tier)
	}

	// 2. Out-of-root file must return IsError=true without crashing server or leaking secret.
	badRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"media": []any{"/etc/passwd"},
			"questions": map[string]any{
				"q": map[string]any{"type": "noul", "instructions": "x"},
			},
		},
	})
	if err != nil {
		t.Fatalf("CallTool(bad media) protocol err: %v", err)
	}
	if !badRes.IsError {
		t.Fatalf("expected IsError=true for escaped media path")
	}
	if strings.Contains(toolText(badRes), secretKey) {
		t.Fatalf("secret leaked in tool error")
	}

	// 3. what_if detects choice flip.
	wiRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "what_if",
		Arguments: map[string]any{
			"base_state": map[string]any{"action": "keep"},
			"scenarios": map[string]any{
				"keep": map[string]any{"patch": map[string]any{"note": "unchanged"}},
				"drop": map[string]any{"patch": map[string]any{"action": "drop"}},
			},
			"questions": map[string]any{
				"verdict": map[string]any{
					"type":         "choice",
					"instructions": "Approve change?",
					"criteria":     map[string]any{"approve": "safe", "reject": "risky"},
				},
			},
		},
	})
	if err != nil || wiRes.IsError {
		t.Fatalf("CallTool(what_if): err=%v isErr=%v text=%s", err, wiRes != nil && wiRes.IsError, toolText(wiRes))
	}
	var wiPayload struct {
		Comparison map[string]struct {
			Flipped *bool `json:"flipped"`
		} `json:"comparison"`
	}
	mustDecodeToolJSON(t, wiRes, &wiPayload)
	if wiPayload.Comparison["verdict"].Flipped == nil || !*wiPayload.Comparison["verdict"].Flipped {
		t.Fatalf("expected flipped=true in comparison: %+v", wiPayload.Comparison)
	}

	// 4. rerank fallback via System One noul when /v1/rerank returns 404.
	rrRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "rerank",
		Arguments: map[string]any{
			"query":            "database outage",
			"documents":        []string{"alpha first", "alpha second"},
			"return_documents": true,
		},
	})
	if err != nil || rrRes.IsError {
		t.Fatalf("CallTool(rerank): err=%v isErr=%v text=%s", err, rrRes != nil && rrRes.IsError, toolText(rrRes))
	}
	var rrPayload struct {
		Results []struct {
			Index    int    `json:"index"`
			Document string `json:"document"`
		} `json:"results"`
	}
	mustDecodeToolJSON(t, rrRes, &rrPayload)
	if len(rrPayload.Results) != 2 || rrPayload.Results[0].Index != 1 || rrPayload.Results[0].Document != "alpha second" {
		t.Fatalf("unexpected rerank fallback ordering: %+v", rrPayload)
	}

	// 5. list_deciders returns tiers and upstream models.
	ldRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "list_deciders",
	})
	if err != nil || ldRes.IsError {
		t.Fatalf("CallTool(list_deciders): err=%v isErr=%v", err, ldRes != nil && ldRes.IsError)
	}
	var ldPayload decide.ListDecidersResult
	mustDecodeToolJSON(t, ldRes, &ldPayload)
	if !ldPayload.UpstreamOK || len(ldPayload.Models) != 2 {
		t.Fatalf("unexpected list_deciders result: %+v", ldPayload)
	}

	if sawRoundhouseReqHeader {
		t.Fatalf("upstream observed forbidden x-roundhouse-* request header")
	}

	cancel()
	_ = session.Close()
	<-serverDone
}

func TestDynamicSchemasLockTiersAndSpans(t *testing.T) {
	cfg := config.Config{
		BaseURL:     "http://127.0.0.1:7700",
		Wire:        "systemone",
		LockTiers:   true,
		EnableSpans: true,
		Tiers: map[string]config.TierConfig{
			"fast":     {Model: "m1"},
			"accurate": {Model: "m2"},
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ct, st := mcp.NewInMemoryTransports()
	srv := New(decide.NewService(cfg))
	go func() { _ = srv.Run(ctx, st) }()

	client := mcp.NewClient(&mcp.Implementation{Name: "schema-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = session.Close() }()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	for _, tl := range tools.Tools {
		if tl.Name != "decide" {
			continue
		}
		raw, _ := json.Marshal(tl.InputSchema)
		s := string(raw)
		if !strings.Contains(s, `"enum":["fast","accurate"]`) {
			t.Fatalf("expected locked tier enum on model schema, got %s", s)
		}
		if !strings.Contains(s, `"span"`) {
			t.Fatalf("expected span in question type enum when EnableSpans=true, got %s", s)
		}
	}
}

func TestStreamableHTTPServerAndAuth(t *testing.T) {
	const upstreamKey = "upstream-secret-xyz"
	const serverTok = "mcp-gateway-token-123"

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"clef-flash","caps":{"decision":true}}]}`))
	}))
	defer upstream.Close()

	cfg := config.Config{
		BaseURL:     upstream.URL,
		APIKey:      upstreamKey,
		ServerToken: serverTok,
		Wire:        "systemone",
		MediaRoots:  []string{t.TempDir()},
		Timeout:     config.Duration{Duration: 5 * time.Second},
		Tiers: map[string]config.TierConfig{
			"fast": {Model: "clef-flash"},
		},
	}
	svc := decide.NewService(cfg)
	ts := httptest.NewServer(NewHTTPHandler(svc))
	defer ts.Close()

	// /healthz stays accessible and redacted.
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	var healthBuf bytes.Buffer
	_, _ = healthBuf.ReadFrom(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz status = %d", resp.StatusCode)
	}
	bodyStr := healthBuf.String()
	if strings.Contains(bodyStr, upstreamKey) || strings.Contains(bodyStr, serverTok) {
		t.Fatalf("secret exposed in /healthz: %s", bodyStr)
	}
	if strings.Contains(bodyStr, `"config"`) || strings.Contains(bodyStr, `"base_url"`) || strings.Contains(bodyStr, `"media_roots"`) {
		t.Fatalf("topology exposed in /healthz: %s", bodyStr)
	}

	// Unauthenticated /_/mcp returns 401.
	unauthResp, err := http.Post(ts.URL+"/_/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST unauthenticated: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", unauthResp.StatusCode)
	}

	// Authenticated Streamable HTTP client connects and calls list_deciders.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client := mcp.NewClient(&mcp.Implementation{Name: "http-test", Version: "1.0.0"}, nil)
	httpClient := &http.Client{
		Transport: bearerRT{token: serverTok, base: http.DefaultTransport},
	}
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   ts.URL + "/_/mcp",
		HTTPClient: httpClient,
	}, nil)
	if err != nil {
		t.Fatalf("StreamableClientTransport connect: %v", err)
	}
	defer func() { _ = session.Close() }()

	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "list_deciders"})
	if err != nil || res.IsError {
		t.Fatalf("HTTP CallTool(list_deciders): err=%v res=%+v", err, res)
	}
}

type bearerRT struct {
	token string
	base  http.RoundTripper
}

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	clone.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(clone)
}

func writeSamplePNG(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 15, G: 95, B: 168, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("WriteFile png: %v", err)
	}
	return p
}

func writeSampleWAV(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+4))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16000))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(32000))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4))
	buf.Write([]byte{0, 0, 1, 0})
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("WriteFile wav: %v", err)
	}
	return p
}

func toolText(res *mcp.CallToolResult) string {
	if res == nil || len(res.Content) == 0 {
		return ""
	}
	if tc, ok := res.Content[0].(*mcp.TextContent); ok {
		return tc.Text
	}
	return ""
}

func mustDecodeToolJSON(t *testing.T, res *mcp.CallToolResult, out any) {
	t.Helper()
	txt := toolText(res)
	if txt == "" {
		t.Fatalf("empty text content in CallToolResult")
	}
	if err := json.Unmarshal([]byte(txt), out); err != nil {
		t.Fatalf("unmarshal tool result %q: %v", txt, err)
	}
}

func toJSONString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestMCPStringifiedContainers(t *testing.T) {
	dir := t.TempDir()
	pngPath := writeSamplePNG(t, dir, "sample.png")

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "POST" && r.URL.Path == "/v1/rerank":
			var rr struct {
				Model     string   `json:"model"`
				Query     string   `json:"query"`
				Documents []string `json:"documents"`
			}
			_ = json.NewDecoder(r.Body).Decode(&rr)
			if len(rr.Documents) != 2 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": rr.Model,
				"results": []map[string]any{
					{"index": 1, "relevance_score": 0.92},
					{"index": 0, "relevance_score": 0.14},
				},
				"usage": map[string]int64{"total_tokens": 12},
			})
		case r.Method == "POST" && r.URL.Path == "/v1/systemone":
			var req struct {
				Model     string          `json:"model"`
				Questions json.RawMessage `json:"questions"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			var qs wire.OrderedMap[struct {
				Type string `json:"type"`
			}]
			_ = json.Unmarshal(req.Questions, &qs)
			answers := wire.NewOrderedMap[any]()
			for _, entry := range qs.Entries {
				switch entry.Value.Type {
				case "choice":
					answers.Set(entry.Key, map[string]any{
						"type":          "choice",
						"choice":        "billing",
						"confidence":    0.91,
						"probabilities": map[string]float64{"billing": 0.91, "technical": 0.04, "account": 0.03, "other": 0.02},
					})
				default:
					answers.Set(entry.Key, map[string]any{
						"type":       "noul",
						"noul":       0.93,
						"confidence": 0.86,
					})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model":   req.Model,
				"answers": answers,
				"usage":   map[string]int64{"input_tokens": 20, "output_tokens": 0},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	cfg := config.Config{
		BaseURL:       upstream.URL,
		Wire:          "systemone",
		MinConfidence: 0.60,
		MediaRoots:    []string{dir},
		MaxMediaBytes: 1 << 20,
		MaxMediaCount: 4,
		MaxItems:      16,
		MaxParallel:   4,
		Timeout:       config.Duration{Duration: 5 * time.Second},
		FFmpegTimeout: config.Duration{Duration: 5 * time.Second},
		Tiers: map[string]config.TierConfig{
			"fast":     {Model: "clef-flash"},
			"accurate": {Model: "clef-27b"},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ct, st := mcp.NewInMemoryTransports()
	srv := New(decide.NewService(cfg))
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		_ = srv.Run(ctx, st)
	}()

	client := mcp.NewClient(&mcp.Implementation{Name: "string-compat-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	defer func() { _ = session.Close() }()

	// 1. decide accepts valid JSON-encoded strings for questions and media while preserving key order.
	validQuestionsStr := `{
		"urgent": {
			"type": "noul",
			"instructions": "Is this support ticket urgent (needs same-day human handling)?",
			"criteria": {
				"true": "Requires immediate/same-day human intervention: financial loss, security, or blocked customer",
				"false": "Can be handled in normal queue order without immediate escalation"
			}
		},
		"category": {
			"type": "choice",
			"instructions": "What is the ticket about?",
			"criteria": {
				"billing": "Payments, charges, invoices, refunds",
				"technical": "Product or system malfunction",
				"account": "Login, access, account settings",
				"other": "None of the above or too vague to tell"
			}
		}
	}`
	decideRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"state":          map[string]any{"ticket_text": "card charged twice"},
			"media":          toJSONString([]string{pngPath}),
			"questions":      validQuestionsStr,
			"model":          "accurate",
			"min_confidence": 0.6,
		},
	})
	if err != nil || decideRes.IsError {
		t.Fatalf("decide with stringified containers failed: err=%v text=%s", err, toolText(decideRes))
	}
	var out decide.DecideResult
	mustDecodeToolJSON(t, decideRes, &out)
	if out.Model != "clef-27b" || len(out.Answers.Entries) != 2 ||
		out.Answers.Entries[0].Key != "urgent" || out.Answers.Entries[1].Key != "category" {
		t.Fatalf("unexpected decide output or key ordering: %+v", out)
	}

	// 2. Malformed/truncated JSON object string (missing closing '}') gives an actionable error.
	badQuestionsStr := `{"urgent": {"type": "noul", "instructions": "Urgent?"}, "category": {"type": "choice", "instructions": "Topic?", "criteria": {"billing": "Charges", "other": "Other"}}`
	malRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"state":     "card charged twice",
			"questions": badQuestionsStr,
		},
	})
	if err != nil {
		t.Fatalf("transport error on malformed stringified questions: %v", err)
	}
	if !malRes.IsError || !strings.Contains(toolText(malRes), "malformed JSON object string") ||
		!strings.Contains(toolText(malRes), "pass a native JSON object") {
		t.Fatalf("unexpected malformed questions result: isError=%v text=%q", malRes.IsError, toolText(malRes))
	}

	// 3. Plain non-JSON string clarifies native JSON object expectation.
	plainRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"state":     "card charged twice",
			"questions": "is it urgent?",
		},
	})
	if err != nil {
		t.Fatalf("transport error on plain string questions: %v", err)
	}
	if !plainRes.IsError || !strings.Contains(toolText(plainRes), "expected JSON object (got string; pass a native JSON object)") {
		t.Fatalf("unexpected plain string questions result: isError=%v text=%q", plainRes.IsError, toolText(plainRes))
	}

	// 4. what_if accepts JSON-encoded strings for scenarios and questions.
	whatIfRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "what_if",
		Arguments: map[string]any{
			"base_state": `{"ticket":"double charge"}`,
			"scenarios":  `{"a":{"patch":{"reply":"Wait"}},"b":{"patch":{"reply":"Refund now"}}}`,
			"questions":  `{"urgent":{"type":"noul","instructions":"Urgent?"}}`,
		},
	})
	if err != nil || whatIfRes.IsError {
		t.Fatalf("what_if with stringified args failed: err=%v text=%s", err, toolText(whatIfRes))
	}

	// 5. rerank accepts JSON-encoded string array for documents.
	rerankRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "rerank",
		Arguments: map[string]any{
			"query":     "double charge",
			"documents": `["password reset", "duplicate billing refund"]`,
		},
	})
	if err != nil || rerankRes.IsError {
		t.Fatalf("rerank with stringified documents failed: err=%v text=%s", err, toolText(rerankRes))
	}

	cancel()
	_ = session.Close()
	<-serverDone
}

func TestMCPModalitySchemasAndEnforcement(t *testing.T) {
	dir := t.TempDir()
	pngPath := writeSamplePNG(t, dir, "sample.png")

	connect := func(t *testing.T, svc *decide.Service) *mcp.ClientSession {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		t.Cleanup(cancel)
		ct, st := mcp.NewInMemoryTransports()
		srv := New(svc)
		go func() { _ = srv.Run(ctx, st) }()
		client := mcp.NewClient(&mcp.Implementation{Name: "modality-schema-test", Version: "1.0.0"}, nil)
		sess, err := client.Connect(ctx, ct, nil)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		t.Cleanup(func() { _ = sess.Close() })
		return sess
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. Text-only server (media_modalities = []) omits media from decide and what_if schemas and rejects media inputs.
	textCfg := config.Default()
	textCfg.MediaModalities = []string{}
	textCfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	textCfg.Tiers["omni"] = config.TierConfig{Model: "clef-omni"}
	textSess := connect(t, decide.NewService(textCfg))

	toolsRes, err := textSess.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools(text-only): %v", err)
	}
	for _, tl := range toolsRes.Tools {
		raw, _ := json.Marshal(tl.InputSchema)
		s := string(raw)
		switch tl.Name {
		case "decide", "what_if":
			if strings.Contains(s, `"media"`) {
				t.Fatalf("expected %s schema to omit media when text-only, got %s", tl.Name, s)
			}
			if tl.Name == "decide" && strings.Contains(tl.Description, "media") {
				t.Fatalf("expected decide description to omit media when text-only, got %q", tl.Description)
			}
		}
	}

	ldTextRes, err := textSess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "list_deciders",
		Arguments: map[string]any{"include_upstream": false},
	})
	if err != nil || ldTextRes.IsError {
		t.Fatalf("list_deciders(text-only): err=%v res=%+v", err, ldTextRes)
	}
	var ldText decide.ListDecidersResult
	mustDecodeToolJSON(t, ldTextRes, &ldText)
	if ldText.Media.Enabled || len(ldText.Media.Modalities) != 0 || !slices.Equal(ldText.Media.Transports, []string{"local"}) {
		t.Fatalf("unexpected text-only media capabilities: %+v", ldText.Media)
	}

	rejectMediaRes, err := textSess.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"media":     []string{pngPath},
			"questions": map[string]any{"ok": map[string]any{"type": "noul", "instructions": "Clear?"}},
		},
	})
	if err != nil || !rejectMediaRes.IsError || !strings.Contains(toolText(rejectMediaRes), "disabled") {
		t.Fatalf("expected text-only decide with media to fail cleanly, got err=%v res=%s", err, toolText(rejectMediaRes))
	}
	rejectEmptyRes, err := textSess.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"questions": map[string]any{"ok": map[string]any{"type": "noul", "instructions": "Clear?"}},
		},
	})
	if err != nil || !rejectEmptyRes.IsError || toolText(rejectEmptyRes) != "either state or items must be provided" {
		t.Fatalf("expected text-only missing-state error without media, got err=%v text=%q", err, toolText(rejectEmptyRes))
	}

	// 2. Upload-only + image,audio without ffmpeg or omni narrows enum, removes media_roots, adds WAV note, omits omni hint.
	subCfg := config.Default()
	subCfg.MediaRoots = []string{}
	subCfg.EnableMediaUpload = true
	subCfg.MediaModalities = []string{"image", "audio"}
	subCfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	subSvc := decide.NewService(subCfg)
	subSvc.FFmpegAvailable = false
	subSess := connect(t, subSvc)

	subTools, err := subSess.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools(subset): %v", err)
	}
	for _, tl := range subTools.Tools {
		if tl.Name != "decide" {
			continue
		}
		raw, _ := json.Marshal(tl.InputSchema)
		s := string(raw)
		var schemaDoc struct {
			Properties map[string]struct {
				Description string `json:"description"`
			} `json:"properties"`
		}
		_ = json.Unmarshal(raw, &schemaDoc)
		mediaDesc := schemaDoc.Properties["media"].Description
		modelDesc := schemaDoc.Properties["model"].Description
		if !strings.Contains(tl.Description, "out-of-band media: image, audio") {
			t.Fatalf("expected decide description to list enabled modalities, got %q", tl.Description)
		}
		if !strings.Contains(s, `"enum":["image","audio"]`) {
			t.Fatalf("expected narrowed media.kind enum in schema, got %s", s)
		}
		if strings.Contains(s, "media_roots") {
			t.Fatalf("did not expect media_roots when local media is disabled, got %s", s)
		}
		if !strings.Contains(mediaDesc, "uploaded media://<id> handles") {
			t.Fatalf("expected upload handle hint in media description, got %q", mediaDesc)
		}
		if !strings.Contains(mediaDesc, "16 kHz mono 16-bit PCM .wav") {
			t.Fatalf("expected WAV-only note when ffmpeg is unavailable, got %q", mediaDesc)
		}
		if strings.Contains(modelDesc, "omni") || strings.Contains(s, "omni") {
			t.Fatalf("did not expect omni routing note without omni tier, got %s", s)
		}
	}

	ldSubRes, err := subSess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "list_deciders",
		Arguments: map[string]any{"include_upstream": false},
	})
	if err != nil || ldSubRes.IsError {
		t.Fatalf("list_deciders(subset): err=%v res=%+v", err, ldSubRes)
	}
	var ldSub decide.ListDecidersResult
	mustDecodeToolJSON(t, ldSubRes, &ldSub)
	if !ldSub.Media.Enabled || !slices.Equal(ldSub.Media.Modalities, []string{"image", "audio"}) ||
		!slices.Equal(ldSub.Media.Transports, []string{"upload"}) || ldSub.Media.FFmpegAvailable {
		t.Fatalf("unexpected subset media capabilities: %+v", ldSub.Media)
	}

	localRejectRes, err := subSess.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"media":     []string{pngPath},
			"questions": map[string]any{"ok": map[string]any{"type": "noul", "instructions": "Clear?"}},
		},
	})
	if err != nil || !localRejectRes.IsError || !strings.Contains(toolText(localRejectRes), "local filesystem media paths are disabled") {
		t.Fatalf("expected local path rejection when media_roots is empty, got err=%v text=%q", err, toolText(localRejectRes))
	}

	// 3. With ffmpeg and omni tier available, WAV note is omitted and omni routing reflects enabled modalities.
	omniCfg := subCfg
	omniCfg.Tiers["omni"] = config.TierConfig{Model: "clef-omni"}
	omniSvc := decide.NewService(omniCfg)
	omniSvc.FFmpegAvailable = true
	omniSess := connect(t, omniSvc)

	omniTools, err := omniSess.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools(omni): %v", err)
	}
	for _, tl := range omniTools.Tools {
		if tl.Name != "decide" {
			continue
		}
		raw, _ := json.Marshal(tl.InputSchema)
		s := string(raw)
		if strings.Contains(s, "ffmpeg unavailable") {
			t.Fatalf("did not expect ffmpeg unavailable note when FFmpegAvailable=true, got %s", s)
		}
		if !strings.Contains(s, "fast for text/image, omni for audio") {
			t.Fatalf("expected modality-accurate omni routing note, got %s", s)
		}
	}
}

func TestMCPFilterAndStructuredRerankAndUsage(t *testing.T) {
	var seenRerankDocs []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "POST" && r.URL.Path == "/v1/rerank":
			var req struct {
				Model     string   `json:"model"`
				Documents []string `json:"documents"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			seenRerankDocs = append([]string(nil), req.Documents...)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": req.Model,
				"results": []map[string]any{
					{"index": 1, "relevance_score": 0.94},
					{"index": 0, "relevance_score": 0.21},
				},
				"usage": map[string]int64{"prompt_tokens": 64, "total_tokens": 64},
			})
		case r.Method == "POST" && r.URL.Path == "/v1/systemone":
			var req struct {
				Model string         `json:"model"`
				State map[string]any `json:"state"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			itemStr := toJSONString(req.State["item"])
			p := 0.95
			if strings.Contains(itemStr, "stale") {
				p = 0.05
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": req.Model,
				"answers": map[string]any{
					"keep": map[string]any{"type": "noul", "noul": p},
				},
				"usage": map[string]int64{"input_tokens": 30, "output_tokens": 0},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	cfg := config.Default()
	cfg.BaseURL = upstream.URL
	cfg.Wire = "systemone"
	cfg.MinConfidence = 0.70
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ct, st := mcp.NewInMemoryTransports()
	srv := New(decide.NewService(cfg))
	go func() { _ = srv.Run(ctx, st) }()

	client := mcp.NewClient(&mcp.Implementation{Name: "feature-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = session.Close() }()

	toolsRes, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	descs := make(map[string]string, len(toolsRes.Tools))
	for _, tl := range toolsRes.Tools {
		descs[tl.Name] = tl.Description
	}
	for _, want := range []string{"after search or retrieval", "filter", "classify", "triage", "score", "without bloating context", "pack", "quorum"} {
		if !strings.Contains(descs["decide"], want) {
			t.Fatalf("expected %q in decide description, got %q", want, descs["decide"])
		}
	}
	for _, want := range []string{"plans", "configs", "patches", "side-by-side", "counterfactual"} {
		if !strings.Contains(descs["what_if"], want) {
			t.Fatalf("expected %q in what_if description, got %q", want, descs["what_if"])
		}
	}
	for _, want := range []string{"after search or retrieval", "logs", "commits", "into context"} {
		if !strings.Contains(descs["rerank"], want) {
			t.Fatalf("expected %q in rerank description, got %q", want, descs["rerank"])
		}
	}
	for _, want := range []string{"quorums", "Decision Packs"} {
		if !strings.Contains(descs["list_deciders"], want) {
			t.Fatalf("expected %q in list_deciders description, got %q", want, descs["list_deciders"])
		}
	}

	// 1. decide with items + filter="all" returns compact matched + uncertain_ids + dropped_count + usage/tier/latency.
	decRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"items": map[string]any{
				"hit1": map[string]any{"title": "Fresh note"},
				"hit2": map[string]any{"title": "stale note"},
			},
			"questions": map[string]any{
				"keep": map[string]any{"type": "noul", "instructions": "Relevant?"},
			},
			"filter": "all",
		},
	})
	if err != nil || decRes.IsError {
		t.Fatalf("decide filter failed: err=%v text=%s", err, toolText(decRes))
	}
	var decDoc map[string]any
	mustDecodeToolJSON(t, decRes, &decDoc)
	for _, wantKey := range []string{"matched", "uncertain_ids", "dropped_count", "tier", "usage", "meta"} {
		if _, ok := decDoc[wantKey]; !ok {
			t.Fatalf("expected %q in filtered MCP decide output: %s", wantKey, toolText(decRes))
		}
	}
	if _, hasResults := decDoc["results"]; hasResults {
		t.Fatalf("did not expect raw results in filtered MCP decide output: %s", toolText(decRes))
	}
	if decDoc["tier"] != "fast" || decDoc["dropped_count"] != float64(1) {
		t.Fatalf("unexpected tier/dropped_count in filtered MCP decide output: %s", toolText(decRes))
	}
	usageMap := decDoc["usage"].(map[string]any)
	metaMap := decDoc["meta"].(map[string]any)
	if usageMap["total_tokens"] != float64(60) {
		t.Fatalf("expected total_tokens=60, got %v", usageMap["total_tokens"])
	}
	if _, ok := metaMap["latency_ms"]; !ok {
		t.Fatalf("expected meta.latency_ms in filtered MCP decide output: %s", toolText(decRes))
	}

	// 2. rerank accepts structured objects and preserves non-alphabetical key order + & without HTML-escaping + returns tier/usage/meta.
	rrRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "rerank",
		Arguments: map[string]any{
			"query":     "german ai investment",
			"documents": `[{"title": "Doc A", "url": "https://example.org/?a=1&b=2", "snippet": "alpha first"}, {"title": "Doc B", "snippet": "alpha second"}]`,
		},
	})
	if err != nil || rrRes.IsError {
		t.Fatalf("rerank with structured objects failed: err=%v text=%s", err, toolText(rrRes))
	}
	wantFirstDoc := `{"title":"Doc A","url":"https://example.org/?a=1&b=2","snippet":"alpha first"}`
	if len(seenRerankDocs) != 2 || seenRerankDocs[0] != wantFirstDoc {
		t.Fatalf("unexpected serialized rerank documents sent upstream:\ngot:  %+v\nwant: %s", seenRerankDocs, wantFirstDoc)
	}
	var rrDoc map[string]any
	mustDecodeToolJSON(t, rrRes, &rrDoc)
	if rrDoc["tier"] != "fast" {
		t.Fatalf("expected tier=fast on rerank, got %v", rrDoc["tier"])
	}
	rrUsage := rrDoc["usage"].(map[string]any)
	rrMeta := rrDoc["meta"].(map[string]any)
	if rrUsage["total_tokens"] != float64(64) || rrUsage["input_tokens"] != float64(64) {
		t.Fatalf("expected rerank usage input/total=64, got %+v", rrUsage)
	}
	if _, ok := rrMeta["latency_ms"]; !ok {
		t.Fatalf("expected meta.latency_ms on rerank, got %+v", rrMeta)
	}

	// 3. rerank rejects non-string/non-object items.
	badRR, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "rerank",
		Arguments: map[string]any{
			"query":     "bad",
			"documents": []any{123},
		},
	})
	if err != nil {
		t.Fatalf("transport error on invalid rerank doc: %v", err)
	}
	if !badRR.IsError {
		t.Fatalf("expected IsError=true for numeric rerank document")
	}
}

func TestMCPDecideEscalateOverride(t *testing.T) {
	var accCalls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		p := 0.55
		if req.Model == "clef-27b" {
			accCalls++
			p = 0.93
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"answers": map[string]any{"q": map[string]any{"type": "noul", "noul": p}},
			"usage":   map[string]int64{"input_tokens": 12, "output_tokens": 0},
		})
	}))
	defer upstream.Close()

	cfg := config.Default()
	cfg.BaseURL = upstream.URL
	cfg.Wire = "systemone"
	cfg.MinConfidence = 0.70
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	cfg.Tiers["accurate"] = config.TierConfig{Model: "clef-27b"}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ct, st := mcp.NewInMemoryTransports()
	srv := New(decide.NewService(cfg))
	go func() { _ = srv.Run(ctx, st) }()

	client := mcp.NewClient(&mcp.Implementation{Name: "esc-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = session.Close() }()

	// Default without escalate -> stays on fast, uncertain=true.
	noEscRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"state":     "edge case",
			"questions": map[string]any{"q": map[string]any{"type": "noul", "instructions": "Safe?"}},
		},
	})
	if err != nil || noEscRes.IsError {
		t.Fatalf("decide default failed: err=%v text=%s", err, toolText(noEscRes))
	}
	if accCalls != 0 {
		t.Fatalf("expected 0 accurate calls by default, got %d", accCalls)
	}

	// escalate=true escalates to accurate.
	escRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"state":     "edge case",
			"questions": map[string]any{"q": map[string]any{"type": "noul", "instructions": "Safe?"}},
			"escalate":  true,
		},
	})
	if err != nil || escRes.IsError {
		t.Fatalf("decide escalate=true failed: err=%v text=%s", err, toolText(escRes))
	}
	var doc struct {
		Tier string `json:"tier"`
		Meta struct {
			Escalated   bool   `json:"escalated"`
			InitialTier string `json:"initial_tier"`
		} `json:"meta"`
		Answers map[string]struct {
			Uncertain     bool   `json:"uncertain"`
			EscalatedFrom string `json:"escalated_from"`
		} `json:"answers"`
	}
	mustDecodeToolJSON(t, escRes, &doc)
	if accCalls != 1 || doc.Tier != "accurate" || !doc.Meta.Escalated || doc.Meta.InitialTier != "fast" || doc.Answers["q"].EscalatedFrom != "fast" || doc.Answers["q"].Uncertain {
		t.Fatalf("unexpected MCP escalation response: accCalls=%d doc=%+v", accCalls, doc)
	}

	// what_if with patched base_state exposes baseline, deltas_vs_base, flips_vs_base, and sensitivity.
	wiRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "what_if",
		Arguments: map[string]any{
			"base_state": map[string]any{"status": "base"},
			"scenarios": map[string]any{
				"same":  map[string]any{"patch": map[string]any{"note": "a"}},
				"risky": map[string]any{"patch": map[string]any{"note": "b"}},
			},
			"questions": map[string]any{"q": map[string]any{"type": "noul", "instructions": "Safe?"}},
		},
	})
	if err != nil || wiRes.IsError {
		t.Fatalf("what_if failed: err=%v text=%s", err, toolText(wiRes))
	}
	var wiDoc struct {
		Baseline    map[string]any   `json:"baseline"`
		Sensitivity []map[string]any `json:"sensitivity"`
		Comparison  map[string]struct {
			BaselineValue *float64           `json:"baseline_value"`
			DeltasVsBase  map[string]float64 `json:"deltas_vs_base"`
		} `json:"comparison"`
	}
	mustDecodeToolJSON(t, wiRes, &wiDoc)
	if wiDoc.Baseline == nil || len(wiDoc.Sensitivity) != 2 || wiDoc.Comparison["q"].BaselineValue == nil || len(wiDoc.Comparison["q"].DeltasVsBase) != 2 {
		t.Fatalf("expected baseline, sensitivity, and deltas_vs_base on what_if: %s", toolText(wiRes))
	}
}

func TestMCPDecisionPacksAndLockPacks(t *testing.T) {
	srvHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			State     string                          `json:"state"`
			Questions *wire.OrderedMap[wire.Question] `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ans := make(map[string]any)
		for _, k := range req.Questions.Keys() {
			switch k {
			case "needs_review":
				if strings.Contains(req.State, "trivial") {
					ans[k] = map[string]any{"type": "noul", "noul": 0.05}
				} else {
					ans[k] = map[string]any{"type": "noul", "noul": 0.92}
				}
			case "risky":
				if strings.Contains(req.State, "danger") {
					ans[k] = map[string]any{"type": "noul", "noul": 0.90}
				} else {
					ans[k] = map[string]any{"type": "noul", "noul": 0.08}
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"model": "clef-flash", "answers": ans})
	}))
	defer srvHTTP.Close()

	packDir := t.TempDir()
	packBody := `
schema_version = "1"
name = "gate"
version = "1.2"
description = "PR gate"
model = "fast"
pass_if = "needs_review == false || risky == false"

[questions.needs_review]
type = "noul"
instructions = "Needs security review?"

[questions.risky]
type = "noul"
instructions = "Introduces vulnerability?"
when = "needs_review == true"
`
	if err := os.WriteFile(filepath.Join(packDir, "gate.toml"), []byte(packBody), 0o600); err != nil {
		t.Fatal(err)
	}

	connect := func(t *testing.T, lockPacks bool) (*mcp.ClientSession, context.Context) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		t.Cleanup(cancel)
		cfg := config.Default()
		cfg.BaseURL = srvHTTP.URL
		cfg.Wire = "systemone"
		cfg.MinConfidence = 0.70
		cfg.PackDirs = []string{packDir}
		cfg.LockPacks = lockPacks
		cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}

		svc := decide.NewService(cfg)
		if err := svc.InitPacks(); err != nil {
			t.Fatalf("InitPacks: %v", err)
		}
		ct, st := mcp.NewInMemoryTransports()
		srv := New(svc)
		go func() { _ = srv.Run(ctx, st) }()
		client := mcp.NewClient(&mcp.Implementation{Name: "pack-test", Version: "1.0.0"}, nil)
		sess, err := client.Connect(ctx, ct, nil)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		t.Cleanup(func() { _ = sess.Close() })
		return sess, ctx
	}

	// 1. Unlocked mode with packs loaded.
	sess, ctx := connect(t, false)

	// Verify no MCP prompts are registered.
	if lp, lpErr := sess.ListPrompts(ctx, nil); lpErr == nil && len(lp.Prompts) > 0 {
		t.Fatalf("expected 0 MCP prompts, got %+v", lp.Prompts)
	}

	// Verify pack://gate resource is listed and readable as canonical JSON.
	lr, err := sess.ListResources(ctx, nil)
	if err != nil {
		t.Fatalf("ListResources: %v", err)
	}
	foundPackRes := false
	for _, r := range lr.Resources {
		if r.URI == "pack://gate" && r.MIMEType == "application/json" {
			foundPackRes = true
		}
	}
	if !foundPackRes {
		t.Fatalf("pack://gate resource missing from ListResources: %+v", lr.Resources)
	}
	rr, err := sess.ReadResource(ctx, &mcp.ReadResourceParams{URI: "pack://gate"})
	if err != nil || len(rr.Contents) != 1 {
		t.Fatalf("unexpected ReadResource pack://gate: err=%v rr=%+v", err, rr)
	}
	var packResDoc struct {
		SchemaVersion string `json:"schema_version"`
		Name          string `json:"name"`
	}
	if err := json.Unmarshal([]byte(rr.Contents[0].Text), &packResDoc); err != nil || packResDoc.Name != "gate" || packResDoc.SchemaVersion != "1" {
		t.Fatalf("unexpected pack://gate resource JSON: err=%v text=%q", err, rr.Contents[0].Text)
	}

	// Verify unlocked schema includes pack enum AND questions, and drops questions from required.
	lt, err := sess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range lt.Tools {
		if tl.Name != "decide" {
			continue
		}
		raw, _ := json.Marshal(tl.InputSchema)
		var sch struct {
			Required   []string                  `json:"required"`
			Properties map[string]map[string]any `json:"properties"`
		}
		_ = json.Unmarshal(raw, &sch)
		if _, hasPack := sch.Properties["pack"]; !hasPack {
			t.Fatalf("expected pack property in decide schema: %s", raw)
		}
		if _, hasQ := sch.Properties["questions"]; !hasQ {
			t.Fatalf("expected questions property in unlocked decide schema: %s", raw)
		}
		if slices.Contains(sch.Required, "questions") {
			t.Fatalf("questions should not be required when packs are loaded: %v", sch.Required)
		}
	}

	// Call decide and what_if using pack="gate".
	dRes, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"pack":  "gate",
			"state": "trivial change",
		},
	})
	if err != nil || dRes.IsError {
		t.Fatalf("decide with pack failed: err=%v text=%s", err, toolText(dRes))
	}
	var dDoc struct {
		Pack struct {
			Name    string `json:"name"`
			Verdict string `json:"verdict"`
		} `json:"pack"`
		Answers map[string]struct {
			Skipped bool `json:"skipped"`
		} `json:"answers"`
	}
	mustDecodeToolJSON(t, dRes, &dDoc)
	if dDoc.Pack.Name != "gate" || dDoc.Pack.Verdict != "pass" || !dDoc.Answers["risky"].Skipped {
		t.Fatalf("unexpected decide pack response: %+v", dDoc)
	}

	wiRes, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "what_if",
		Arguments: map[string]any{
			"pack": "gate",
			"scenarios": map[string]any{
				"safe":   map[string]any{"state": "trivial patch"},
				"unsafe": map[string]any{"state": "review danger patch"},
			},
		},
	})
	if err != nil || wiRes.IsError {
		t.Fatalf("what_if with pack failed: err=%v text=%s", err, toolText(wiRes))
	}
	if !strings.Contains(toolText(wiRes), `"verdict":"fail"`) {
		t.Fatalf("expected fail verdict in what_if response: %s", toolText(wiRes))
	}

	// 2. LockPacks=true omits questions from schema, requires pack, and rejects ad-hoc questions.
	lockSess, lockCtx := connect(t, true)
	ltLock, err := lockSess.ListTools(lockCtx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range ltLock.Tools {
		if tl.Name != "decide" && tl.Name != "what_if" {
			continue
		}
		raw, _ := json.Marshal(tl.InputSchema)
		var sch struct {
			Required   []string                  `json:"required"`
			Properties map[string]map[string]any `json:"properties"`
		}
		_ = json.Unmarshal(raw, &sch)
		if _, hasQ := sch.Properties["questions"]; hasQ {
			t.Fatalf("lock_packs=true should omit questions from %s schema: %s", tl.Name, raw)
		}
		if !slices.Contains(sch.Required, "pack") {
			t.Fatalf("lock_packs=true should require pack on %s: %v", tl.Name, sch.Required)
		}
	}

	rejectedRes, err := lockSess.CallTool(lockCtx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"state":     "trivial",
			"questions": map[string]any{"q": map[string]any{"type": "noul", "instructions": "Ok?"}},
		},
	})
	if err != nil || !rejectedRes.IsError || !strings.Contains(toolText(rejectedRes), "lock_packs") {
		t.Fatalf("expected lock_packs rejection calling decide with ad-hoc questions, got err=%v text=%s", err, toolText(rejectedRes))
	}
}

func TestQuorumMCPToolsListDecidersAndLockTiers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string                          `json:"model"`
			Questions *wire.OrderedMap[wire.Question] `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ans := make(map[string]any)
		for _, k := range req.Questions.Keys() {
			ans[k] = map[string]any{"type": "noul", "noul": 0.91}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"answers": ans,
			"usage":   map[string]int64{"input_tokens": 5, "output_tokens": 2},
		})
	}))
	defer srv.Close()

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "systemone"
	cfg.LockTiers = true
	cfg.Tiers["fast"] = config.TierConfig{Model: "m1"}
	cfg.Tiers["accurate"] = config.TierConfig{Model: "m2"}
	cfg.Quorums["deploy"] = config.QuorumConfig{
		Members:      []string{"fast", "accurate"},
		MinAgreement: "unanimous",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ct, st := mcp.NewInMemoryTransports()
	mcpSrv := New(decide.NewService(cfg))
	go func() { _ = mcpSrv.Run(ctx, st) }()

	client := mcp.NewClient(&mcp.Implementation{Name: "quorum-mcp-test", Version: "1.0.0"}, nil)
	sess, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sess.Close() }()

	tools, err := sess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		raw, _ := json.Marshal(tl.InputSchema)
		s := string(raw)
		switch tl.Name {
		case "decide", "what_if":
			if !strings.Contains(s, `"quorum:deploy"`) {
				t.Fatalf("%s schema with lock_tiers should include quorum:deploy in model enum: %s", tl.Name, s)
			}
		case "rerank":
			if strings.Contains(s, `"quorum:deploy"`) {
				t.Fatalf("rerank schema must NOT include quorum:deploy: %s", s)
			}
		}
	}

	ldRes, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "list_deciders"})
	if err != nil || ldRes.IsError {
		t.Fatalf("list_deciders failed: err=%v text=%s", err, toolText(ldRes))
	}
	if !strings.Contains(toolText(ldRes), `"quorum:deploy"`) {
		t.Fatalf("list_deciders missing quorum:deploy: %s", toolText(ldRes))
	}

	dRes, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "decide",
		Arguments: map[string]any{
			"state":     "deploy patch",
			"model":     "quorum:deploy",
			"questions": map[string]any{"safe": map[string]any{"type": "noul", "instructions": "Safe?"}},
		},
	})
	if err != nil || dRes.IsError {
		t.Fatalf("decide with quorum:deploy failed: err=%v text=%s", err, toolText(dRes))
	}
	txt := toolText(dRes)
	if !strings.Contains(txt, `"quorum":"deploy"`) || !strings.Contains(txt, `"disagreement":0`) || !strings.Contains(txt, `"agreement_ratio":1`) {
		t.Fatalf("unexpected decide quorum JSON: %s", txt)
	}

	rrRes, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "rerank",
		Arguments: map[string]any{
			"query":     "q",
			"documents": []string{"a", "b"},
			"model":     "quorum:deploy",
		},
	})
	if err != nil || !rrRes.IsError {
		t.Fatalf("expected rerank with quorum model to return tool error, got err=%v res=%s", err, toolText(rrRes))
	}
}
