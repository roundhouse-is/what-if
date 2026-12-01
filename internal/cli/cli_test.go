package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/roundhouse-is/what-if/internal/decide"
)

func TestCLIVersion(t *testing.T) {
	cmd := NewRootCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"version"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("version failed: %v", err)
	}
	if !strings.Contains(out.String(), "commit ") {
		t.Fatalf("unexpected version output: %q", out.String())
	}
}

func TestCLIAskCompareRerankModelsDoctor(t *testing.T) {
	dir := t.TempDir()
	const apiKey = "cli-secret-token-999"

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"clef-flash","caps":{"decision":true}}]}`))
		case r.Method == "POST" && r.URL.Path == "/v1/rerank":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"not found"}}`))
		case r.Method == "POST" && r.URL.Path == "/v1/systemone":
			var req struct {
				State     any             `json:"state"`
				Questions json.RawMessage `json:"questions"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			var qs map[string]struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(req.Questions, &qs)

			stateBytes, _ := json.Marshal(req.State)
			stateStr := string(stateBytes)

			ans := make(map[string]any, len(qs))
			for id, q := range qs {
				switch q.Type {
				case "choice":
					pick := "pass"
					probs := map[string]float64{"pass": 0.90, "fail": 0.10}
					conf := 0.90
					if strings.Contains(stateStr, "broken") {
						pick = "fail"
						probs = map[string]float64{"pass": 0.15, "fail": 0.85}
						conf = 0.85
					}
					ans[id] = map[string]any{"type": "choice", "choice": pick, "confidence": conf, "probabilities": probs}
				default:
					prob := 0.52
					if strings.Contains(stateStr, "safe") {
						prob = 0.92
					} else if id == "d1" {
						prob = 0.91
					} else if id == "d0" {
						prob = 0.21
					}
					ans[id] = map[string]any{"type": "noul", "noul": prob}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model":   "clef-flash",
				"answers": ans,
				"usage":   map[string]int64{"input_tokens": 8, "output_tokens": 3},
			})
		}
	}))
	defer upstream.Close()

	cfgPath := filepath.Join(dir, "config.toml")
	cfgBody := "base_url = \"" + upstream.URL + "\"\n" +
		"api_key = \"" + apiKey + "\"\n" +
		"wire = \"systemone\"\n" +
		"min_confidence = 0.70\n" +
		"media_roots = [" + strconv.Quote(dir) + "]\n" +
		"[tiers.fast]\nmodel = \"clef-flash\"\n"
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatalf("WriteFile config: %v", err)
	}

	run := func(args ...string) (string, error) {
		cmd := NewRootCmd()
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(append([]string{"--config", cfgPath}, args...))
		err := cmd.Execute()
		return out.String(), err
	}

	// 1. doctor --json succeeds and never leaks apiKey.
	docOut, err := run("doctor", "--json")
	if err != nil {
		t.Fatalf("doctor failed: %v\n%s", err, docOut)
	}
	if strings.Contains(docOut, apiKey) {
		t.Fatalf("doctor leaked API key: %s", docOut)
	}

	// 2. models --json lists tier and upstream model.
	modOut, err := run("models", "--json")
	if err != nil || !strings.Contains(modOut, `"clef-flash"`) {
		t.Fatalf("models failed: err=%v out=%s", err, modOut)
	}

	// 3. ask uncertain exits with ExitError code 2 when --fail-uncertain is set.
	askOut, err := run("ask", "--state", "ambiguous input", "--noul", "ok=Is it clearly safe?", "--fail-uncertain", "--json")
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 2 {
		t.Fatalf("expected ExitError(2), got err=%v out=%s", err, askOut)
	}

	// 4. ask confident succeeds cleanly with table output.
	okOut, err := run("ask", "--state", "safe build", "--noul", "ok=Is it safe?", "--fail-uncertain")
	if err != nil || !strings.Contains(okOut, "false") {
		t.Fatalf("ask confident failed: err=%v out=%s", err, okOut)
	}

	// 5. compare detects flip and parses key:desc choice criteria.
	cmpOut, err := run("compare", "--base-state", `{"mode":"good"}`,
		"--scenario", `a={"patch":{"mode":"good"}}`,
		"--scenario", `b={"patch":{"mode":"broken"}}`,
		"--choice", "verdict=Outcome|pass:Looks safe,fail:Broken flow",
		"--json")
	if err != nil || !strings.Contains(cmpOut, `"flipped": true`) {
		t.Fatalf("compare failed: err=%v out=%s", err, cmpOut)
	}

	// 6. rerank falls back cleanly with --docs-file.
	docsFile := filepath.Join(dir, "docs.txt")
	if err := os.WriteFile(docsFile, []byte("first doc\nsecond doc\n"), 0o600); err != nil {
		t.Fatalf("WriteFile docs: %v", err)
	}
	rrOut, err := run("rerank", "--query", "incident", "--docs-file", docsFile, "--return-documents", "--json")
	if err != nil || !strings.Contains(rrOut, `"second doc"`) {
		t.Fatalf("rerank failed: err=%v out=%s", err, rrOut)
	}

	// 7. persistent --model flag propagates into config.ModelOverride for ResolveTarget.
	loaded, err := loadConfig(&PersistentFlags{Config: cfgPath, Model: "custom-model"})
	if err != nil {
		t.Fatalf("loadConfig with --model: %v", err)
	}
	target, err := loaded.ResolveTarget("", false)
	if err != nil || target.Model != "custom-model" {
		t.Fatalf("expected ModelOverride=custom-model to resolve, got target=%+v err=%v", target, err)
	}
}

func TestDoctorAuthAndPassthroughReporting(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"clef-flash","caps":{"decision":true}}]}`))
	}))
	defer upstream.Close()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	cfgBody := "base_url = \"" + upstream.URL + "\"\n" +
		"server_token = \"tok\"\n" +
		"[auth]\n" +
		"issuer = \"https://idp.example.com\"\n" +
		"passthrough = true\n"
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := NewRootCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--config", cfgPath, "doctor", "--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("doctor failed: %v\n%s", err, out.String())
	}

	var rep DoctorReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode doctor report: %v", err)
	}
	checks := make(map[string]DoctorCheck, len(rep.Checks))
	for _, c := range rep.Checks {
		checks[c.Name] = c
	}
	if apiChk := checks["api_key"]; apiChk.Status != "ok" || !strings.Contains(apiChk.Detail, "X-Upstream-API-Key") {
		t.Fatalf("unexpected api_key check with passthrough+inbound auth: %+v", apiChk)
	}
	if authChk := checks["auth"]; authChk.Status != "warn" || !strings.Contains(authChk.Detail, "modes=static+oauth+passthrough") {
		t.Fatalf("unexpected auth check: %+v", authChk)
	}
}

