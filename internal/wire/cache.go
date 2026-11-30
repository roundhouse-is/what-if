package wire

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type cacheEntry struct {
	V         int             `json:"v"`
	Digest    string          `json:"digest"`
	Op        string          `json:"op"`
	ExpiresAt time.Time       `json:"expires_at"`
	Reply     json.RawMessage `json:"reply"`
}

// DiskCache is an opt-in content-addressed local response cache confined by os.Root.
type DiskCache struct {
	dir      string
	root     *os.Root
	ttl      time.Duration
	maxBytes int64
	now      func() time.Time
	mu       sync.Mutex
}

// DefaultCacheDir returns the default platform-specific cache directory for what-if.
func DefaultCacheDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(base) == "" {
		return "", fmt.Errorf("resolve user cache directory: %w", err)
	}
	return filepath.Join(base, "what-if", "cache"), nil
}

// NewDiskCache opens dir (or DefaultCacheDir when empty) inside an os.Root boundary.
func NewDiskCache(dir string, ttl time.Duration, maxBytes int64) (*DiskCache, error) {
	targetDir := strings.TrimSpace(dir)
	if targetDir == "" {
		resolved, err := DefaultCacheDir()
		if err != nil {
			return nil, err
		}
		targetDir = resolved
	}
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return nil, fmt.Errorf("create wire cache dir %q: %w", targetDir, err)
	}
	root, err := os.OpenRoot(targetDir)
	if err != nil {
		return nil, fmt.Errorf("open wire cache root %q: %w", targetDir, err)
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	if maxBytes <= 0 {
		maxBytes = 256 << 20
	}
	return &DiskCache{
		dir:      targetDir,
		root:     root,
		ttl:      ttl,
		maxBytes: maxBytes,
		now:      time.Now,
	}, nil
}

// GetDecide returns a valid, non-expired cached Reply with Meta.CacheHit marked true.
func (c *DiskCache) GetDecide(digest string) (Reply, bool) {
	var out Reply
	if !c.getEntry("decide", digest, &out) {
		return Reply{}, false
	}
	out.Meta.CacheHit = true
	return out, true
}

// GetRerank returns a valid, non-expired cached RerankReply with Meta.CacheHit marked true.
func (c *DiskCache) GetRerank(digest string) (RerankReply, bool) {
	var out RerankReply
	if !c.getEntry("rerank", digest, &out) {
		return RerankReply{}, false
	}
	out.Meta.CacheHit = true
	return out, true
}

func (c *DiskCache) getEntry(op, digest string, dst any) bool {
	if c == nil {
		return false
	}
	name, ok := cacheFileName(digest)
	if !ok {
		return false
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.root == nil {
		return false
	}

	f, err := c.root.Open(name)
	if err != nil {
		return false
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, maxResponseBytes+1))
	_ = f.Close()
	if readErr != nil || int64(len(raw)) > maxResponseBytes {
		return false
	}

	var entry cacheEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		_ = c.root.Remove(name)
		return false
	}
	if entry.V != 1 || entry.Digest != digest || entry.Op != op || len(entry.Reply) == 0 {
		return false
	}
	if !c.now().Before(entry.ExpiresAt) {
		_ = c.root.Remove(name)
		return false
	}
	if err := json.Unmarshal(entry.Reply, dst); err != nil {
		_ = c.root.Remove(name)
		return false
	}
	return true
}

// PutDecide stores a calibrated decide response under digest atomically.
func (c *DiskCache) PutDecide(digest string, reply Reply) error {
	if !reply.Meta.Calibrated {
		return nil
	}
	return c.putEntry("decide", digest, sanitizeReplyForStorage(reply))
}

// PutRerank stores a calibrated rerank response under digest atomically.
func (c *DiskCache) PutRerank(digest string, reply RerankReply) error {
	if !reply.Meta.Calibrated {
		return nil
	}
	return c.putEntry("rerank", digest, sanitizeRerankForStorage(reply))
}

func (c *DiskCache) putEntry(op, digest string, reply any) error {
	if c == nil {
		return nil
	}
	finalName, ok := cacheFileName(digest)
	if !ok {
		return fmt.Errorf("invalid cache digest %q", digest)
	}

	replyRaw, err := json.Marshal(reply)
	if err != nil {
		return fmt.Errorf("marshal %s cache payload: %w", op, err)
	}

	now := c.now().UTC()
	entry := cacheEntry{
		V:         1,
		Digest:    digest,
		Op:        op,
		ExpiresAt: now.Add(c.ttl),
		Reply:     replyRaw,
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("marshal cache entry: %w", err)
	}
	if int64(len(data)) > c.maxBytes {
		return nil
	}

	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return fmt.Errorf("generate cache temp nonce: %w", err)
	}
	tmpName := fmt.Sprintf(".%s.%s.tmp", strings.TrimSuffix(finalName, ".json"), hex.EncodeToString(nonce[:]))

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.root == nil {
		return errors.New("disk cache is closed")
	}

	f, err := c.root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create temp cache file: %w", err)
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = c.root.Remove(tmpName)
		if writeErr != nil {
			return writeErr
		}
		return closeErr
	}

	if err := c.root.Rename(tmpName, finalName); err != nil {
		_ = c.root.Remove(tmpName)
		return fmt.Errorf("commit cache entry %q: %w", finalName, err)
	}
	_ = c.root.Chtimes(finalName, now, now)

	c.evictLocked(finalName, now)
	return nil
}

type cachedFileMeta struct {
	name    string
	size    int64
	modTime time.Time
}

func (c *DiskCache) evictLocked(keepName string, now time.Time) {
	if c.maxBytes <= 0 || c.root == nil {
		return
	}
	dirEntries, err := fs.ReadDir(c.root.FS(), ".")
	if err != nil {
		return
	}

	var files []cachedFileMeta
	var total int64
	for _, de := range dirEntries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".json") {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		name := de.Name()
		size := info.Size()
		if name != keepName && c.isExpiredFileLocked(name, now) {
			_ = c.root.Remove(name)
			continue
		}
		total += size
		files = append(files, cachedFileMeta{
			name:    name,
			size:    size,
			modTime: info.ModTime(),
		})
	}
	if total <= c.maxBytes {
		return
	}

	sort.Slice(files, func(i, j int) bool {
		if files[i].modTime.Equal(files[j].modTime) {
			return files[i].name < files[j].name
		}
		return files[i].modTime.Before(files[j].modTime)
	})
	for _, f := range files {
		if total <= c.maxBytes {
			break
		}
		if f.name == keepName {
			continue
		}
		if err := c.root.Remove(f.name); err == nil {
			total -= f.size
		}
	}
}

func (c *DiskCache) isExpiredFileLocked(name string, now time.Time) bool {
	f, err := c.root.Open(name)
	if err != nil {
		return false
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, maxResponseBytes+1))
	_ = f.Close()
	if readErr != nil || int64(len(raw)) > maxResponseBytes {
		return false
	}
	var entry cacheEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return true
	}
	return !now.Before(entry.ExpiresAt)
}

// Close closes the underlying os.Root directory handle.
func (c *DiskCache) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.root == nil {
		return nil
	}
	err := c.root.Close()
	c.root = nil
	return err
}

func cacheFileName(digest string) (string, bool) {
	hexPart, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(hexPart) != 64 {
		return "", false
	}
	for i := 0; i < len(hexPart); i++ {
		b := hexPart[i]
		if (b < '0' || b > '9') && (b < 'a' || b > 'f') {
			return "", false
		}
	}
	return hexPart + ".json", true
}
