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

	"github.com/roundhouse-is/what-if/internal/lint"
)

func TestCLILintOfflineStrictAndSemantic(t *testing.T) {
	dir := t.TempDir()

	// Offline default must make zero network calls even with an unreachable endpoint.
	unreachableCfg := filepath.Join(dir, "offline.toml")
	if err := os.WriteFile(unreachableCfg, []byte("base_url = \"http://127.0.0.1:1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	run := func(cfgFile string, args ...string) (string, error) {
		cmd := NewRootCmd()
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		fullArgs := args
		if cfgFile != "" {
			fullArgs = append([]string{"--config", cfgFile}, args...)
		}
		cmd.SetArgs(fullArgs)
		err := cmd.Execute()
		return out.String(), err
	}

	// Clean noul check passes cleanly offline.
	out, err := run(unreachableCfg, "lint", "--noul", "docs_updated=Does this change update documentation?")
	if err != nil || !strings.Contains(out, "status=PASS") {
		t.Fatalf("expected offline lint PASS, err=%v out=%s", err, out)
	}

	// Gate-like ID triggers Q008 info only -> even --strict passes with exit 0.
	outInfo, err := run(unreachableCfg, "lint", "--noul", "approve=Does evidence match checklist?", "--strict")
	if err != nil || !strings.Contains(outInfo, "Q008") || !strings.Contains(outInfo, "status=PASS") {
		t.Fatalf("expected Q008 info to pass under --strict, err=%v out=%s", err, outInfo)
	}

	// Warning Q005 (negation polarity): passes without --strict, exits 2 with --strict!
	if _, err := run(unreachableCfg, "lint", "--noul", "clean=Does this not fail checks?"); err != nil {
		t.Fatalf("expected warn without --strict to exit 0, got %v", err)
	}
	_, strictErr := run(unreachableCfg, "lint", "--noul", "clean=Does this not fail checks?", "--strict")
	var exitErr *ExitError
	if !errors.As(strictErr, &exitErr) || exitErr.Code != 2 {
		t.Fatalf("expected ExitError(2) for Q005 with --strict, got %v", strictErr)
	}

	// Structural error Q001 (from --questions-file invalid choice) exits 2 even without --strict.
	badQFile := filepath.Join(dir, "bad-q.json")
	if err := os.WriteFile(badQFile, []byte(`{"pick":{"type":"choice","instructions":"Pick","criteria":{"only":"Single"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, q001Err := run(unreachableCfg, "lint", "--questions-file", badQFile)
	if !errors.As(q001Err, &exitErr) || exitErr.Code != 2 {
		t.Fatalf("expected ExitError(2) for Q001 schema error, got %v", q001Err)
	}

	// --semantic queries sensor endpoint and emits S001 JSON output.
	semSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "clef-flash",
			"answers": map[string]any{
				"double_barreled":         map[string]any{"type": "noul", "noul": 0.92},
				"unobservable_subjective": map[string]any{"type": "noul", "noul": 0.10},
			},
			"usage": map[string]int64{"input_tokens": 9},
		})
	}))
	defer semSrv.Close()

	semCfg := filepath.Join(dir, "semantic.toml")
	if err := os.WriteFile(semCfg, []byte("base_url = \""+semSrv.URL+"\"\nwire = \"systemone\"\n[tiers.fast]\nmodel = \"clef-flash\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	semJSON, err := run(semCfg, "lint", "--noul", "combo=Is A true and B updated?", "--semantic", "--json")
	if err != nil {
		t.Fatalf("semantic lint --json failed: %v", err)
	}
	var rep lint.Report
	if err := json.Unmarshal([]byte(semJSON), &rep); err != nil {
		t.Fatalf("decode lint report JSON: %v", err)
	}
	if !rep.Semantic || rep.Warnings != 1 || len(rep.Findings) != 1 || rep.Findings[0].RuleID != "S001" {
		t.Fatalf("expected single S001 finding in semantic report, got %+v", rep)
	}

	// Blank instructions (Q001) must fail offline before attempting --semantic network call.
	blankInstrFile := filepath.Join(dir, "blank-instr.json")
	if err := os.WriteFile(blankInstrFile, []byte(`{"blank":{"type":"noul","instructions":"   "}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, blankErr := run(unreachableCfg, "lint", "--questions-file", blankInstrFile, "--semantic")
	if !errors.As(blankErr, &exitErr) || exitErr.Code != 2 {
		t.Fatalf("expected Q001 ExitError(2) before semantic dial, got %v", blankErr)
	}
}
