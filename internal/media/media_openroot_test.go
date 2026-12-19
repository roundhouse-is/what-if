package media

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type recordingTranscoder struct {
	gotPath  string
	gotBytes []byte
	wav      []byte
	err      error
}

func (r *recordingTranscoder) ToWAV(_ context.Context, absPath string, _ int64) ([]byte, error) {
	r.gotPath = absPath
	data, err := os.ReadFile(absPath)
	if err != nil {
		return nil, err
	}
	r.gotBytes = data
	if r.err != nil {
		return nil, r.err
	}
	return r.wav, nil
}

func paddedPNG(totalLen int) []byte {
	base := minimalPNG()
	if totalLen <= len(base) {
		return base
	}
	out := make([]byte, totalLen)
	copy(out, base)
	return out
}

func TestLoaderOpenRootLocalPathsAndSymlinks(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	root2 := filepath.Join(parent, "root2")
	outside := filepath.Join(parent, "outside")
	sub := filepath.Join(root, "nested", "deep")
	for _, d := range []string{sub, root2, outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	okBytes := paddedPNG(64)
	subBytes := paddedPNG(80)
	root2Bytes := paddedPNG(96)
	secretBytes := paddedPNG(48)

	okPath := filepath.Join(root, "ok.png")
	subPath := filepath.Join(sub, "pic.png")
	root2Path := filepath.Join(root2, "only-in-root2.png")
	outsideSecret := filepath.Join(outside, "secret.png")

	for p, b := range map[string][]byte{
		okPath:        okBytes,
		subPath:       subBytes,
		root2Path:     root2Bytes,
		outsideSecret: secretBytes,
	} {
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	loader := Loader{
		Roots:    []string{root, root2},
		MaxBytes: 1 << 20,
		MaxCount: 8,
	}

	t.Run("relative_and_nested_and_abs_and_file_uri", func(t *testing.T) {
		cases := []struct {
			name string
			path string
			want []byte
		}{
			{name: "root_relative", path: "ok.png", want: okBytes},
			{name: "nested_subdir", path: filepath.Join("nested", "deep", "pic.png"), want: subBytes},
			{name: "second_root_fallback", path: "only-in-root2.png", want: root2Bytes},
			{name: "absolute_inside_root", path: okPath, want: okBytes},
			{name: "file_uri_inside_root", path: localFileURI(subPath), want: subBytes},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				parts, err := loader.LoadAll(context.Background(), []Input{{Path: tc.path}})
				if err != nil {
					t.Fatalf("LoadAll(%q) failed: %v", tc.path, err)
				}
				if len(parts) != 1 || !bytes.Equal(parts[0].Data, tc.want) {
					t.Fatalf("LoadAll(%q) returned unexpected data len=%d want=%d", tc.path, len(parts[0].Data), len(tc.want))
				}
			})
		}
	})

	t.Run("cwd_relative_inside_root", func(t *testing.T) {
		t.Chdir(sub)
		parts, err := loader.LoadAll(context.Background(), []Input{
			{Path: "pic.png"},
			{Path: filepath.Join("..", "..", "ok.png")},
		})
		if err != nil {
			t.Fatalf("CWD-relative LoadAll failed: %v", err)
		}
		if len(parts) != 2 || !bytes.Equal(parts[0].Data, subBytes) || !bytes.Equal(parts[1].Data, okBytes) {
			t.Fatalf("unexpected CWD-relative payloads")
		}
		// Escaping root from nested CWD must still fail.
		if _, err := loader.LoadAll(context.Background(), []Input{{Path: filepath.Join("..", "..", "..", "outside", "secret.png")}}); err == nil {
			t.Fatal("expected CWD traversal outside root to be rejected")
		}
	})

	t.Run("cwd_relative_to_subdir_root", func(t *testing.T) {
		t.Chdir(parent)
		subRootLoader := Loader{
			Roots:    []string{root},
			MaxBytes: 1 << 20,
			MaxCount: 8,
		}
		for _, p := range []string{
			filepath.Join("root", "ok.png"),
			"." + string(os.PathSeparator) + filepath.Join("root", "ok.png"),
		} {
			parts, err := subRootLoader.LoadAll(context.Background(), []Input{{Path: p}})
			if err != nil {
				t.Fatalf("LoadAll(%q) from parent CWD failed: %v", p, err)
			}
			if len(parts) != 1 || !bytes.Equal(parts[0].Data, okBytes) {
				t.Fatalf("LoadAll(%q) returned unexpected data", p)
			}
		}
		// Outside sibling directory remains rejected from parent CWD.
		if _, err := subRootLoader.LoadAll(context.Background(), []Input{{Path: filepath.Join("outside", "secret.png")}}); err == nil {
			t.Fatal("expected outside sibling path to be rejected")
		}
	})

	t.Run("directory_and_empty_file_rejected", func(t *testing.T) {
		emptyPath := filepath.Join(root, "empty.png")
		if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "shadow.png"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root2, "shadow.png"), root2Bytes, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loader.LoadAll(context.Background(), []Input{{Path: "nested"}}); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("expected non-regular file error for directory, got %v", err)
		}
		if _, err := loader.LoadAll(context.Background(), []Input{{Path: "empty.png"}}); err == nil || !strings.Contains(err.Error(), "empty") {
			t.Fatalf("expected empty file error for 0-byte file, got %v", err)
		}
		parts, err := loader.LoadAll(context.Background(), []Input{{Path: "shadow.png"}})
		if err != nil || len(parts) != 1 || !bytes.Equal(parts[0].Data, root2Bytes) {
			t.Fatalf("expected pre-open Stat to skip directory in root1 and load regular file from root2, got parts=%+v err=%v", parts, err)
		}
	})

	t.Run("traversal_and_outside_abs_rejected", func(t *testing.T) {
		for _, bad := range []string{
			"../outside/secret.png",
			filepath.Join("nested", "..", "..", "outside", "secret.png"),
			outsideSecret,
			localFileURI(outsideSecret),
			".",
		} {
			if _, err := loader.LoadAll(context.Background(), []Input{{Path: bad}}); err == nil {
				t.Fatalf("expected path %q to be rejected", bad)
			}
		}
	})

	t.Run("symlinks_confined_by_os_root", func(t *testing.T) {
		aliasLink := filepath.Join(root, "alias.png")
		if err := os.Symlink("ok.png", aliasLink); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("skipping symlink tests on Windows without privileges: %v", err)
			}
			t.Fatal(err)
		}
		upLink := filepath.Join(root, "nested", "up.png")
		if err := os.Symlink(filepath.Join("..", "ok.png"), upLink); err != nil {
			t.Fatal(err)
		}
		absEscape := filepath.Join(root, "abs_escape.png")
		if err := os.Symlink(outsideSecret, absEscape); err != nil {
			t.Fatal(err)
		}
		relEscape := filepath.Join(root, "nested", "rel_escape.png")
		if err := os.Symlink(filepath.Join("..", "..", "outside", "secret.png"), relEscape); err != nil {
			t.Fatal(err)
		}

		// Relative intra-root symlinks succeed.
		for _, good := range []string{"alias.png", filepath.Join("nested", "up.png")} {
			parts, err := loader.LoadAll(context.Background(), []Input{{Path: good}})
			if err != nil {
				t.Fatalf("intra-root symlink %q failed: %v", good, err)
			}
			if len(parts) != 1 || !bytes.Equal(parts[0].Data, okBytes) {
				t.Fatalf("intra-root symlink %q returned unexpected bytes", good)
			}
		}

		// Escaping symlinks (absolute or relative) are rejected by os.Root.
		for _, bad := range []string{
			"abs_escape.png",
			filepath.Join("nested", "rel_escape.png"),
			absEscape,
			relEscape,
		} {
			if _, err := loader.LoadAll(context.Background(), []Input{{Path: bad}}); err == nil {
				t.Fatalf("expected escaping symlink %q to be rejected", bad)
			}
		}
	})
}

