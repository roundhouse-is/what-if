package media

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeTranscoder struct {
	called bool
	wav    []byte
	err    error
}

func (f *fakeTranscoder) ToWAV(_ context.Context, _ string, _ int64) ([]byte, error) {
	f.called = true
	if f.err != nil {
		return nil, f.err
	}
	return f.wav, nil
}

func minimalWAV() []byte {
	return []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x80>\x00\x00\x00}\x00\x00\x02\x00\x10\x00data\x00\x00\x00\x00")
}

func minimalPNG() []byte {
	return []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13}
}

func TestInputUnmarshalRejectsBadForms(t *testing.T) {
	var in Input
	if err := json.Unmarshal([]byte(`"clip.wav"`), &in); err != nil || in.Path != "clip.wav" {
		t.Fatalf("string unmarshal failed: %+v, %v", in, err)
	}
	if err := json.Unmarshal([]byte(`{"path":"img.png","kind":"image"}`), &in); err != nil || in.Kind != "image" {
		t.Fatalf("object unmarshal failed: %+v, %v", in, err)
	}
	if err := json.Unmarshal([]byte(`{"path":"x","extra":1}`), &in); err == nil {
		t.Fatal("expected unknown field error")
	}
	if err := json.Unmarshal([]byte(`""`), &in); err == nil {
		t.Fatal("expected empty string error")
	}
}

func TestLoaderContainmentAndSpoofing(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	secretFile := filepath.Join(outside, "secret.png")
	if err := os.WriteFile(secretFile, minimalPNG(), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(root, "escape.png")
	if err := os.Symlink(secretFile, linkPath); err != nil {
		t.Fatal(err)
	}

	spoofedWav := filepath.Join(root, "spoofed.wav")
	if err := os.WriteFile(spoofedWav, minimalPNG(), 0o600); err != nil {
		t.Fatal(err)
	}

	validPNG := filepath.Join(root, "ok.png")
	if err := os.WriteFile(validPNG, minimalPNG(), 0o600); err != nil {
		t.Fatal(err)
	}

	loader := Loader{Roots: []string{root}, MaxBytes: 1 << 20, MaxCount: 4}

	// Symlink escaping media_roots must fail.
	if _, err := loader.LoadAll(context.Background(), []Input{{Path: "escape.png"}}); err == nil {
		t.Fatal("expected symlink escape to be rejected")
	}
	// Traversal outside root must fail.
	if _, err := loader.LoadAll(context.Background(), []Input{{Path: "../secret.png"}}); err == nil {
		t.Fatal("expected traversal to be rejected")
	}
	// Data URLs and remote URLs must fail.
	if _, err := loader.LoadAll(context.Background(), []Input{{Path: "data:image/png;base64,AAAA"}}); err == nil {
		t.Fatal("expected data URL rejection")
	}
	// Spoofed extension with conflicting kind must fail.
	if _, err := loader.LoadAll(context.Background(), []Input{{Path: "spoofed.wav", Kind: "audio"}}); err == nil {
		t.Fatal("expected extension-spoofed audio mismatch rejection")
	}
	// Spoofed extension without explicit kind still sniffs actual PNG signature.
	parts, err := loader.LoadAll(context.Background(), []Input{{Path: "spoofed.wav"}})
	if err != nil || parts[0].MIME != "image/png" || parts[0].Kind != "image" {
		t.Fatalf("expected sniffed image/png, got %+v, %v", parts, err)
	}
	// file:// URI inside root succeeds.
	parts, err = loader.LoadAll(context.Background(), []Input{{Path: "file://" + validPNG}})
	if err != nil || len(parts) != 1 || !strings.HasPrefix(parts[0].DataURL(), "data:image/png;base64,") {
		t.Fatalf("expected valid PNG part, got %+v, %v", parts, err)
	}
	if strings.Contains(parts[0].Summary(), "iVBOR") {
		t.Fatal("Summary() must not expose base64 bytes")
	}
}

func TestLoaderSizeAndTranscode(t *testing.T) {
	root := t.TempDir()
	mp3Path := filepath.Join(root, "note.mp3")
	if err := os.WriteFile(mp3Path, []byte("ID3\x03\x00\x00\x00\x00\x00\x00fake-mp3-body"), 0o600); err != nil {
		t.Fatal(err)
	}

	ft := &fakeTranscoder{wav: minimalWAV()}
	loader := Loader{Roots: []string{root}, MaxBytes: 1024, MaxCount: 4, Transcoder: ft}
	parts, err := loader.LoadAll(context.Background(), []Input{{Path: "note.mp3"}})
	if err != nil {
		t.Fatalf("transcode load failed: %v", err)
	}
	if !ft.called || !parts[0].Transcoded || parts[0].MIME != "audio/wav" {
		t.Fatalf("expected transcoded WAV part, got %+v (called=%v)", parts[0], ft.called)
	}

	// Missing ffmpeg binary yields actionable error.
	realMissing := FFmpegTranscoder{Binary: "nonexistent-ffmpeg-binary-xyz"}
	loaderMissing := Loader{Roots: []string{root}, MaxBytes: 1024, Transcoder: realMissing}
	if _, err := loaderMissing.LoadAll(context.Background(), []Input{{Path: "note.mp3"}}); err == nil || !strings.Contains(err.Error(), "ffmpeg") {
		t.Fatalf("expected actionable missing ffmpeg error, got %v", err)
	}

	// Oversized regular file fails before reading all bytes.
	big := filepath.Join(root, "big.png")
	buf := append(minimalPNG(), make([]byte, 2000)...)
	if err := os.WriteFile(big, buf, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loader.LoadAll(context.Background(), []Input{{Path: "big.png"}}); err == nil {
		t.Fatal("expected oversized media error")
	}

	// Raw MPEG-1 Layer III frame header sniffs as audio/mpeg, while UTF-16 LE BOM is rejected.
	if kind, mime, ok := Sniff([]byte{0xFF, 0xFB, 0x90, 0x00}); !ok || kind != "audio" || mime != "audio/mpeg" {
		t.Fatalf("expected raw MP3 frame to sniff as audio/mpeg, got kind=%q mime=%q ok=%v", kind, mime, ok)
	}
	if _, _, ok := Sniff([]byte{0xFF, 0xFE, 0x41, 0x00}); ok {
		t.Fatal("UTF-16 LE BOM should not sniff as supported audio")
	}
}
