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

	"github.com/roundhouse-is/what-if/internal/eval"
)

func TestCLIEvalVCRAndGates(t *testing.T) {
	dir := t.TempDir()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			State string `json:"state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		p := 0.85
		if strings.Contains(req.State, "ambiguous") {
			p = 0.48 // confidence = 0.04, wrong when expected=true
		}
		if strings.Contains(req.State, "inverted") {
			p = 1.0
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "clef-flash",
			"answers": map[string]any{
				"ok": map[string]any{"type": "noul", "noul": p},
			},
			"usage": map[string]int64{"input_tokens": 8},
		})
	}))

	cfgPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte("base_url = \""+upstream.URL+"\"\nwire = \"systemone\"\n[tiers.fast]\nmodel = \"clef-flash\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	goodDS := filepath.Join(dir, "good.jsonl")
	goodLines := strings.Join([]string{
		`{"id":"1","state":"ok-1","expected":{"ok":true}}`,
		`{"id":"2","state":"ok-2","expected":{"ok":true}}`,
		`{"id":"3","state":"ambiguous-wrong","expected":{"ok":true}}`,
	}, "\n")
	if err := os.WriteFile(goodDS, []byte(goodLines), 0o600); err != nil {
		t.Fatal(err)
	}

	cassette := filepath.Join(dir, "eval-vcr.jsonl")

	run := func(args ...string) (string, error) {
		cmd := NewRootCmd()
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(append([]string{"--config", cfgPath}, args...))
		err := cmd.Execute()
		return out.String(), err
	}

	// Record once at threshold 0.0.
	recOut, err := run("eval", "--dataset", goodDS, "--noul", "ok=Valid?", "--thresholds", "0.0,0.5", "--record", cassette)
	if err != nil {
		t.Fatalf("eval --record failed: %v\n%s", err, recOut)
	}
	if !strings.Contains(recOut, "min_confidence = 0.50") || !strings.Contains(recOut, "gates: PASS") {
		t.Fatalf("expected TOML min_confidence recommendation in table output:\n%s", recOut)
	}

	// Inverted dataset trips --max-ece and --max-brier with exit code 2.
	badDS := filepath.Join(dir, "bad.jsonl")
	if err := os.WriteFile(badDS, []byte(`{"id":"inv","state":"inverted","expected":{"ok":false}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = run("eval", "--dataset", badDS, "--noul", "ok=Valid?", "--max-ece", "0.10", "--max-brier", "0.20")
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 2 {
		t.Fatalf("expected ExitError(2) for breached calibration gates, got %v", err)
	}

	// Shut down upstream completely and sweep new thresholds using --replay!
	upstream.Close()
	repJSON, err := run("eval", "--dataset", goodDS, "--noul", "ok=Valid?", "--thresholds", "0.0,0.5,0.8", "--replay", cassette, "--json")
	if err != nil {
		t.Fatalf("offline eval --replay failed: %v", err)
	}
	var rep eval.Report
	if err := json.Unmarshal([]byte(repJSON), &rep); err != nil {
		t.Fatalf("decode eval report JSON: %v", err)
	}
	if rep.Cases != 3 || len(rep.Overall.Curve) != 3 || rep.Overall.RecommendedMinConfidence == nil || *rep.Overall.RecommendedMinConfidence != 0.5 {
		t.Fatalf("unexpected replayed eval report: %+v", rep)
	}
}
