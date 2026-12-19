package wire

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/roundhouse-is/what-if/internal/config"
)

const cassetteMaxLineBytes = 16 << 20

type digestMediaEntry struct {
	Kind   string `json:"kind"`
	MIME   string `json:"mime"`
	SHA256 string `json:"sha256"`
}

type decideDigestPayload struct {
	V         int                   `json:"v"`
	Op        string                `json:"op"`
	Model     string                `json:"model"`
	Wire      string                `json:"wire"`
	HasState  bool                  `json:"has_state"`
	State     any                   `json:"state,omitempty"`
	Media     []digestMediaEntry    `json:"media,omitempty"`
	Questions *OrderedMap[Question] `json:"questions"`
}

type rerankDigestPayload struct {
	V          int      `json:"v"`
	Op         string   `json:"op"`
	Model      string   `json:"model"`
	Query      string   `json:"query"`
	Docs       []string `json:"docs"`
	TopN       *int     `json:"top_n,omitempty"`
	ReturnDocs bool     `json:"return_docs"`
}

// ComputeDecideDigest returns the normalized content digest (excluding secrets,
// endpoint hosts, cache_key, and per-question min_confidence) and media digests.
func ComputeDecideDigest(target config.ResolvedTarget, ask Ask) (string, []string, error) {
	var mediaEntries []digestMediaEntry
	var mediaDigests []string
	if len(ask.Media) > 0 {
		mediaEntries = make([]digestMediaEntry, 0, len(ask.Media))
		mediaDigests = make([]string, 0, len(ask.Media))
		for _, part := range ask.Media {
			sum := sha256.Sum256(part.Data)
			hexSum := hex.EncodeToString(sum[:])
			mediaEntries = append(mediaEntries, digestMediaEntry{
				Kind:   part.Kind,
				MIME:   part.MIME,
				SHA256: hexSum,
			})
			mediaDigests = append(mediaDigests, "sha256:"+hexSum)
		}
	}

	var stateVal any
	if ask.HasState {
		stateVal = normalizeDigestValue(ask.State)
	}

	payload := decideDigestPayload{
		V:         1,
		Op:        "decide",
		Model:     target.Model,
		Wire:      selectWire(target.Wire, ask),
		HasState:  ask.HasState,
		State:     stateVal,
		Media:     mediaEntries,
		Questions: stripQuestionThresholds(ask.Questions),
	}

	b, err := json.Marshal(payload)
	if err != nil {
		return "", nil, fmt.Errorf("marshal decide digest payload: %w", err)
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), mediaDigests, nil
}