func TestLoaderOpenRootAudioTranscodeStagesTempFile(t *testing.T) {
	root := t.TempDir()
	mp3Data := []byte("ID3\x03\x00\x00\x00\x00\x00\x00staged-mp3-payload-bytes")
	mp3Path := filepath.Join(root, "note.mp3")
	if err := os.WriteFile(mp3Path, mp3Data, 0o600); err != nil {
		t.Fatal(err)
	}

	rt := &recordingTranscoder{wav: minimalWAV()}
	loader := Loader{
		Roots:         []string{root},
		MaxBytes:      1024,
		MaxTotalBytes: 4096,
		MaxCount:      4,
		Transcoder:    rt,
	}

	parts, err := loader.LoadAll(context.Background(), []Input{{Path: "note.mp3"}})
	if err != nil {
		t.Fatalf("LoadAll audio transcode failed: %v", err)
	}
	if len(parts) != 1 || !parts[0].Transcoded || parts[0].MIME != "audio/wav" {
		t.Fatalf("unexpected transcoded part: %+v", parts)
	}
	if rt.gotPath == "" {
		t.Fatal("expected transcoder to be invoked")
	}
	if rt.gotPath == mp3Path {
		t.Fatalf("transcoder received original workspace path %q; expected staged temp file", rt.gotPath)
	}
	if !strings.Contains(filepath.Base(rt.gotPath), "what-if-local-") {
		t.Fatalf("expected staged temp filename prefix what-if-local-, got %q", rt.gotPath)
	}
	if !bytes.Equal(rt.gotBytes, mp3Data) {
		t.Fatalf("staged temp file bytes mismatch: got %q want %q", rt.gotBytes, mp3Data)
	}
	if _, err := os.Stat(rt.gotPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected staged temp file %q to be removed after LoadAll, stat err=%v", rt.gotPath, err)
	}
}

