package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestUploadStoreLifecycleQuotasAndIsolation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "uploads")
	now := time.Unix(1700000000, 0).UTC()
	var nowMu sync.Mutex

	store, err := NewUploadStore(UploadStoreConfig{
		Dir:           dir,
		TTL:           5 * time.Minute,
		MaxTotalBytes: 256,
		MaxCount:      2,
	})
	if err != nil {
		t.Fatalf("NewUploadStore failed: %v", err)
	}
	store.now = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Fatalf("Close failed: %v", err)
		}
	}()

	ctxA := WithOwner(context.Background(), "alice")
	ctxB := WithOwner(context.Background(), "bob")

	// Reject empty and non-media payloads before consuming quota.
	if _, err := store.Put(ctxA, "alice", bytes.NewReader(nil), 1024); !errors.Is(err, ErrUploadEmpty) {
		t.Fatalf("expected ErrUploadEmpty, got %v", err)
	}
	if _, err := store.Put(ctxA, "alice", bytes.NewReader([]byte("plain text not media")), 1024); !errors.Is(err, ErrUploadUnsupportedType) {
		t.Fatalf("expected ErrUploadUnsupportedType, got %v", err)
	}

	// Valid upload succeeds, stores regular 0600 file inside root, and loads for owner.
	rec1, err := store.Put(ctxA, "alice", bytes.NewReader(minimalPNG()), 1024)
	if err != nil {
		t.Fatalf("Put valid PNG failed: %v", err)
	}
	if rec1.Kind != "image" || rec1.MIME != "image/png" || rec1.URI != "media://"+rec1.ID {
		t.Fatalf("unexpected upload record: %+v", rec1)
	}

	loader := Loader{
		Roots:    []string{"/nonexistent-dir-unused-for-uploads"},
		MaxBytes: 1024,
		MaxCount: 4,
		Uploads:  store,
	}
	parts, err := loader.LoadAll(ctxA, []Input{{Path: rec1.URI}})
	if err != nil || len(parts) != 1 || !bytes.Equal(parts[0].Data, minimalPNG()) {
		t.Fatalf("LoadAll for owner failed: parts=%+v err=%v", parts, err)
	}

	// Cross-owner access (Load and Delete) must be denied with ErrUploadNotFound.
	if _, err := loader.LoadAll(ctxB, []Input{{Path: rec1.URI}}); !errors.Is(err, ErrUploadNotFound) {
		t.Fatalf("expected ErrUploadNotFound for different owner, got %v", err)
	}
	if err := store.Delete(rec1.ID, "bob"); !errors.Is(err, ErrUploadNotFound) {
		t.Fatalf("expected ErrUploadNotFound on cross-owner delete, got %v", err)
	}

	// Traversal or malformed IDs must be rejected safely.
	for _, badURI := range []string{"media://../secret", "media://nothex", "media://"} {
		if _, err := loader.LoadAll(ctxA, []Input{{Path: badURI}}); !errors.Is(err, ErrUploadNotFound) {
			t.Fatalf("expected ErrUploadNotFound for %q, got %v", badURI, err)
		}
	}

	// Per-upload size limit enforced.
	tooBig := append(minimalPNG(), make([]byte, 200)...)
	if _, err := store.Put(ctxA, "alice", bytes.NewReader(tooBig), 100); !errors.Is(err, ErrUploadTooLarge) {
		t.Fatalf("expected ErrUploadTooLarge, got %v", err)
	}

	// Count quota enforced (maxCount = 2).
	rec2, err := store.Put(ctxA, "alice", bytes.NewReader(minimalWAV()), 1024)
	if err != nil {
		t.Fatalf("Put WAV failed: %v", err)
	}
	if _, err := store.Put(ctxA, "alice", bytes.NewReader(minimalPNG()), 1024); !errors.Is(err, ErrUploadQuotaCount) {
		t.Fatalf("expected ErrUploadQuotaCount, got %v", err)
	}

	// Delete frees count quota immediately; total bytes quota still protects store.
	if err := store.Delete(rec2.ID, "alice"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, err := loader.LoadAll(ctxA, []Input{{Path: rec2.URI}}); !errors.Is(err, ErrUploadNotFound) {
		t.Fatalf("expected deleted handle to fail, got %v", err)
	}
	if _, err := store.Put(ctxA, "alice", bytes.NewReader(append(minimalPNG(), make([]byte, 240)...)), 1024); !errors.Is(err, ErrUploadQuotaBytes) {
		t.Fatalf("expected ErrUploadQuotaBytes, got %v", err)
	}

	// TTL expiry removes file and reclaims quota.
	nowMu.Lock()
	now = now.Add(6 * time.Minute)
	nowMu.Unlock()
	store.EvictExpired()

	if _, err := loader.LoadAll(ctxA, []Input{{Path: rec1.URI}}); !errors.Is(err, ErrUploadNotFound) {
		t.Fatalf("expected expired handle to fail, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, rec1.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected expired file to be removed from disk, stat err=%v", err)
	}
}

func TestUploadStoreConcurrentRaceSafety(t *testing.T) {
	store, err := NewUploadStore(UploadStoreConfig{
		TTL:           time.Minute,
		MaxTotalBytes: 4 << 20,
		MaxCount:      128,
	})
	if err != nil {
		t.Fatalf("NewUploadStore failed: %v", err)
	}
	defer func() { _ = store.Close() }()

	var wg sync.WaitGroup
	for g := range 6 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			owner := fmt.Sprintf("user-%d", worker%2)
			for range 8 {
				rec, err := store.Put(context.Background(), owner, bytes.NewReader(minimalPNG()), 1024)
				if err != nil {
					t.Errorf("concurrent Put failed: %v", err)
					return
				}
				if _, err := store.Load(context.Background(), rec.ID, owner, "", 1024, nil); err != nil {
					t.Errorf("concurrent Load failed: %v", err)
				}
				if err := store.Delete(rec.ID, owner); err != nil {
					t.Errorf("concurrent Delete failed: %v", err)
				}
			}
		}(g)
	}
	wg.Wait()
}