func TestDoctorAndModelsTextOnlyOptOut(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"clef-flash","caps":{"decision":true}}]}`))
	}))
	defer upstream.Close()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	cfgBody := "base_url = \"" + upstream.URL + "\"\n" +
		"media_roots = []\n" +
		"media_modalities = []\n" +
		"ffmpeg_path = \"nonexistent-ffmpeg-binary-xyz\"\n" +
		"[tiers.fast]\nmodel = \"clef-flash\"\n"
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) (string, error) {
		cmd := NewRootCmd()
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(append([]string{"--config", cfgPath}, args...))
		err := cmd.Execute()
		return out.String(), err
	}

	docOut, err := run("doctor", "--json")
	if err != nil {
		t.Fatalf("doctor failed: %v\n%s", err, docOut)
	}
	var rep DoctorReport
	if err := json.Unmarshal([]byte(docOut), &rep); err != nil {
		t.Fatalf("decode doctor output: %v", err)
	}
	checks := make(map[string]DoctorCheck, len(rep.Checks))
	for _, c := range rep.Checks {
		checks[c.Name] = c
	}
	if chk := checks["media_roots"]; chk.Status != "ok" || !strings.Contains(chk.Detail, "disabled") {
		t.Fatalf("unexpected media_roots check: %+v", chk)
	}
	if chk := checks["media_modalities"]; chk.Status != "ok" || !strings.Contains(chk.Detail, "disabled (text-only)") {
		t.Fatalf("unexpected media_modalities check: %+v", chk)
	}
	if chk := checks["ffmpeg"]; chk.Status != "ok" || !strings.Contains(chk.Detail, "not required") {
		t.Fatalf("expected ffmpeg ok/not-required when audio disabled, got %+v", chk)
	}

	modJSON, err := run("models", "--json", "--no-upstream")
	if err != nil {
		t.Fatalf("models --json failed: %v", err)
	}
	var ld decide.ListDecidersResult
	if err := json.Unmarshal([]byte(modJSON), &ld); err != nil {
		t.Fatalf("decode models output: %v", err)
	}
	if ld.Media.Enabled || ld.Media.Modalities == nil || len(ld.Media.Modalities) != 0 || !slices.Equal(ld.Media.Transports, []string{}) {
		t.Fatalf("unexpected text-only ListDecidersResult.Media: %+v", ld.Media)
	}

	modText, err := run("models", "--no-upstream")
	if err != nil || !strings.Contains(modText, "media: disabled (text-only)") {
		t.Fatalf("expected text-only media summary line, got err=%v out=%q", err, modText)
	}
}

func TestCLIRerankStructuredDocsAndTelemetry(t *testing.T) {
	dir := t.TempDir()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "POST" && r.URL.Path == "/v1/rerank":
			var req struct {
				Model     string   `json:"model"`
				Documents []string `json:"documents"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": req.Model,
				"results": []map[string]any{
					{"index": 0, "relevance_score": 0.91},
					{"index": 1, "relevance_score": 0.30},
				},
				"usage": map[string]int64{"prompt_tokens": 50, "total_tokens": 50},
			})
		case r.Method == "POST" && r.URL.Path == "/v1/systemone":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "clef-flash",
				"answers": map[string]any{
					"ok": map[string]any{"type": "noul", "noul": 0.93},
				},
				"usage": map[string]int64{"input_tokens": 18, "output_tokens": 0},
			})
		}
	}))
	defer upstream.Close()

	cfgPath := filepath.Join(dir, "config.toml")
	cfgBody := "base_url = \"" + upstream.URL + "\"\n" +
		"wire = \"systemone\"\n" +
		"[tiers.fast]\nmodel = \"clef-flash\"\n"
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatalf("WriteFile config: %v", err)
	}

	docsJSON := filepath.Join(dir, "docs.json")
	if err := os.WriteFile(docsJSON, []byte(`[{"title":"first","body":"first doc"},"second doc"]`), 0o600); err != nil {
		t.Fatalf("WriteFile docs.json: %v", err)
	}

	run := func(args ...string) (string, error) {
		cmd := NewRootCmd()
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(append([]string{"--config", cfgPath}, args...))
		err := cmd.Execute()
		return out.String(), err
	}

	rrText, err := run("rerank", "--query", "first", "--docs-file", docsJSON)
	if err != nil {
		t.Fatalf("rerank --docs-file JSON objects failed: %v\n%s", err, rrText)
	}
	for _, want := range []string{"tier=fast", "tokens=50", "latency="} {
		if !strings.Contains(rrText, want) {
			t.Fatalf("expected %q in rerank table output:\n%s", want, rrText)
		}
	}

	askText, err := run("ask", "--state", "safe build", "--noul", "ok=Is it safe?")
	if err != nil {
		t.Fatalf("ask failed: %v", err)
	}
	for _, want := range []string{"tokens=18", "latency="} {
		if !strings.Contains(askText, want) {
			t.Fatalf("expected %q in ask table output:\n%s", want, askText)
		}
	}

	cmpText, err := run("compare", "--base-state", `{"x":1}`, "--scenario", `a={"patch":{"x":1}}`, "--scenario", `b={"patch":{"x":2}}`, "--noul", "ok=OK?")
	if err != nil {
		t.Fatalf("compare failed: %v", err)
	}
	for _, want := range []string{"model=clef-flash", "tier=fast", "tokens=54", "latency=", "SENSITIVITY"} {
		if !strings.Contains(cmpText, want) {
			t.Fatalf("expected %q in compare table output:\n%s", want, cmpText)
		}
	}

	cmpNoBase, err := run("compare", "--base-state", `{"x":1}`, "--no-baseline", "--scenario", `a={"patch":{"x":1}}`, "--scenario", `b={"patch":{"x":2}}`, "--noul", "ok=OK?")
	if err != nil {
		t.Fatalf("compare --no-baseline failed: %v", err)
	}
	if !strings.Contains(cmpNoBase, "tokens=36") || strings.Contains(cmpNoBase, "SENSITIVITY") {
		t.Fatalf("expected tokens=36 and no SENSITIVITY with --no-baseline:\n%s", cmpNoBase)
	}

	// Verify compare table prints BASE, signed deltas, [FLIP], and SENSITIVITY when choice flips vs baseline.
	flipSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string         `json:"model"`
			State map[string]any `json:"state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mode, _ := req.State["mode"].(string)
		p := 0.85
		pick := "pass"
		probs := map[string]float64{"pass": 0.90, "fail": 0.10}
		if mode == "broken" {
			p = 0.15
			pick = "fail"
			probs = map[string]float64{"pass": 0.15, "fail": 0.85}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": req.Model,
			"answers": map[string]any{
				"ok":      map[string]any{"type": "noul", "noul": p},
				"verdict": map[string]any{"type": "choice", "choice": pick, "confidence": 0.85, "probabilities": probs},
			},
			"usage": map[string]int64{"input_tokens": 10, "output_tokens": 0},
		})
	}))
	defer flipSrv.Close()

	flipCfgPath := filepath.Join(dir, "flip.toml")
	flipCfg := "base_url = \"" + flipSrv.URL + "\"\nwire = \"systemone\"\n[tiers.fast]\nmodel = \"clef-flash\"\n"
	if err := os.WriteFile(flipCfgPath, []byte(flipCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	flipCmd := NewRootCmd()
	var flipOut, flipErr bytes.Buffer
	flipCmd.SetOut(&flipOut)
	flipCmd.SetErr(&flipErr)
	flipCmd.SetArgs([]string{
		"--config", flipCfgPath, "compare",
		"--base-state", `{"mode":"good"}`,
		"--scenario", `a={"patch":{"mode":"good"}}`,
		"--scenario", `b={"patch":{"mode":"broken"}}`,
		"--noul", "ok=OK?",
		"--choice", "verdict=Outcome|pass:Safe,fail:Broken",
	})
	if err := flipCmd.Execute(); err != nil {
		t.Fatalf("compare flip table failed: %v", err)
	}
	for _, want := range []string{"base=0.850", "b=-0.700", "flips=[b]", "BASE=pass", "b=fail[FLIP]", "SENSITIVITY", "MAX_LEVERAGE"} {
		if !strings.Contains(flipOut.String(), want) {
			t.Fatalf("expected %q in compare flip table:\n%s", want, flipOut.String())
		}
	}
}

func TestCLIAskEscalateFlags(t *testing.T) {
	dir := t.TempDir()
	var seenModels []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		seenModels = append(seenModels, req.Model)
		p := 0.54
		if req.Model == "clef-27b" {
			p = 0.95
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"answers": map[string]any{"ok": map[string]any{"type": "noul", "noul": p}},
			"usage":   map[string]int64{"input_tokens": 10, "output_tokens": 0},
		})
	}))
	defer upstream.Close()

	cfgPath := filepath.Join(dir, "config.toml")
	cfgBody := "base_url = \"" + upstream.URL + "\"\nwire = \"systemone\"\nmin_confidence = 0.70\n" +
		"[tiers.fast]\nmodel = \"clef-flash\"\nescalate_to = \"accurate\"\n" +
		"[tiers.accurate]\nmodel = \"clef-27b\"\n"
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) (string, error) {
		cmd := NewRootCmd()
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(append([]string{"--config", cfgPath}, args...))
		err := cmd.Execute()
		return out.String(), err
	}

	// --no-escalate prevents hitting accurate even with escalate_to configured.
	_, err := run("ask", "--state", "ambiguous", "--noul", "ok=Safe?", "--no-escalate", "--fail-uncertain")
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 2 || !slices.Equal(seenModels, []string{"clef-flash"}) {
		t.Fatalf("expected ExitError(2) with only fast call, err=%v models=%v", err, seenModels)
	}

	// Conflicting flags error cleanly.
	if _, err := run("ask", "--state", "ambiguous", "--noul", "ok=Safe?", "--escalate", "--no-escalate"); err == nil {
		t.Fatal("expected error combining --escalate and --no-escalate")
	}

	// Default with escalate_to succeeds via accurate.
	seenModels = nil
	out, err := run("ask", "--state", "ambiguous", "--noul", "ok=Safe?", "--fail-uncertain", "--json")
	if err != nil || !slices.Equal(seenModels, []string{"clef-flash", "clef-27b"}) || !strings.Contains(out, `"escalated": true`) {
		t.Fatalf("expected escalated success, err=%v models=%v out=%s", err, seenModels, out)
	}
}

func TestCLIVCRRecordReplayAndNoCache(t *testing.T) {
	dir := t.TempDir()
	var upstreamCalls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/rerank" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "clef-rerank",
				"results": []map[string]any{
					{"index": 0, "relevance_score": 0.94},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "clef-flash",
			"answers": map[string]any{"ok": map[string]any{"type": "noul", "noul": 0.85}},
			"usage":   map[string]int64{"input_tokens": 11},
		})
	}))

	cacheDir := filepath.Join(dir, "cache")
	cassettePath := filepath.Join(dir, "cli-cassette.jsonl")
	cfgPath := filepath.Join(dir, "config.toml")
	cfgBody := "base_url = \"" + upstream.URL + "\"\nwire = \"systemone\"\n" +
		"[tiers.fast]\nmodel = \"clef-flash\"\n" +
		"[cache]\nenabled = true\ndir = \"" + filepath.ToSlash(cacheDir) + "\"\nttl = \"1h\"\nmax_bytes = 1048576\n"
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) (string, error) {
		cmd := NewRootCmd()
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(append([]string{"--config", cfgPath}, args...))
		err := cmd.Execute()
		return out.String(), err
	}

	// Record ask and rerank.
	if _, err := run("ask", "--state", "release check", "--noul", "ok=Safe?", "--record", cassettePath); err != nil {
		t.Fatalf("ask --record failed: %v", err)
	}
	if _, err := run("rerank", "--query", "release", "--doc", "doc1", "--record", cassettePath); err != nil {
		t.Fatalf("rerank --record failed: %v", err)
	}
	if upstreamCalls != 2 {
		t.Fatalf("expected 2 upstream calls during record, got %d", upstreamCalls)
	}

	// Conflicting flags must fail.
	if _, err := run("ask", "--state", "release check", "--noul", "ok=Safe?", "--record", cassettePath, "--replay", cassettePath); err == nil {
		t.Fatal("expected error combining --record and --replay")
	}

	// Cache check while upstream is still alive: call 1 populates cache, call 2 hits cache, --no-cache forces call 3.
	out1, err := run("ask", "--state", "cache check", "--noul", "ok=Safe?", "--json")
	if err != nil || upstreamCalls != 3 || strings.Contains(out1, `"cache_hit": true`) {
		t.Fatalf("expected cache miss populating cache, calls=%d err=%v out=%s", upstreamCalls, err, out1)
	}
	out2, err := run("ask", "--state", "cache check", "--noul", "ok=Safe?", "--json")
	if err != nil || upstreamCalls != 3 || !strings.Contains(out2, `"cache_hit": true`) {
		t.Fatalf("expected cache hit with no upstream call, calls=%d err=%v out=%s", upstreamCalls, err, out2)
	}
	out3, err := run("ask", "--state", "cache check", "--noul", "ok=Safe?", "--no-cache", "--json")
	if err != nil || upstreamCalls != 4 || strings.Contains(out3, `"cache_hit": true`) {
		t.Fatalf("expected --no-cache bypass, calls=%d err=%v out=%s", upstreamCalls, err, out3)
	}

	// Shut down server cleanly and verify offline replay honors varying --min-confidence thresholds.
	upstream.Close()

	// p = 0.85 -> confidence = 0.70. At min-confidence 0.50 -> uncertain=false (exit 0).
	if _, err := run("ask", "--state", "release check", "--noul", "ok=Safe?", "--replay", cassettePath, "--min-confidence", "0.50", "--fail-uncertain"); err != nil {
		t.Fatalf("expected replay pass at min-confidence 0.50, got %v", err)
	}
	// At min-confidence 0.99 -> uncertain=true -> --fail-uncertain exits 2 offline!
	_, err = run("ask", "--state", "release check", "--noul", "ok=Safe?", "--replay", cassettePath, "--min-confidence", "0.99", "--fail-uncertain")
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 2 {
		t.Fatalf("expected ExitError(2) on replayed min-confidence 0.99, got %v", err)
	}
	// Rerank replay also works offline.
	rrOut, err := run("rerank", "--query", "release", "--doc", "doc1", "--replay", cassettePath)
	if err != nil || !strings.Contains(rrOut, "0.9400") {
		t.Fatalf("expected rerank replay hit offline, err=%v out=%s", err, rrOut)
	}
}

func TestCLIQuorumAskAndModels(t *testing.T) {
	dir := t.TempDir()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		p := 0.90
		if req.Model == "m2" {
			p = 0.88
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"answers": map[string]any{"safe": map[string]any{"type": "noul", "noul": p}},
			"usage":   map[string]int64{"input_tokens": 5, "output_tokens": 2},
		})
	}))
	defer upstream.Close()

	cfgPath := filepath.Join(dir, "config.toml")
	cfgBody := "base_url = \"" + upstream.URL + "\"\nwire = \"systemone\"\nmin_confidence = 0.60\n" +
		"[tiers.fast]\nmodel = \"m1\"\n[tiers.accurate]\nmodel = \"m2\"\n" +
		"[quorums.gate]\nmembers = [\"fast\", \"accurate\"]\nmin_agreement = \"unanimous\"\nmax_jsd = 0.15\n"
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) (string, error) {
		cmd := NewRootCmd()
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(append([]string{"--config", cfgPath}, args...))
		err := cmd.Execute()
		return out.String(), err
	}

	modelsOut, err := run("models", "--no-upstream")
	if err != nil {
		t.Fatalf("models failed: %v\n%s", err, modelsOut)
	}
	if !strings.Contains(modelsOut, "QUORUMS:") || !strings.Contains(modelsOut, "quorum:gate") {
		t.Fatalf("expected QUORUMS section in models output:\n%s", modelsOut)
	}

	askOut, err := run("ask", "--model", "quorum:gate", "--state", "check", "--noul", "safe=Is safe?", "--fail-uncertain")
	if err != nil {
		t.Fatalf("ask quorum failed: %v\n%s", err, askOut)
	}
	if !strings.Contains(askOut, "quorum=gate  members=2") || !strings.Contains(askOut, "[jsd=") || !strings.Contains(askOut, "agree=100%]") {
		t.Fatalf("expected quorum header and jsd/agree summary in ask table:\n%s", askOut)
	}
}