func TestLoaderTotalMediaBytesBudget(t *testing.T) {
	root := t.TempDir()
	imgData := paddedPNG(600)
	for _, name := range []string{"a.png", "b.png", "c.png"} {
		if err := os.WriteFile(filepath.Join(root, name), imgData, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bigData := paddedPNG(1200)
	if err := os.WriteFile(filepath.Join(root, "big.png"), bigData, 0o600); err != nil {
		t.Fatal(err)
	}
	mp3Data := []byte("ID3\x03\x00\x00\x00\x00\x00\x00small-mp3")
	if err := os.WriteFile(filepath.Join(root, "clip.mp3"), mp3Data, 0o600); err != nil {
		t.Fatal(err)
	}

	wavBig := append(minimalWAV(), make([]byte, 956)...) // 1000 bytes total
	rt := &recordingTranscoder{wav: wavBig}
	loader := Loader{
		Roots:         []string{root},
		MaxBytes:      1024,
		MaxTotalBytes: 1500,
		MaxCount:      8,
		Transcoder:    rt,
	}

	// Two 600-byte parts (1200 <= 1500) succeed.
	parts, err := loader.LoadAll(context.Background(), []Input{{Path: "a.png"}, {Path: "b.png"}})
	if err != nil {
		t.Fatalf("2 inputs within total budget failed: %v", err)
	}
	if len(parts) != 2 {
		t.Fatalf("got %d parts, want 2", len(parts))
	}

	// Three 600-byte parts (1800 > 1500) fail with max_total_media_bytes.
	if _, err := loader.LoadAll(context.Background(), []Input{
		{Path: "a.png"},
		{Path: "b.png"},
		{Path: "c.png"},
	}); err == nil || !strings.Contains(err.Error(), "max_total_media_bytes") {
		t.Fatalf("expected max_total_media_bytes error for 3 inputs, got %v", err)
	}

	// Single file exceeding MaxBytes keeps max_media_bytes wording.
	if _, err := loader.LoadAll(context.Background(), []Input{{Path: "big.png"}}); err == nil || !strings.Contains(err.Error(), "max_media_bytes") {
		t.Fatalf("expected max_media_bytes error for oversized single file, got %v", err)
	}

	// Transcoded WAV output pushing cumulative bytes past MaxTotalBytes fails with max_total_media_bytes.
	if _, err := loader.LoadAll(context.Background(), []Input{
		{Path: "a.png"},
		{Path: "clip.mp3"},
	}); err == nil || !strings.Contains(err.Error(), "max_total_media_bytes") {
		t.Fatalf("expected max_total_media_bytes error for transcoded WAV overflow, got %v", err)
	}

	// Non-local transport (media:// uploads) also enforces MaxTotalBytes across parts.
	store, err := NewUploadStore(UploadStoreConfig{
		TTL:           time.Minute,
		MaxTotalBytes: 1 << 20,
		MaxCount:      16,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	ctx := WithOwner(context.Background(), "tester")
	var uris []Input
	for range 3 {
		rec, err := store.Put(ctx, "tester", bytes.NewReader(imgData), 1024)
		if err != nil {
			t.Fatal(err)
		}
		uris = append(uris, Input{Path: rec.URI})
	}
	uploadLoader := Loader{
		DisableLocal:  true,
		MaxBytes:      1024,
		MaxTotalBytes: 1500,
		MaxCount:      8,
		Uploads:       store,
	}
	if _, err := uploadLoader.LoadAll(ctx, uris[:2]); err != nil {
		t.Fatalf("2 uploaded parts within total budget failed: %v", err)
	}
	if _, err := uploadLoader.LoadAll(ctx, uris); err == nil || !strings.Contains(err.Error(), "max_total_media_bytes") {
		t.Fatalf("expected max_total_media_bytes error for 3 uploaded parts, got %v", err)
	}
}
