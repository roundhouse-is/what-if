package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/roundhouse-is/what-if/internal/decide"
	"github.com/roundhouse-is/what-if/internal/wire"
)

func TestRenderSpanHighlightsUTF8AndStacking(t *testing.T) {
	state := "Café naïve: contact jane@example.com now"
	emailText := "jane@example.com"
	byteIdx := strings.Index(state, emailText)
	startRune := int64(utf8.RuneCountInString(state[:byteIdx]))
	endRune := startRune + int64(utf8.RuneCountInString(emailText))

	answers := wire.NewOrderedMap[decide.EnrichedAnswer]()
	answers.Set("pii", decide.EnrichedAnswer{
		Type: "span",
		Spans: []wire.Span{
			{Label: "email", Text: emailText, Start: startRune, End: endRune, Score: 0.982},
		},
	})

	var buf bytes.Buffer
	renderSpanHighlights(&buf, state, answers, false)
	out := buf.String()
	if strings.Contains(out, "\x1b[") {
		t.Fatalf("unexpected ANSI escape in non-color output:\n%s", out)
	}

	wantCaretLine := "    | " + strings.Repeat(" ", int(startRune)) + strings.Repeat("^", len(emailText)) + " email (0.982)"
	if !strings.Contains(out, "  1 | "+state) || !strings.Contains(out, wantCaretLine) {
		t.Fatalf("misaligned UTF-8 span highlight:\ngot:\n%s\nwant caret line:\n%s", out, wantCaretLine)
	}

	// Overlapping multi-line + CRLF + color ANSI toggle.
	mlState := "alpha beta\r\ngamma delta"
	mlAnswers := wire.NewOrderedMap[decide.EnrichedAnswer]()
	mlAnswers.Set("tok", decide.EnrichedAnswer{
		Type: "span",
		Spans: []wire.Span{
			{Label: "outer", Start: 0, End: 10, Score: 0.800},
			{Label: "inner", Start: 6, End: 10, Score: 0.950},
			{Label: "second_line", Start: 12, End: 17, Score: 0.910},
		},
	})

	var mlBuf bytes.Buffer
	renderSpanHighlights(&mlBuf, mlState, mlAnswers, true)
	mlOut := mlBuf.String()
	if !strings.Contains(mlOut, "\x1b[1;36m") {
		t.Fatalf("expected ANSI highlight when useColor=true:\n%s", mlOut)
	}
	for _, want := range []string{
		"  1 | alpha beta",
		"    | \x1b[1;36m^^^^^^^^^^ outer (0.800)\x1b[0m",
		"    |       \x1b[1;36m^^^^ inner (0.950)\x1b[0m",
		"  2 | gamma delta",
		"    | \x1b[1;36m^^^^^ second_line (0.910)\x1b[0m",
	} {
		if !strings.Contains(mlOut, want) {
			t.Fatalf("missing %q in multiline span output:\n%s", want, mlOut)
		}
	}
}

func TestRenderSpanHighlightsBoundsClampingAndColorEnv(t *testing.T) {
	answers := wire.NewOrderedMap[decide.EnrichedAnswer]()
	answers.Set("bounds", decide.EnrichedAnswer{
		Type: "span",
		Spans: []wire.Span{
			{Label: "oob", Start: -5, End: 99999, Score: 0.700},
			{Label: "reversed", Start: 5, End: 2, Score: 0.650},
		},
	})

	var buf bytes.Buffer
	renderSpanHighlights(&buf, "hello", answers, false)
	out := buf.String()
	if !strings.Contains(out, "^^^^^ oob (0.700)") || !strings.Contains(out, "  ^^^ reversed (0.650)") {
		t.Fatalf("unexpected clamped span output:\n%s", out)
	}

	// Trailing newline must clamp OOB spans onto the last line rather than dropping them.
	trailingBuf := bytes.Buffer{}
	trailingAns := wire.NewOrderedMap[decide.EnrichedAnswer]()
	trailingAns.Set("eof", decide.EnrichedAnswer{
		Type: "span",
		Spans: []wire.Span{
			{Label: "oob", Start: 10, End: 20, Score: 0.700},
		},
	})
	renderSpanHighlights(&trailingBuf, "hello\n", trailingAns, false)
	if !strings.Contains(trailingBuf.String(), "  1 | hello") || !strings.Contains(trailingBuf.String(), "     ^ oob (0.700)") {
		t.Fatalf("expected OOB span past trailing newline to clamp onto line 1:\n%s", trailingBuf.String())
	}

	if shouldUseColor(&buf) {
		t.Fatal("bytes.Buffer must not enable ANSI color")
	}
	t.Setenv("NO_COLOR", "1")
	if shouldUseColor(os.Stdout) {
		t.Fatal("NO_COLOR=1 must disable ANSI color")
	}
}

func TestCLIAskSpanFlagEndToEnd(t *testing.T) {
	dir := t.TempDir()
	const sampleState = "Reach jane@example.com today."
	emailStart := int64(strings.Index(sampleState, "jane@example.com"))
	emailEnd := emailStart + int64(len("jane@example.com"))

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model     string `json:"model"`
			Questions map[string]struct {
				Type string `json:"type"`
			} `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Questions["pii"].Type != "roundhouse.span" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": req.Model,
			"answers": map[string]any{
				"pii": map[string]any{
					"type": "roundhouse.span",
					"spans": []map[string]any{
						{"label": "email", "text": "jane@example.com", "start": emailStart, "end": emailEnd, "score": 0.975},
					},
				},
			},
			"usage": map[string]int64{"input_tokens": 12, "output_tokens": 0},
		})
	}))
	defer upstream.Close()

	cfgPath := filepath.Join(dir, "config.toml")
	// Note: enable_spans is NOT set in config; --span CLI flag enables it cleanly.
	cfgBody := "base_url = \"" + upstream.URL + "\"\nwire = \"systemone\"\n[tiers.fast]\nmodel = \"clef-flash\"\n"
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := NewRootCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{
		"--config", cfgPath, "ask",
		"--state", sampleState,
		"--span", "pii=Find PII|email:Email address",
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("ask --span failed: %v stderr=%s", err, errBuf.String())
	}
	for _, want := range []string{"1 spans", "spans[pii]:", "1 | " + sampleState, "^^^^^^^^^^^^^^^^ email (0.975)"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("expected %q in ask --span output:\n%s", want, out.String())
		}
	}

	// compare --span renders span count summaries instead of empty ranking.
	cmpCmd := NewRootCmd()
	var cmpOut, cmpErr bytes.Buffer
	cmpCmd.SetOut(&cmpOut)
	cmpCmd.SetErr(&cmpErr)
	cmpCmd.SetArgs([]string{
		"--config", cfgPath, "compare",
		"--scenario", "s1=" + sampleState,
		"--scenario", "s2=" + sampleState,
		"--span", "pii=Find PII|email:Email address",
	})
	if err := cmpCmd.Execute(); err != nil {
		t.Fatalf("compare --span failed: %v stderr=%s", err, cmpErr.String())
	}
	if !strings.Contains(cmpOut.String(), "spans=[s1=1, s2=1]") {
		t.Fatalf("expected span count summary in compare output:\n%s", cmpOut.String())
	}
}
