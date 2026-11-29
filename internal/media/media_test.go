package media

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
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
	symlinkCreated := true
	if err := os.Symlink(secretFile, linkPath); err != nil {
		if runtime.GOOS == "windows" {
			t.Logf("skipping symlink escape assertion on Windows without symlink privileges: %v", err)
			symlinkCreated = false
		} else {
			t.Fatal(err)
		}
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

	// Symlink escaping media_roots must fail when symlink creation is permitted.
	if symlinkCreated {
		if _, err := loader.LoadAll(context.Background(), []Input{{Path: "escape.png"}}); err == nil {
			t.Fatal("expected symlink escape to be rejected")
		}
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
	parts, err = loader.LoadAll(context.Background(), []Input{{Path: localFileURI(validPNG)}})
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

func localFileURI(p string) string {
	if filepath.VolumeName(p) != "" {
		return "file:///" + filepath.ToSlash(p)
	}
	return "file://" + p
}

func TestParseLocalPathFileURIs(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		goos    string
		want    string
		wantErr bool
	}{
		{name: "unix_file_uri", raw: "file:///tmp/a%20b.png", goos: "linux", want: "/tmp/a b.png"},
		{name: "windows_drive_uri", raw: "file:///C:/Users/alice/My%20Docs/a.png", goos: "windows", want: `C:\Users\alice\My Docs\a.png`},
		{name: "windows_localhost_uri", raw: "file://LOCALHOST/d:/clip.wav", goos: "windows", want: `d:\clip.wav`},
		{name: "windows_encoded_colon", raw: "file:///C%3A/work/img.png", goos: "windows", want: `C:\work\img.png`},
		{name: "reject_unc_host_windows", raw: "file://fileserver/share/a.png", goos: "windows", wantErr: true},
		{name: "reject_remote_host_linux", raw: "file://fileserver/share/a.png", goos: "linux", wantErr: true},
		{name: "reject_data_url", raw: "data:image/png;base64,AAAA", goos: "windows", wantErr: true},
		{name: "reject_http_url", raw: "https://example.com/a.png", goos: "linux", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseLocalPathForOS(tc.raw, tc.goos)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q (%s), got %q", tc.raw, tc.goos, got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("parseLocalPathForOS(%q, %q) = (%q, %v), want (%q, nil)", tc.raw, tc.goos, got, err, tc.want)
			}
		})
	}
}

func TestLoaderAllowedModalitiesAndDisableLocal(t *testing.T) {
	root := t.TempDir()
	pngPath := filepath.Join(root, "ok.png")
	wavPath := filepath.Join(root, "ok.wav")
	mp3Path := filepath.Join(root, "note.mp3")
	for p, data := range map[string][]byte{
		pngPath: minimalPNG(),
		wavPath: minimalWAV(),
		mp3Path: []byte("ID3\x03\x00\x00\x00\x00\x00\x00fake-mp3"),
	} {
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// DisableLocal rejects filesystem paths even when PNG is inside root.
	noLocal := Loader{
		DisableLocal:      true,
		AllowedModalities: []string{"image"},
		MaxBytes:          4096,
		MaxCount:          4,
	}
	if _, err := noLocal.LoadAll(context.Background(), []Input{{Path: pngPath}}); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("expected DisableLocal error, got %v", err)
	}

	// Subset AllowedModalities accepts image and rejects audio before ffmpeg runs.
	ft := &fakeTranscoder{wav: minimalWAV()}
	imgOnly := Loader{
		Roots:             []string{root},
		AllowedModalities: []string{"image"},
		MaxBytes:          4096,
		MaxCount:          4,
		Transcoder:        ft,
	}
	if parts, err := imgOnly.LoadAll(context.Background(), []Input{{Path: "ok.png"}}); err != nil || len(parts) != 1 {
		t.Fatalf("expected PNG load to succeed, got parts=%+v err=%v", parts, err)
	}
	if _, err := imgOnly.LoadAll(context.Background(), []Input{{Path: "ok.wav"}}); err == nil || !strings.Contains(err.Error(), "not enabled") {
		t.Fatalf("expected disallowed audio WAV error, got %v", err)
	}
	if _, err := imgOnly.LoadAll(context.Background(), []Input{{Path: "note.mp3"}}); err == nil || !strings.Contains(err.Error(), "not enabled") {
		t.Fatalf("expected disallowed MP3 error, got %v", err)
	}
	if ft.called {
		t.Fatal("transcoder must not run when audio modality is disabled")
	}
	if _, err := imgOnly.LoadAll(context.Background(), []Input{{Path: "ok.png", Kind: "audio"}}); err == nil {
		t.Fatal("expected declared disallowed kind to fail fast")
	}

	// Empty AllowedModalities disables all media inputs.
	textOnly := Loader{
		Roots:             []string{root},
		AllowedModalities: []string{},
		MaxBytes:          4096,
		MaxCount:          4,
	}
	if _, err := textOnly.LoadAll(context.Background(), []Input{{Path: "ok.png"}}); err == nil || !strings.Contains(err.Error(), "media_modalities is empty") {
		t.Fatalf("expected empty media_modalities error, got %v", err)
	}
}
