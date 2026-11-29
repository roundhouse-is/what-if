package media

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	// ErrUploadEmpty indicates an empty upload request body.
	ErrUploadEmpty = errors.New("uploaded media body is empty")
	// ErrUploadTooLarge indicates an uploaded payload exceeding max_media_bytes.
	ErrUploadTooLarge = errors.New("uploaded media exceeds max_media_bytes")
	// ErrUploadUnsupportedType indicates an upload whose magic bytes do not match a supported media type.
	ErrUploadUnsupportedType = errors.New("uploaded media type is not recognized")
	// ErrUploadDisallowedModality indicates an upload whose sniffed modality is disabled by configuration.
	ErrUploadDisallowedModality = errors.New("uploaded media modality is disabled")
	// ErrUploadQuotaBytes indicates total buffered upload bytes reached media_upload_max_total_bytes.
	ErrUploadQuotaBytes = errors.New("upload store total byte quota reached")
	// ErrUploadQuotaCount indicates active uploaded files reached media_upload_max_count.
	ErrUploadQuotaCount = errors.New("upload store object count quota reached")
	// ErrUploadNotFound indicates the media:// handle is missing, expired, deleted, or owned by another caller.
	ErrUploadNotFound = errors.New("uploaded media handle not found")
)

type ownerContextKey struct{}

// WithOwner binds a caller identity string to ctx for ephemeral media:// access control.
func WithOwner(ctx context.Context, owner string) context.Context {
	return context.WithValue(ctx, ownerContextKey{}, owner)
}

// OwnerFromContext returns the caller identity attached by WithOwner, or empty string if unset.
func OwnerFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ownerContextKey{}).(string)
	return v
}

// UploadStoreConfig configures bounded ephemeral upload storage inside os.OpenRoot.
type UploadStoreConfig struct {
	Dir               string
	TTL               time.Duration
	MaxTotalBytes     int64
	MaxCount          int
	AllowedModalities []string
}

// UploadRecord describes a validated uploaded media artifact.
type UploadRecord struct {
	URI       string    `json:"uri"`
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	MIME      string    `json:"mime"`
	Bytes     int64     `json:"bytes"`
	SHA256    string    `json:"sha256"`
	ExpiresAt time.Time `json:"expires_at"`
}

type uploadEntry struct {
	rec     UploadRecord
	owner   string
	inUse   int
	deleted bool
}

// UploadStore stores ephemeral authenticated uploads inside a kernel-contained os.Root directory.
type UploadStore struct {
	dir               string
	ownedDir          bool
	root              *os.Root
	ttl               time.Duration
	maxTotalBytes     int64
	maxCount          int
	allowedModalities []string
	now               func() time.Time

	mu            sync.Mutex
	entries       map[string]*uploadEntry
	totalBytes    int64
	reservedBytes int64
	reservedCount int

	stopCh    chan struct{}
	doneCh    chan struct{}
	closeOnce sync.Once
}

// NewUploadStore opens or creates dir inside an os.Root boundary and starts its TTL reaper.
func NewUploadStore(cfg UploadStoreConfig) (*UploadStore, error) {
	dir := cfg.Dir
	ownedDir := false
	if dir == "" {
		tmp, err := os.MkdirTemp("", "what-if-uploads-*")
		if err != nil {
			return nil, fmt.Errorf("create media upload temp dir: %w", err)
		}
		dir = tmp
		ownedDir = true
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create media upload dir %q: %w", dir, err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		if ownedDir {
			_ = os.RemoveAll(dir)
		}
		return nil, fmt.Errorf("open media upload root %q: %w", dir, err)
	}

	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	maxTotal := cfg.MaxTotalBytes
	if maxTotal <= 0 {
		maxTotal = 256 << 20
	}
	maxCount := cfg.MaxCount
	if maxCount <= 0 {
		maxCount = 128
	}

	var allowed []string
	if cfg.AllowedModalities != nil {
		allowed = make([]string, len(cfg.AllowedModalities))
		copy(allowed, cfg.AllowedModalities)
	}

	s := &UploadStore{
		dir:               dir,
		ownedDir:          ownedDir,
		root:              root,
		ttl:               ttl,
		maxTotalBytes:     maxTotal,
		maxCount:          maxCount,
		allowedModalities: allowed,
		now:               time.Now,
		entries:           make(map[string]*uploadEntry),
		stopCh:            make(chan struct{}),
		doneCh:            make(chan struct{}),
	}

	interval := max(min(ttl/2, time.Minute), time.Second)
	go s.reapLoop(interval)
	return s, nil
}

