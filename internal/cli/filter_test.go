package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCLIFilterOrderedJSONLFieldAndContext(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
			State any    `json:"state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)

		b, _ := json.Marshal(req.State)
		s := string(b)
		if strings.Contains(s, "slow-first") {
			// Delay line 0 longer than subsequent lines to verify --keep-order.
			time.Sleep(40 * time.Millisecond)
		}

		p := 0.94
		switch {
		case strings.Contains(s, "drop-me"):
			p = 0.06
		case strings.Contains(s, "unsure-me"):
			p = 0.52
		}
		// Require context to be forwarded when --context is set.
		if strings.Contains(s, "ctx_reject") {
			p = 0.05
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   req.Model,
			"answers": map[string]any{"hit": map[string]any{"type": "noul", "noul": p}},
			"usage":   map[string]int64{"input_tokens": 5, "output_tokens": 0},
		})
	}))
	defer srv.Close()

	cfgPath := filepath.Join(dir, "config.toml")
	cfgBody := "base_url = \"" + srv.URL + "\"\nwire = \"systemone\"\nmin_confidence = 0.70\n[tiers.fast]\nmodel = \"clef-flash\"\n"
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	runFilter := func(stdin string, args ...string) (stdout, stderr string, err error) {
		cmd := NewRootCmd()
		var outBuf, errBuf bytes.Buffer
		cmd.SetIn(strings.NewReader(stdin))
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(append([]string{"--config", cfgPath, "filter"}, args...))
		err = cmd.Execute()
		return outBuf.String(), errBuf.String(), err
	}

	// 1. Ordered streaming preserving order even when item 0 is slowest.
	input := "slow-first\n\ndrop-me\nunsure-me\nfast-last\n"
	stdout, stderr, err := runFilter(input, "--noul", "hit=Relevant?", "--parallel", "4", "--on-uncertain", "stderr")
	if err != nil {
		t.Fatalf("ordered filter failed: %v stderr=%s", err, stderr)
	}
	if stdout != "slow-first\nfast-last\n" {
		t.Fatalf("unexpected ordered stdout:\n%q", stdout)
	}
	if stderr != "unsure-me\n" {
		t.Fatalf("expected unsure-me on stderr, got:\n%q", stderr)
	}

	// 2. JSONL --field projection + --context + --annotate preserves full object.
	jsonl := "{\"id\":1,\"commit\":{\"msg\":\"slow-first breaking\"}}\n{\"id\":2,\"commit\":{\"msg\":\"drop-me docs\"}}\n"
	outAnn, _, err := runFilter(jsonl, "--input-format", "jsonl", "--field", "commit.msg", "--context", "api_v2", "--annotate", "--noul", "hit=Breaking?")
	if err != nil {
		t.Fatalf("jsonl --field --annotate failed: %v", err)
	}
	var rec annotatedLine
	if uerr := json.Unmarshal([]byte(strings.TrimSpace(outAnn)), &rec); uerr != nil {
		t.Fatalf("invalid annotated JSONL %q: %v", outAnn, uerr)
	}
	itemObj, ok := rec.Item.(map[string]any)
	if !ok || itemObj["id"] != float64(1) || rec.Confidence < 0.85 {
		t.Fatalf("unexpected annotated item: %+v", rec)
	}

	// 3. --context overrides predicate behavior (proves context reached upstream).
	_, _, err = runFilter("slow-first\n", "--context", "ctx_reject", "--noul", "hit=Relevant?")
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 1 {
		t.Fatalf("expected ExitError(1) when context causes zero matches, got %v", err)
	}

	// 4. --invert-match (-v) emits confident drops with non-zero drop confidence.
	invOut, _, err := runFilter("slow-first\ndrop-me\nunsure-me\n", "-v", "--annotate", "--noul", "hit=Relevant?")
	if err != nil {
		t.Fatalf("invert-match failed: %v", err)
	}
	var invRec annotatedLine
	if uerr := json.Unmarshal([]byte(strings.TrimSpace(invOut)), &invRec); uerr != nil || invRec.Item != "drop-me" || invRec.Confidence < 0.85 {
		t.Fatalf("unexpected invert-match record: out=%q rec=%+v err=%v", invOut, invRec, uerr)
	}

	// 5. --on-uncertain keep vs fail.
	keepOut, _, err := runFilter("unsure-me\n", "--on-uncertain", "keep", "--noul", "hit=Relevant?")
	if err != nil || keepOut != "unsure-me\n" {
		t.Fatalf("expected keep to emit unsure-me, got err=%v out=%q", err, keepOut)
	}
	_, _, err = runFilter("unsure-me\n", "--on-uncertain", "fail", "--noul", "hit=Relevant?")
	if !errors.As(err, &exitErr) || exitErr.Code != 2 {
		t.Fatalf("expected ExitError(2) for --on-uncertain=fail, got %v", err)
	}
}

func TestCLIFilterModeAnyAndErrors(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			State string `json:"state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if strings.Contains(req.State, "boom") {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream down"}}`))
			return
		}
		p1, p2 := 0.90, 0.10
		if strings.Contains(req.State, "neither") {
			p1, p2 = 0.05, 0.08
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "clef-flash",
			"answers": map[string]any{
				"q1": map[string]any{"type": "noul", "noul": p1},
				"q2": map[string]any{"type": "noul", "noul": p2},
			},
		})
	}))
	defer srv.Close()

	cfgPath := filepath.Join(dir, "config.toml")
	cfgBody := "base_url = \"" + srv.URL + "\"\nwire = \"systemone\"\nmin_confidence = 0.70\n[tiers.fast]\nmodel = \"clef-flash\"\n"
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	run := func(stdin string, args ...string) (string, error) {
		cmd := NewRootCmd()
		var outBuf, errBuf bytes.Buffer
		cmd.SetIn(strings.NewReader(stdin))
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(append([]string{"--config", cfgPath, "filter"}, args...))
		err := cmd.Execute()
		return outBuf.String(), err
	}

	// --mode any keeps one-of-two matches; --mode all drops it (exit 1).
	anyOut, err := run("one-true\nneither\n", "--mode", "any", "--noul", "q1=A?", "--noul", "q2=B?")
	if err != nil || anyOut != "one-true\n" {
		t.Fatalf("expected --mode any to match one-true, got err=%v out=%q", err, anyOut)
	}
	var exitErr *ExitError
	_, err = run("one-true\nneither\n", "--mode", "all", "--noul", "q1=A?", "--noul", "q2=B?")
	if !errors.As(err, &exitErr) || exitErr.Code != 1 {
		t.Fatalf("expected ExitError(1) for --mode all with zero matches, got %v", err)
	}

	// Mid-stream HTTP 500 cancels cleanly and returns ExitError(2).
	_, err = run("one-true\nboom\none-true\n", "--parallel", "2", "--noul", "q1=A?", "--noul", "q2=B?")
	if !errors.As(err, &exitErr) || exitErr.Code != 2 {
		t.Fatalf("expected ExitError(2) on upstream 500, got %v", err)
	}

	// Invalid inputs abort with ExitError(2).
	for _, tc := range []struct {
		stdin string
		args  []string
	}{
		{"not-json\n", []string{"--input-format", "jsonl", "--noul", "q1=A?"}},
		{`{"a":1}` + "\n", []string{"--input-format", "jsonl", "--field", "missing", "--noul", "q1=A?"}},
		{"x\n", []string{"--context", "-", "--noul", "q1=A?"}},
		{"x\n", []string{"--choice", "c=Pick?|a,b"}},
	} {
		_, err := run(tc.stdin, tc.args...)
		if !errors.As(err, &exitErr) || exitErr.Code != 2 {
			t.Fatalf("expected ExitError(2) for %v, got %v", tc.args, err)
		}
	}
}

func TestCLIFilterAbortDoesNotHangOnOpenPipe(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "clef-flash",
			"answers": map[string]any{"q1": map[string]any{"type": "noul", "noul": 0.52}},
		})
	}))
	defer srv.Close()

	cfgPath := filepath.Join(dir, "config.toml")
	cfgBody := "base_url = \"" + srv.URL + "\"\nwire = \"systemone\"\nmin_confidence = 0.70\n[tiers.fast]\nmodel = \"clef-flash\"\n"
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. --on-uncertain=fail returns immediately even while stdin writer remains open.
	pr1, pw1 := io.Pipe()
	defer func() { _ = pw1.Close(); _ = pr1.Close() }()
	go func() { _, _ = io.WriteString(pw1, "uncertain-line\n") }()

	done1 := make(chan error, 1)
	go func() {
		cmd := NewRootCmd()
		var outBuf, errBuf bytes.Buffer
		cmd.SetIn(pr1)
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"--config", cfgPath, "filter", "--on-uncertain", "fail", "--noul", "q1=Match?"})
		done1 <- cmd.Execute()
	}()
	select {
	case err := <-done1:
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != 2 {
			t.Fatalf("expected ExitError(2) on open pipe fail, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("filter hung waiting for open stdin pipe on --on-uncertain=fail")
	}

	// 2. Context cancellation returns context.Canceled promptly without hanging on open stdin pipe.
	pr2, pw2 := io.Pipe()
	defer func() { _ = pw2.Close(); _ = pr2.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	done2 := make(chan error, 1)
	go func() {
		cmd := NewRootCmd()
		var outBuf, errBuf bytes.Buffer
		cmd.SetIn(pr2)
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{"--config", cfgPath, "filter", "--noul", "q1=Match?"})
		done2 <- cmd.ExecuteContext(ctx)
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case err := <-done2:
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != 2 || !errors.Is(err, context.Canceled) {
			t.Fatalf("expected ExitError(2, context.Canceled) on cancel, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("filter hung waiting for open stdin pipe on context cancel")
	}
}