// ComputeRerankDigest returns the normalized content digest for a rerank call.
func ComputeRerankDigest(target config.ResolvedTarget, query string, docs []string, topN *int, returnDocs bool) (string, error) {
	payload := rerankDigestPayload{
		V:          1,
		Op:         "rerank",
		Model:      target.Model,
		Query:      query,
		Docs:       docs,
		TopN:       topN,
		ReturnDocs: returnDocs,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal rerank digest payload: %w", err)
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func normalizeDigestValue(v any) any {
	raw, ok := v.(json.RawMessage)
	if !ok {
		return v
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return string(raw)
	}
	return decoded
}

func stripQuestionThresholds(src *OrderedMap[Question]) *OrderedMap[Question] {
	if src == nil {
		return nil
	}
	cloned := NewOrderedMap[Question]()
	for _, entry := range src.Entries {
		q := entry.Value
		q.MinConfidence = nil
		cloned.Set(entry.Key, q)
	}
	return cloned
}

func sanitizeMetaEndpoint(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err == nil && u.Path != "" {
		return u.Path
	}
	if strings.HasPrefix(trimmed, "/") {
		return trimmed
	}
	return ""
}

func sanitizeReplyForStorage(reply Reply) Reply {
	stored := reply
	stored.Meta.Endpoint = sanitizeMetaEndpoint(reply.Meta.Endpoint)
	stored.Meta.CacheHit = false
	if reply.Answers != nil {
		hasSpans := false
		for _, entry := range reply.Answers.Entries {
			if len(entry.Value.Spans) > 0 {
				hasSpans = true
				break
			}
		}
		if hasSpans {
			clonedAnswers := NewOrderedMap[Answer]()
			for _, entry := range reply.Answers.Entries {
				a := entry.Value
				if len(a.Spans) > 0 {
					spans := slices.Clone(a.Spans)
					for i := range spans {
						spans[i].Text = ""
					}
					a.Spans = spans
				}
				clonedAnswers.Set(entry.Key, a)
			}
			stored.Answers = clonedAnswers
		}
	}
	return stored
}

func rehydrateReplySpans(reply Reply, ask Ask) Reply {
	if !ask.HasState || reply.Answers == nil {
		return reply
	}
	stateStr, ok := ask.State.(string)
	if !ok {
		return reply
	}
	needsRehydrate := false
	for _, entry := range reply.Answers.Entries {
		for _, sp := range entry.Value.Spans {
			if sp.Text == "" && sp.Start >= 0 && sp.Start <= sp.End {
				needsRehydrate = true
				break
			}
		}
		if needsRehydrate {
			break
		}
	}
	if !needsRehydrate {
		return reply
	}
	runes := []rune(stateStr)
	runeLen := int64(len(runes))
	clonedAnswers := NewOrderedMap[Answer]()
	changed := false
	for _, entry := range reply.Answers.Entries {
		a := entry.Value
		if len(a.Spans) > 0 {
			var spans []Span
			for i, sp := range a.Spans {
				if sp.Text == "" && sp.Start >= 0 && sp.Start <= sp.End && sp.End <= runeLen {
					if spans == nil {
						spans = slices.Clone(a.Spans)
					}
					spans[i].Text = string(runes[sp.Start:sp.End])
					changed = true
				}
			}
			if spans != nil {
				a.Spans = spans
			}
		}
		clonedAnswers.Set(entry.Key, a)
	}
	if !changed {
		return reply
	}
	out := reply
	out.Answers = clonedAnswers
	return out
}

func sanitizeRerankForStorage(reply RerankReply) RerankReply {
	stored := reply
	stored.Meta.Endpoint = sanitizeMetaEndpoint(reply.Meta.Endpoint)
	stored.Meta.CacheHit = false
	return stored
}

type cassetteEntry struct {
	V            int             `json:"v"`
	Digest       string          `json:"digest"`
	Op           string          `json:"op"`
	Model        string          `json:"model,omitempty"`
	Wire         string          `json:"wire,omitempty"`
	MediaDigests []string        `json:"media_digests,omitempty"`
	Reply        json.RawMessage `json:"reply"`
	RecordedAt   string          `json:"recorded_at"`
}

// Cassette records or replays normalized wire replies as deterministic JSONL lines.
type Cassette struct {
	mode    string
	path    string
	mu      sync.RWMutex
	file    *os.File
	seen    map[string]struct{}
	entries map[string]cassetteEntry
	now     func() time.Time
}

// NewCassetteRecorder opens or creates a VCR JSONL cassette file for recording.
func NewCassetteRecorder(path string) (*Cassette, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, errors.New("vcr record path must not be empty")
	}
	if dir := filepath.Dir(trimmed); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create cassette dir %q: %w", dir, err)
		}
	}

	seen := make(map[string]struct{})
	existing, err := readCassetteEntries(trimmed, true)
	if err != nil {
		return nil, err
	}
	for _, entry := range existing {
		seen[entry.Digest] = struct{}{}
	}

	f, err := os.OpenFile(trimmed, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open cassette %q for record: %w", trimmed, err)
	}

	return &Cassette{
		mode: "record",
		path: trimmed,
		file: f,
		seen: seen,
		now:  time.Now,
	}, nil
}

// NewCassetteReplayer loads an existing VCR JSONL cassette file for offline replay.
func NewCassetteReplayer(path string) (*Cassette, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, errors.New("vcr replay path must not be empty")
	}
	existing, err := readCassetteEntries(trimmed, false)
	if err != nil {
		return nil, err
	}
	entries := make(map[string]cassetteEntry, len(existing))
	for _, entry := range existing {
		entries[entry.Digest] = entry
	}
	return &Cassette{
		mode:    "replay",
		path:    trimmed,
		entries: entries,
		now:     time.Now,
	}, nil
}