func (s *UploadStore) reapLoop(interval time.Duration) {
	defer close(s.doneCh)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			s.EvictExpired()
		}
	}
}

// Put validates size and magic bytes, enforces quotas, and writes an owner-bound media:// artifact.
func (s *UploadStore) Put(ctx context.Context, owner string, r io.Reader, maxBytes int64) (UploadRecord, error) {
	if maxBytes <= 0 {
		maxBytes = 25 << 20
	}
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return UploadRecord{}, fmt.Errorf("read uploaded media: %w", err)
	}
	if len(data) == 0 {
		return UploadRecord{}, ErrUploadEmpty
	}
	if int64(len(data)) > maxBytes {
		return UploadRecord{}, ErrUploadTooLarge
	}

	kind, mime, ok := Sniff(data)
	if !ok {
		return UploadRecord{}, ErrUploadUnsupportedType
	}
	if s.allowedModalities != nil {
		if len(s.allowedModalities) == 0 {
			return UploadRecord{}, fmt.Errorf("%w: media_modalities is empty", ErrUploadDisallowedModality)
		}
		if !uploadModalityAllowed(s.allowedModalities, kind, mime) {
			return UploadRecord{}, fmt.Errorf("%w: %q (%s) is not in media_modalities (%s)", ErrUploadDisallowedModality, kind, mime, strings.Join(s.allowedModalities, ", "))
		}
	}

	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return UploadRecord{}, fmt.Errorf("generate media upload id: %w", err)
	}
	id := hex.EncodeToString(idBytes[:])
	sum := sha256.Sum256(data)
	size := int64(len(data))

	s.mu.Lock()
	toDelete := s.evictExpiredLocked(s.now())
	if len(s.entries)+s.reservedCount >= s.maxCount {
		s.mu.Unlock()
		s.removeFiles(toDelete)
		return UploadRecord{}, ErrUploadQuotaCount
	}
	if s.totalBytes+s.reservedBytes+size > s.maxTotalBytes {
		s.mu.Unlock()
		s.removeFiles(toDelete)
		return UploadRecord{}, ErrUploadQuotaBytes
	}
	s.reservedCount++
	s.reservedBytes += size
	s.mu.Unlock()

	s.removeFiles(toDelete)

	if err := s.writeInsideRoot(ctx, id, data); err != nil {
		s.mu.Lock()
		s.reservedCount--
		s.reservedBytes -= size
		s.mu.Unlock()
		return UploadRecord{}, err
	}

	rec := UploadRecord{
		URI:       "media://" + id,
		ID:        id,
		Kind:      kind,
		MIME:      mime,
		Bytes:     size,
		SHA256:    hex.EncodeToString(sum[:]),
		ExpiresAt: s.now().UTC().Add(s.ttl),
	}

	s.mu.Lock()
	s.reservedCount--
	s.reservedBytes -= size
	s.totalBytes += size
	s.entries[id] = &uploadEntry{
		rec:   rec,
		owner: owner,
	}
	s.mu.Unlock()

	return rec, nil
}

func uploadModalityAllowed(allowed []string, kind, mime string) bool {
	return slices.Contains(allowed, kind) ||
		(kind == "video" && isAudioContainerMIME(mime) && slices.Contains(allowed, "audio"))
}

