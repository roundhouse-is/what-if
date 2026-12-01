package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIPackCommandsAndFailVerdict(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/systemone" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			State any `json:"state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		stateBytes, _ := json.Marshal(req.State)
		stateStr := string(stateBytes)

		ans := map[string]any{
			"needs_check": map[string]any{"type": "noul", "noul": 0.93},
			"unsafe":      map[string]any{"type": "noul", "noul": 0.07},
		}
		switch {
		case strings.Contains(stateStr, "skip-me"):
			ans["needs_check"] = map[string]any{"type": "noul", "noul": 0.05}
		case strings.Contains(stateStr, "bad-item"):
			ans["unsafe"] = map[string]any{"type": "noul", "noul": 0.94}
		case strings.Contains(stateStr, "uncertain-item"):
			ans["unsafe"] = map[string]any{"type": "noul", "noul": 0.52}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "clef-flash",
			"answers": ans,
			"usage":   map[string]int64{"input_tokens": 5, "output_tokens": 5},
		})
	}))
	defer upstream.Close()

	dir := t.TempDir()
	packDir := filepath.Join(dir, "packs")
	if err := os.MkdirAll(packDir, 0o750); err != nil {
		t.Fatal(err)
	}
	packPath := filepath.Join(packDir, "gate.toml")
	if err := os.WriteFile(packPath, []byte(`
schema_version = "1"
name = "gate"
version = "1.0"
model = "fast"
pass_if = "needs_check == false || unsafe == false"

[questions.needs_check]
type = "noul"
instructions = "Does item need inspection?"

[questions.unsafe]
type = "noul"
instructions = "Is item unsafe?"
when = "needs_check == true"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	noPassPack := filepath.Join(dir, "nopass.toml")
	if err := os.WriteFile(noPassPack, []byte(`
schema_version = "1"
name = "nopass"
version = "1.0"

[questions.ok]
type = "noul"
instructions = "Is OK?"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte(`
base_url = "`+upstream.URL+`"
wire = "systemone"
min_confidence = 0.70
pack_dirs = ["`+filepath.ToSlash(packDir)+`"]
lock_packs = true

[tiers.fast]
model = "clef-flash"
`), 0o600); err != nil {
		t.Fatal(err)
	}

	run := func(stdin string, args ...string) (string, string, error) {
		cmd := NewRootCmd()
		var out, errBuf bytes.Buffer
		cmd.SetIn(strings.NewReader(stdin))
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		fullArgs := append([]string{"--config", cfgPath}, args...)
		cmd.SetArgs(fullArgs)
		err := cmd.Execute()
		return out.String(), errBuf.String(), err
	}

	// 1. models displays loaded packs and lock_packs note.
	mOut, _, err := run("", "models", "--no-upstream")
	if err != nil || !strings.Contains(mOut, "DECISION PACKS") || !strings.Contains(mOut, "gate") || !strings.Contains(mOut, "packs: locked") {
		t.Fatalf("unexpected models output: err=%v out=%q", err, mOut)
	}

	// 2. Mutual exclusion --pack + --noul fails cleanly.
	if _, _, err := run("", "ask", "--pack", "gate", "--noul", "q=Q?", "--state", "ok"); err == nil || !strings.Contains(err.Error(), "cannot combine --pack") {
		t.Fatalf("expected mutual exclusion error, got %v", err)
	}

	// 3. --fail-verdict requires a pack with pass_if.
	if _, _, err := run("", "ask", "--pack", noPassPack, "--fail-verdict", "--state", "ok"); err == nil || !strings.Contains(err.Error(), "--fail-verdict requires") {
		t.Fatalf("expected --fail-verdict missing pass_if error, got %v", err)
	}

	// 4. ask --pack --fail-verdict exit codes (0=pass, 1=fail, 2=uncertain) + skipped render.
	passOut, _, err := run("", "ask", "--pack", "gate", "--fail-verdict", "--state", "skip-me")
	if err != nil || !strings.Contains(passOut, "verdict=pass") || !strings.Contains(passOut, "SKIPPED") {
		t.Fatalf("expected pass verdict + SKIPPED render, got err=%v out=%q", err, passOut)
	}

	_, _, err = run("", "ask", "--pack", "gate", "--fail-verdict", "--state", "bad-item")
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 1 {
		t.Fatalf("expected ExitError(1) on pack fail verdict, got %v", err)
	}

	exitErr = nil
	_, _, err = run("", "ask", "--pack", "gate", "--fail-verdict", "--state", "uncertain-item")
	if !errors.As(err, &exitErr) || exitErr.Code != 2 {
		t.Fatalf("expected ExitError(2) on pack uncertain verdict, got %v", err)
	}

	// 5. compare --pack --fail-verdict.
	cmpOut, _, err := run("", "compare", "--pack", "gate", "--scenario", "good=safe-item", "--scenario", "bad=bad-item", "--fail-verdict")
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != 1 || !strings.Contains(cmpOut, "VERDICT") {
		t.Fatalf("expected compare fail verdict exit code 1 + VERDICT table, got err=%v out=%q", err, cmpOut)
	}

	// 6. filter --pack using pass_if and --annotate.
	fltOut, _, err := run("skip-me\nbad-item\n", "filter", "--pack", "gate", "--annotate")
	if err != nil {
		t.Fatalf("filter --pack failed: %v", err)
	}
	if !strings.Contains(fltOut, `"item":"skip-me"`) || !strings.Contains(fltOut, `"verdict":"pass"`) || strings.Contains(fltOut, "bad-item") {
		t.Fatalf("unexpected filter --pack output: %q", fltOut)
	}

	// 7. eval --pack skips masked conditional expectation cleanly.
	dsPath := filepath.Join(dir, "dataset.jsonl")
	dsContent := `{"id":"c1","state":"skip-me","expected":{"needs_check":false,"unsafe":false}}
{"id":"c2","state":"bad-item","expected":{"needs_check":true,"unsafe":true}}
`
	if err := os.WriteFile(dsPath, []byte(dsContent), 0o600); err != nil {
		t.Fatal(err)
	}
	evalOut, _, err := run("", "eval", "--pack", packPath, "--dataset", dsPath, "--json")
	if err != nil {
		t.Fatalf("eval --pack failed: %v", err)
	}
	var evalRep struct {
		Samples int `json:"samples"`
		Pack    *struct {
			Name string `json:"name"`
		} `json:"pack"`
	}
	if err := json.Unmarshal([]byte(evalOut), &evalRep); err != nil {
		t.Fatalf("parse eval json: %v (%q)", err, evalOut)
	}
	// c1 has needs_check evaluated + unsafe skipped (1 sample); c2 has both (2 samples) = 3 samples.
	if evalRep.Pack == nil || evalRep.Pack.Name != "gate" || evalRep.Samples != 3 {
		t.Fatalf("unexpected eval --pack report (expected 3 non-skipped samples): %+v", evalRep)
	}

	// 8. lint --pack validates offline.
	lintOut, _, err := run("", "lint", "--pack", "gate", "--json")
	if err != nil {
		t.Fatalf("lint --pack failed: %v (out=%q)", err, lintOut)
	}
	if !strings.Contains(lintOut, `"questions": 2`) {
		t.Fatalf("unexpected lint --pack output: %q", lintOut)
	}

	// 9. Upfront lock_packs checks reject ad-hoc filter and eval even on empty inputs.
	_, _, err = run("", "filter", "--noul", "ok=Is OK?")
	exitErr = nil
	if !errors.As(err, &exitErr) || exitErr.Code != 2 || !strings.Contains(err.Error(), "lock_packs") {
		t.Fatalf("expected filter lock_packs rejection (exit 2) on empty stdin, got %v", err)
	}
	emptyDS := filepath.Join(dir, "empty.jsonl")
	if err := os.WriteFile(emptyDS, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run("", "eval", "--dataset", emptyDS, "--noul", "ok=Is OK?"); err == nil || !strings.Contains(err.Error(), "lock_packs") {
		t.Fatalf("expected eval lock_packs rejection on empty dataset, got %v", err)
	}
}
