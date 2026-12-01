package audit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestLedgerFileModeRotationAndRedaction(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "decision-audit.jsonl")

	// Pre-create parent dir and file with overly permissive mode to verify 0600 enforcement.
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	l, err := Open(path, 220, false)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
		t.Fatalf("expected mode 0600, got %04o", perm)
	}

	// Write enough entries to trigger .1 rollover and verify raw text fields are stripped.
	for i := range 5 {
		err := l.Record(Entry{
			Op:          "decide",
			Caller:      "cli",
			Model:       "clef-flash",
			Tier:        "fast",
			StateSHA256: HashJSON(fmt.Sprintf("state-%d", i)),
			State:       "secret-raw-state",
			Query:       "secret-query",
			Documents:   []string{"secret-doc"},
			LatencyMS:   float64(i + 1),
		})
		if err != nil {
			t.Fatalf("Record(%d): %v", i, err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	backupInfo, err := os.Stat(path + ".1")
	if err != nil {
		t.Fatalf("expected rotated backup %s.1: %v", path, err)
	}
	if perm := backupInfo.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
		t.Fatalf("expected backup mode 0600, got %04o", perm)
	}

	primaryBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	backupBytes, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	combined := string(backupBytes) + string(primaryBytes)
	if strings.Contains(combined, "secret-raw-state") || strings.Contains(combined, "secret-query") || strings.Contains(combined, "secret-doc") {
		t.Fatalf("include_text=false leaked raw text into audit log:\n%s", combined)
	}

	var decoded Entry
	firstLine := strings.Split(strings.TrimSpace(string(primaryBytes)), "\n")[0]
	if err := json.Unmarshal([]byte(firstLine), &decoded); err != nil {
		t.Fatalf("decode primary line %q: %v", firstLine, err)
	}
	if decoded.Timestamp == "" || decoded.Op != "decide" || !strings.HasPrefix(decoded.StateSHA256, "sha256:") {
		t.Fatalf("unexpected decoded audit entry: %+v", decoded)
	}
}

func TestLedgerStderrAndConcurrentWrites(t *testing.T) {
	var buf bytes.Buffer
	l, err := OpenWithStderr("STDERR", 0, true, &buf)
	if err != nil {
		t.Fatalf("OpenWithStderr: %v", err)
	}

	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if err := l.Record(Entry{
				Op:        "rerank",
				Query:     "q",
				Documents: []string{"doc"},
				State:     map[string]int{"i": idx},
			}); err != nil {
				t.Errorf("concurrent Record(%d): %v", idx, err)
			}
		}(i)
	}
	wg.Wait()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 16 {
		t.Fatalf("expected 16 NDJSON lines, got %d:\n%s", len(lines), buf.String())
	}
	if !strings.Contains(lines[0], `"query":"q"`) || !strings.Contains(lines[0], `"documents":["doc"]`) {
		t.Fatalf("expected include_text=true to retain query/documents: %s", lines[0])
	}
}