func (s *UploadStore) writeInsideRoot(_ context.Context, id string, data []byte) error {
	f, err := s.root.OpenFile(id, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create media upload file: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = s.root.Remove(id)
		return fmt.Errorf("write media upload file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = s.root.Remove(id)
		return fmt.Errorf("close media upload file: %w", err)
	}
	return nil
}

// Load reads and optionally transcodes an owner-bound media:// artifact inside os.Root.
func (s *UploadStore) Load(ctx context.Context, id, owner, declaredKind string, maxBytes int64, transcoder AudioTranscoder) (Part, error) {
	if !isValidUploadID(id) {
		return Part{}, ErrUploadNotFound
	}
	if maxBytes <= 0 {
		maxBytes = 25 << 20
	}

	s.mu.Lock()
	toDelete := s.evictExpiredLocked(s.now())
	entry := s.entries[id]
	if entry == nil || entry.deleted || subtle.ConstantTimeCompare([]byte(entry.owner), []byte(owner)) != 1 {
		s.mu.Unlock()
		s.removeFiles(toDelete)
		return Part{}, ErrUploadNotFound
	}
	kind, err := validateKindAndMIME(entry.rec.URI, declaredKind, entry.rec.Kind, entry.rec.MIME)
	if err != nil {
		s.mu.Unlock()
		s.removeFiles(toDelete)
		return Part{}, err
	}
	if err := validateAllowedModality(s.allowedModalities, kind); err != nil {
		s.mu.Unlock()
		s.removeFiles(toDelete)
		return Part{}, err
	}
	mime := entry.rec.MIME
	uri := entry.rec.URI
	entry.inUse++
	s.mu.Unlock()

	s.removeFiles(toDelete)

	defer func() {
		s.mu.Lock()
		entry.inUse--
		shouldRemove := entry.deleted && entry.inUse == 0
		s.mu.Unlock()
		if shouldRemove {
			_ = s.root.Remove(id)
		}
	}()

	if needsWAVTranscode(kind, mime) {
		if transcoder == nil {
			return Part{}, fmt.Errorf("audio transcoding is unavailable for %s (%s); provide a .wav file", uri, mime)
		}
		wavBytes, err := transcoder.ToWAV(ctx, filepath.Join(s.dir, id), maxBytes)
		if err != nil {
			return Part{}, err
		}
		return Part{
			Kind:       "audio",
			MIME:       "audio/wav",
			Data:       wavBytes,
			SourcePath: uri,
			Transcoded: true,
		}, nil
	}

	f, err := s.root.Open(id)
	if err != nil {
		return Part{}, ErrUploadNotFound
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return Part{}, fmt.Errorf("read uploaded media %s: %w", uri, err)
	}
	if int64(len(data)) > maxBytes {
		return Part{}, ErrUploadTooLarge
	}

	return Part{
		Kind:       kind,
		MIME:       mime,
		Data:       data,
		SourcePath: uri,
	}, nil
}

// Delete revokes an owner-bound media:// artifact and frees its quota immediately.
func (s *UploadStore) Delete(id, owner string) error {
	if !isValidUploadID(id) {
		return ErrUploadNotFound
	}

	s.mu.Lock()
	toDelete := s.evictExpiredLocked(s.now())
	entry := s.entries[id]
	if entry == nil || entry.deleted || subtle.ConstantTimeCompare([]byte(entry.owner), []byte(owner)) != 1 {
		s.mu.Unlock()
		s.removeFiles(toDelete)
		return ErrUploadNotFound
	}
	delete(s.entries, id)
	s.totalBytes -= entry.rec.Bytes
	entry.deleted = true
	if entry.inUse == 0 {
		toDelete = append(toDelete, id)
	}
	s.mu.Unlock()

	s.removeFiles(toDelete)
	return nil
}

// EvictExpired removes all expired entries whose TTL has elapsed.
func (s *UploadStore) EvictExpired() {
	s.mu.Lock()
	toDelete := s.evictExpiredLocked(s.now())
	s.mu.Unlock()
	s.removeFiles(toDelete)
}

func (s *UploadStore) evictExpiredLocked(now time.Time) []string {
	var toDelete []string
	for id, entry := range s.entries {
		if !now.Before(entry.rec.ExpiresAt) {
			delete(s.entries, id)
			s.totalBytes -= entry.rec.Bytes
			entry.deleted = true
			if entry.inUse == 0 {
				toDelete = append(toDelete, id)
			}
		}
	}
	return toDelete
}

func (s *UploadStore) removeFiles(ids []string) {
	for _, id := range ids {
		_ = s.root.Remove(id)
	}
}

// Close stops background expiration cleanup, deletes stored artifacts, and closes os.Root.
func (s *UploadStore) Close() error {
	var closeErr error
	s.closeOnce.Do(func() {
		close(s.stopCh)
		<-s.doneCh

		s.mu.Lock()
		ids := make([]string, 0, len(s.entries))
		for id, entry := range s.entries {
			entry.deleted = true
			ids = append(ids, id)
		}
		clear(s.entries)
		s.totalBytes = 0
		s.mu.Unlock()

		s.removeFiles(ids)
		closeErr = s.root.Close()
		if s.ownedDir {
			if err := os.RemoveAll(s.dir); err != nil && closeErr == nil {
				closeErr = err
			}
		}
	})
	return closeErr
}

func isValidUploadID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for i := 0; i < len(id); i++ {
		b := id[i]
		if (b < '0' || b > '9') && (b < 'a' || b > 'f') {
			return false
		}
	}
	return true
}
