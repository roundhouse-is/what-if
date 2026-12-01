package audit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/roundhouse-is/what-if/internal/pack"
	"github.com/roundhouse-is/what-if/internal/wire"
)

const defaultMaxBytes = int64(100 << 20) // 100 MiB

// Entry is one structured decision audit record written as a single NDJSON line.
type Entry struct {
	Timestamp   string        `json:"ts"`
	TraceID     string        `json:"trace_id,omitempty"`
	Op          string        `json:"op"`
	Caller      string        `json:"caller,omitempty"`
	Pack        *pack.Outcome `json:"pack,omitempty"`
	Model       string        `json:"model,omitempty"`
	Tier        string        `json:"tier,omitempty"`
	Wire        string        `json:"wire,omitempty"`
	StateSHA256 string        `json:"state_sha256,omitempty"`
	MediaSHA256 []string      `json:"media_sha256,omitempty"`
	State       any           `json:"state,omitempty"`
	Query       string        `json:"query,omitempty"`
	Documents   []string      `json:"documents,omitempty"`
	Answers     any           `json:"answers,omitempty"`
	ItemCount   int           `json:"item_count,omitempty"`
	FailedCount int           `json:"failed_count,omitempty"`
	Escalated   bool          `json:"escalated,omitempty"`
	CacheHit    bool          `json:"cache_hit,omitempty"`
	Usage       *wire.Usage   `json:"usage,omitempty"`
	LatencyMS   float64       `json:"latency_ms,omitempty"`
	Error       string        `json:"error,omitempty"`
}

// Ledger appends secret-free NDJSON audit entries to stderr or a 0600 rotating file.
type Ledger struct {
	mu          sync.Mutex
	path        string
	maxBytes    int64
	includeText bool
	isStderr    bool
	stderr      io.Writer
	file        *os.File
	curSize     int64
	closed      bool
}

// Open opens an audit ledger at path ("stderr" or a filesystem file path).
func Open(path string, maxBytes int64, includeText bool) (*Ledger, error) {
	return OpenWithStderr(path, maxBytes, includeText, os.Stderr)
}

// OpenWithStderr opens an audit ledger while allowing callers to inject the stderr writer.
func OpenWithStderr(path string, maxBytes int64, includeText bool, stderr io.Writer) (*Ledger, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, errors.New("audit path must not be empty")
	}
	if maxBytes < 0 {
		return nil, fmt.Errorf("audit max_bytes must be >= 0, got %d", maxBytes)
	}
	if maxBytes == 0 {
		maxBytes = defaultMaxBytes
	}
	if strings.EqualFold(trimmed, "stderr") {
		if stderr == nil {
			stderr = os.Stderr
		}
		return &Ledger{
			path:        "stderr",
			maxBytes:    maxBytes,
			includeText: includeText,
			isStderr:    true,
			stderr:      stderr,
		}, nil
	}

	cleaned := filepath.Clean(trimmed)
	dir := filepath.Dir(cleaned)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create audit directory %q: %w", dir, err)
		}
	}
	f, size, err := openPrivateAppendFile(cleaned)
	if err != nil {
		return nil, err
	}
	return &Ledger{
		path:        cleaned,
		maxBytes:    maxBytes,
		includeText: includeText,
		file:        f,
		curSize:     size,
	}, nil
}

func openPrivateAppendFile(path string) (*os.File, int64, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, 0, fmt.Errorf("open audit ledger %q: %w", path, err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, 0, fmt.Errorf("chmod audit ledger %q: %w", path, err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, fmt.Errorf("stat audit ledger %q: %w", path, err)
	}
	return f, info.Size(), nil
}

// IncludeText reports whether raw state, query, document, and span text are kept.
func (l *Ledger) IncludeText() bool {
	return l != nil && l.includeText
}

// Record serializes e as one NDJSON line and appends it safely under lock.
func (l *Ledger) Record(e Entry) error {
	if l == nil {
		return nil
	}
	if e.Timestamp == "" {
		e.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if !l.includeText {
		e.State = nil
		e.Query = ""
		e.Documents = nil
	}
	line, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("marshal audit entry: %w", err)
	}
	line = append(line, '\n')

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return errors.New("audit ledger closed")
	}
	if l.isStderr {
		_, werr := l.stderr.Write(line)
		return werr
	}
	if l.file == nil {
		f, size, err := openPrivateAppendFile(l.path)
		if err != nil {
			return err
		}
		l.file = f
		l.curSize = size
	}
	if l.maxBytes > 0 && l.curSize > 0 && l.curSize+int64(len(line)) > l.maxBytes {
		if err := l.rotateLocked(); err != nil {
			return err
		}
	}
	n, werr := l.file.Write(line)
	l.curSize += int64(n)
	if werr != nil {
		return fmt.Errorf("write audit ledger %q: %w", l.path, werr)
	}
	return nil
}

func (l *Ledger) rotateLocked() error {
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
	backup := l.path + ".1"
	if _, err := os.Stat(l.path); err == nil {
		if err := os.Rename(l.path, backup); err != nil {
			return fmt.Errorf("rotate audit ledger %q -> %q: %w", l.path, backup, err)
		}
		_ = os.Chmod(backup, 0o600)
	}
	f, size, err := openPrivateAppendFile(l.path)
	if err != nil {
		return err
	}
	l.file = f
	l.curSize = size
	return nil
}

// Close flushes and closes the audit ledger file handle cleanly.
func (l *Ledger) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	if l.file != nil {
		err := l.file.Close()
		l.file = nil
		return err
	}
	return nil
}

// HashBytes computes the prefixed SHA-256 hex digest of raw bytes.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// HashJSON computes the prefixed SHA-256 hex digest of compact JSON-encoded v.
func HashJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return HashBytes(b)
}