func readCassetteEntries(path string, allowMissing bool) ([]cassetteEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		if allowMissing && errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("open cassette %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), cassetteMaxLineBytes)

	var entries []cassetteEntry
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var entry cassetteEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return nil, fmt.Errorf("parse cassette %q line %d: %w", path, lineNo, err)
		}
		if entry.V != 1 || entry.Digest == "" || entry.Op == "" || len(entry.Reply) == 0 {
			return nil, fmt.Errorf("invalid cassette %q line %d: missing required fields", path, lineNo)
		}
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read cassette %q: %w", path, err)
	}
	return entries, nil
}

// Mode returns "record", "replay", or "" if nil.
func (c *Cassette) Mode() string {
	if c == nil {
		return ""
	}
	return c.mode
}

// RecordDecide persists one decide wire response keyed by digest if not already recorded.
func (c *Cassette) RecordDecide(digest, model, wireName string, mediaDigests []string, reply Reply) error {
	return c.appendEntry(digest, "decide", model, wireName, mediaDigests, sanitizeReplyForStorage(reply))
}

// RecordRerank persists one rerank wire response keyed by digest if not already recorded.
func (c *Cassette) RecordRerank(digest, model string, reply RerankReply) error {
	return c.appendEntry(digest, "rerank", model, "rerank", nil, sanitizeRerankForStorage(reply))
}

func (c *Cassette) appendEntry(digest, op, model, wireName string, mediaDigests []string, reply any) error {
	if c == nil || c.mode != "record" {
		return nil
	}
	rawReply, err := json.Marshal(reply)
	if err != nil {
		return fmt.Errorf("marshal %s reply for cassette: %w", op, err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.file == nil {
		return errors.New("cassette recorder is closed")
	}
	if _, exists := c.seen[digest]; exists {
		return nil
	}

	entry := cassetteEntry{
		V:            1,
		Digest:       digest,
		Op:           op,
		Model:        model,
		Wire:         wireName,
		MediaDigests: mediaDigests,
		Reply:        rawReply,
		RecordedAt:   c.now().UTC().Format(time.RFC3339Nano),
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("marshal cassette entry: %w", err)
	}
	line = append(line, '\n')
	if _, err := c.file.Write(line); err != nil {
		return fmt.Errorf("write cassette %q: %w", c.path, err)
	}
	c.seen[digest] = struct{}{}
	return nil
}

// LookupDecide looks up a recorded decide reply, returning a deep-copied Reply on hit.
func (c *Cassette) LookupDecide(digest string) (Reply, bool, error) {
	var out Reply
	ok, err := c.lookupEntry(digest, "decide", &out)
	return out, ok, err
}

// LookupRerank looks up a recorded rerank reply, returning a deep-copied RerankReply on hit.
func (c *Cassette) LookupRerank(digest string) (RerankReply, bool, error) {
	var out RerankReply
	ok, err := c.lookupEntry(digest, "rerank", &out)
	return out, ok, err
}

func (c *Cassette) lookupEntry(digest, op string, dst any) (bool, error) {
	if c == nil || c.mode != "replay" {
		return false, nil
	}
	c.mu.RLock()
	entry, ok := c.entries[digest]
	c.mu.RUnlock()
	if !ok {
		return false, nil
	}
	if entry.Op != op {
		return false, fmt.Errorf("vcr entry %s has op %q, expected %s", digest, entry.Op, op)
	}
	if err := json.Unmarshal(entry.Reply, dst); err != nil {
		return false, fmt.Errorf("decode vcr %s reply for %s: %w", op, digest, err)
	}
	return true, nil
}

// Close flushes and closes any open cassette file handle.
func (c *Cassette) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.file == nil {
		return nil
	}
	err := c.file.Close()
	c.file = nil
	return err
}

// replayBlockedTransport prevents any accidental outbound HTTP socket attempts in replay mode.
type replayBlockedTransport struct{}

func (replayBlockedTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("vcr replay mode forbids outbound network requests")
}
