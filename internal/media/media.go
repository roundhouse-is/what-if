package media

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const sniffLen = 512

// Input references one local media file inside configured media_roots.
// It unmarshals from either a JSON string path or {"path":"...","kind":"..."}.
type Input struct {
	Path string `json:"path"`
	Kind string `json:"kind,omitempty"`
}

// UnmarshalJSON parses a plain path string or an object without accepting inline data URLs.
func (in *Input) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return errors.New("media entry cannot be null")
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		in.Path = strings.TrimSpace(s)
		in.Kind = ""
		if in.Path == "" {
			return errors.New("media path cannot be empty")
		}
		return nil
	}
	if trimmed[0] == '{' {
		type rawInput struct {
			Path string `json:"path"`
			Kind string `json:"kind,omitempty"`
		}
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		var r rawInput
		if err := dec.Decode(&r); err != nil {
			return fmt.Errorf("invalid media object: %w", err)
		}
		in.Path = strings.TrimSpace(r.Path)
		in.Kind = strings.ToLower(strings.TrimSpace(r.Kind))
		if in.Path == "" {
			return errors.New("media.path is required")
		}
		switch in.Kind {
		case "", "image", "audio", "video", "file":
		default:
			return fmt.Errorf("invalid media.kind %q: expected image, audio, video, or file", in.Kind)
		}
		return nil
	}
	return errors.New("media entry must be a file path string or {path, kind} object")
}

// Part holds a verified, memory-bounded media payload ready for wire encoding.
type Part struct {
	Kind       string
	MIME       string
	Data       []byte
	SourcePath string
	Transcoded bool
}

// DataURL encodes the media bytes as an RFC 2397 data URL right before egress.
func (p Part) DataURL() string {
	return "data:" + p.MIME + ";base64," + base64.StdEncoding.EncodeToString(p.Data)
}

// Base64 returns standard base64 payload bytes without data URL prefix.
func (p Part) Base64() string {
	return base64.StdEncoding.EncodeToString(p.Data)
}

// Summary returns a redacted diagnostic label without leaking media contents.
func (p Part) Summary() string {
	return fmt.Sprintf("<%s: %d bytes>", p.MIME, len(p.Data))
}

// AudioTranscoder converts non-WAV audio files into 16 kHz mono 16-bit PCM WAV.
type AudioTranscoder interface {
	ToWAV(ctx context.Context, absPath string, maxBytes int64) ([]byte, error)
}

// FFmpegTranscoder shells out to ffmpeg under bounded time and stdout caps.
type FFmpegTranscoder struct {
	Binary  string
	Timeout time.Duration
}

// ToWAV converts absPath into 16 kHz mono s16le WAV bytes via ffmpeg.
func (t FFmpegTranscoder) ToWAV(ctx context.Context, absPath string, maxBytes int64) ([]byte, error) {
	bin := strings.TrimSpace(t.Binary)
	if bin == "" {
		bin = "ffmpeg"
	}
	resolved, err := exec.LookPath(bin)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, fmt.Errorf("audio transcoding requires %q on PATH: install ffmpeg or provide a 16-bit PCM .wav file", bin)
		}
		return nil, fmt.Errorf("lookup ffmpeg %q: %w", bin, err)
	}

	timeout := t.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(
		tctx,
		resolved,
		"-nostdin",
		"-v", "error",
		"-i", absPath,
		"-ac", "1",
		"-ar", "16000",
		"-sample_fmt", "s16",
		"-f", "wav",
		"pipe:1",
	)
	stdout := &cappedBuffer{limit: maxBytes}
	stderr := &cappedBuffer{limit: 8 * 1024}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Run(); err != nil {
		if stdout.overflowed {
			return nil, fmt.Errorf("transcoded WAV exceeds max_media_bytes (%d bytes)", maxBytes)
		}
		msg := strings.TrimSpace(stderr.buf.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("ffmpeg transcode failed: %s", msg)
	}
	out := stdout.buf.Bytes()
	if kind, mime, ok := Sniff(out); !ok || kind != "audio" || mime != "audio/wav" {
		return nil, errors.New("ffmpeg produced invalid WAV output")
	}
	return out, nil
}

type cappedBuffer struct {
	buf        bytes.Buffer
	limit      int64
	overflowed bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if int64(c.buf.Len())+int64(len(p)) > c.limit {
		c.overflowed = true
		return 0, fmt.Errorf("output exceeds %d bytes", c.limit)
	}
	return c.buf.Write(p)
}

// Loader validates paths against allowed roots, sniffs magic bytes, and transcodes audio.
type Loader struct {
	Roots             []string
	DisableLocal      bool
	AllowedModalities []string
	MaxBytes          int64
	MaxTotalBytes     int64
	MaxCount          int
	Transcoder        AudioTranscoder
	Remote            *RemoteFetcher
	Uploads           *UploadStore
}

type openedRoot struct {
	absRoot  string
	realRoot string
	root     *os.Root
}

// LoadAll validates and reads a list of media Inputs.
func (l Loader) LoadAll(ctx context.Context, inputs []Input) ([]Part, error) {
	maxCount := l.MaxCount
	if maxCount <= 0 {
		maxCount = 8
	}
	if len(inputs) > maxCount {
		return nil, fmt.Errorf("too many media parts (%d > max_media_count %d)", len(inputs), maxCount)
	}
	if len(inputs) > 0 && l.AllowedModalities != nil {
		if len(l.AllowedModalities) == 0 {
			return nil, validateAllowedModality(l.AllowedModalities, "")
		}
		for _, in := range inputs {
			if in.Kind != "" {
				if err := validateAllowedModality(l.AllowedModalities, in.Kind); err != nil {
					return nil, err
				}
			}
		}
	}
	maxBytes := l.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 25 << 20
	}
	maxTotalBytes := l.MaxTotalBytes
	if maxTotalBytes <= 0 {
		maxTotalBytes = max(int64(50<<20), maxBytes)
	}

	var (
		roots   []openedRoot
		cwdAbs  string
		cwdReal string
	)
	for _, in := range inputs {
		if needsLocalRoot(in.Path) {
			if l.DisableLocal {
				return nil, errors.New("local filesystem media paths are disabled (media_roots is empty)")
			}
			var err error
			roots, err = l.openRoots()
			if err != nil {
				return nil, err
			}
			defer func() {
				for _, r := range roots {
					_ = r.root.Close()
				}
			}()
			if cwd, err := os.Getwd(); err == nil {
				cwdAbs = filepath.Clean(cwd)
				if resolvedCWD, err := filepath.EvalSymlinks(cwdAbs); err == nil {
					cwdReal = filepath.Clean(resolvedCWD)
				} else {
					cwdReal = cwdAbs
				}
			}
			break
		}
	}

	parts := make([]Part, 0, len(inputs))
	var totalBytes int64
	for _, in := range inputs {
		part, err := l.loadOne(ctx, roots, cwdAbs, cwdReal, in, maxBytes, totalBytes, maxTotalBytes)
		if err != nil {
			return nil, err
		}
		partSize := int64(len(part.Data))
		if partSize > maxTotalBytes-totalBytes {
			return nil, fmt.Errorf("total media payload (%d bytes) exceeds max_total_media_bytes (%d bytes)", uint64(totalBytes)+uint64(partSize), maxTotalBytes)
		}
		totalBytes += partSize
		parts = append(parts, part)
	}
	return parts, nil
}

func (l Loader) openRoots() ([]openedRoot, error) {
	rawRoots := l.Roots
	if len(rawRoots) == 0 {
		rawRoots = []string{"."}
	}
	opened := make([]openedRoot, 0, len(rawRoots))
	for _, r := range rawRoots {
		abs, err := filepath.Abs(r)
		if err != nil {
			continue
		}
		abs = filepath.Clean(abs)
		realRoot, err := filepath.EvalSymlinks(abs)
		if err != nil {
			continue
		}
		realRoot = filepath.Clean(realRoot)
		info, err := os.Stat(realRoot)
		if err != nil || !info.IsDir() {
			continue
		}
		root, err := os.OpenRoot(realRoot)
		if err != nil {
			continue
		}
		opened = append(opened, openedRoot{
			absRoot:  abs,
			realRoot: realRoot,
			root:     root,
		})
	}
	if len(opened) == 0 {
		return nil, errors.New("no valid directory in media_roots")
	}
	return opened, nil
}

func needsLocalRoot(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return !strings.HasPrefix(lower, "data:") &&
		!strings.HasPrefix(lower, "http://") &&
		!strings.HasPrefix(lower, "https://") &&
		!strings.HasPrefix(lower, "media://")
}

func isAudioContainerMIME(mime string) bool {
	return mime == "video/webm" || mime == "video/mp4" || mime == "video/x-matroska"
}

func validateAllowedModality(allowed []string, kind string) error {
	if allowed == nil {
		return nil
	}
	if len(allowed) == 0 {
		return errors.New("media inputs are disabled (media_modalities is empty)")
	}
	if !slices.Contains(allowed, kind) {
		return fmt.Errorf("media modality %q is not enabled (allowed: %s)", kind, strings.Join(allowed, ", "))
	}
	return nil
}

func validateKindAndMIME(sourceLabel, declaredKind, sniffedKind, mime string) (string, error) {
	if declaredKind != "" && declaredKind != sniffedKind {
		// Allow explicit audio override on container formats such as .webm or .mp4.
		if declaredKind == "audio" && isAudioContainerMIME(mime) {
			return "audio", nil
		}
		return "", fmt.Errorf("media %s declared kind %q but file signature is %s (%s)", sourceLabel, declaredKind, mime, sniffedKind)
	}
	return sniffedKind, nil
}

func (l Loader) loadOne(ctx context.Context, roots []openedRoot, cwdAbs, cwdReal string, in Input, maxBytes, totalBytes, maxTotalBytes int64) (Part, error) {
	trimmed := strings.TrimSpace(in.Path)
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "media://") {
		if l.Uploads == nil {
			return Part{}, errors.New("media uploads are disabled; set enable_media_upload=true to accept media:// handles")
		}
		id := trimmed[len("media://"):]
		return l.Uploads.Load(ctx, id, OwnerFromContext(ctx), in.Kind, maxBytes, l.Transcoder)
	}
	if strings.HasPrefix(lower, "https://") {
		if l.Remote == nil {
			return Part{}, errors.New("remote HTTP URLs are not accepted in media; enable allow_remote_media with remote_media_allow_hosts or pass a local file path")
		}
		return l.Remote.Fetch(ctx, trimmed, in.Kind, maxBytes, l.Transcoder)
	}

	return l.loadLocal(ctx, roots, cwdAbs, cwdReal, in, maxBytes, totalBytes, maxTotalBytes)
}

func (l Loader) loadLocal(ctx context.Context, roots []openedRoot, cwdAbs, cwdReal string, in Input, maxBytes, totalBytes, maxTotalBytes int64) (Part, error) {
	kind, mime, rawBytes, err := l.readLocalFile(roots, cwdAbs, cwdReal, in, maxBytes, totalBytes, maxTotalBytes)
	if err != nil {
		return Part{}, err
	}

	if needsWAVTranscode(kind, mime) {
		if l.Transcoder == nil {
			return Part{}, fmt.Errorf("audio transcoding is unavailable for %s (%s); provide a .wav file", in.Path, mime)
		}
		tmpPath, err := stageTempFile(rawBytes)
		if err != nil {
			return Part{}, err
		}
		defer func() { _ = os.Remove(tmpPath) }()

		wavBytes, err := l.Transcoder.ToWAV(ctx, tmpPath, maxBytes)
		if err != nil {
			return Part{}, err
		}
		return Part{
			Kind:       "audio",
			MIME:       "audio/wav",
			Data:       wavBytes,
			SourcePath: in.Path,
			Transcoded: true,
		}, nil
	}

	return Part{
		Kind:       kind,
		MIME:       mime,
		Data:       rawBytes,
		SourcePath: in.Path,
	}, nil
}

func (l Loader) readLocalFile(roots []openedRoot, cwdAbs, cwdReal string, in Input, maxBytes, totalBytes, maxTotalBytes int64) (kind, mime string, rawBytes []byte, err error) {
	rawPath, err := parseLocalPath(in.Path)
	if err != nil {
		return "", "", nil, err
	}

	f, err := openContainedFile(roots, cwdAbs, cwdReal, rawPath)
	if err != nil {
		return "", "", nil, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return "", "", nil, fmt.Errorf("stat media file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", "", nil, fmt.Errorf("media path is not a regular file: %s", in.Path)
	}
	if info.Size() == 0 {
		return "", "", nil, fmt.Errorf("media file is empty: %s", in.Path)
	}
	if info.Size() > maxBytes {
		return "", "", nil, fmt.Errorf("media file %s (%d bytes) exceeds max_media_bytes (%d bytes)", in.Path, info.Size(), maxBytes)
	}
	if info.Size() > maxTotalBytes-totalBytes {
		return "", "", nil, fmt.Errorf("total media payload (%d bytes) exceeds max_total_media_bytes (%d bytes)", uint64(totalBytes)+uint64(info.Size()), maxTotalBytes)
	}

	head := make([]byte, sniffLen)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", "", nil, fmt.Errorf("read media header: %w", err)
	}
	head = head[:n]

	sniffedKind, sniffedMIME, ok := Sniff(head)
	if !ok {
		return "", "", nil, fmt.Errorf("unrecognized media file signature in %s", in.Path)
	}

	kind, err = validateKindAndMIME(in.Path, in.Kind, sniffedKind, sniffedMIME)
	if err != nil {
		return "", "", nil, err
	}
	if err := validateAllowedModality(l.AllowedModalities, kind); err != nil {
		return "", "", nil, err
	}
	if needsWAVTranscode(kind, sniffedMIME) && l.Transcoder == nil {
		return "", "", nil, fmt.Errorf("audio transcoding is unavailable for %s (%s); provide a .wav file", in.Path, sniffedMIME)
	}

	readLimit := maxBytes
	if readLimit < math.MaxInt64 {
		readLimit++
	}
	rawBytes, err = io.ReadAll(io.LimitReader(io.MultiReader(bytes.NewReader(head), f), readLimit))
	if err != nil {
		return "", "", nil, fmt.Errorf("read media file: %w", err)
	}
	if int64(len(rawBytes)) > maxBytes {
		return "", "", nil, fmt.Errorf("media file %s exceeds max_media_bytes (%d bytes)", in.Path, maxBytes)
	}
	if int64(len(rawBytes)) > maxTotalBytes-totalBytes {
		return "", "", nil, fmt.Errorf("total media payload (%d bytes) exceeds max_total_media_bytes (%d bytes)", uint64(totalBytes)+uint64(len(rawBytes)), maxTotalBytes)
	}
	return kind, sniffedMIME, rawBytes, nil
}

func stageTempFile(data []byte) (string, error) {
	tmp, err := os.CreateTemp("", "what-if-local-*")
	if err != nil {
		return "", fmt.Errorf("create temp audio staging file: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("write temp audio staging file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("close temp audio staging file: %w", err)
	}
	return tmpPath, nil
}

func needsWAVTranscode(kind, mime string) bool {
	return kind == "audio" && mime != "audio/wav"
}

func parseLocalPath(raw string) (string, error) {
	return parseLocalPathForOS(raw, runtime.GOOS)
}

func parseLocalPathForOS(raw, goos string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("media path cannot be empty")
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "data:") {
		return "", errors.New("inline data URLs are not accepted in media; pass a workspace file path")
	}
	if strings.HasPrefix(lower, "http://") {
		return "", errors.New("insecure http:// URLs are not accepted in media; use https:// with allow_remote_media or a local file path")
	}
	if strings.HasPrefix(lower, "https://") {
		return "", errors.New("remote HTTP URLs are not accepted in media; enable allow_remote_media with remote_media_allow_hosts or pass a local file path")
	}
	if strings.HasPrefix(lower, "file://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return "", fmt.Errorf("invalid file URI %q: %w", trimmed, err)
		}
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			return "", fmt.Errorf("non-local file URI host %q is rejected", u.Host)
		}
		if u.Path == "" {
			return "", fmt.Errorf("empty path in file URI %q", trimmed)
		}
		p := u.Path
		if goos == "windows" {
			// RFC 8089 local Windows file URIs carry a leading slash before the drive letter (/C:/...).
			if len(p) >= 3 && p[0] == '/' && isASCIIAlpha(p[1]) && p[2] == ':' {
				p = p[1:]
			}
			p = strings.ReplaceAll(p, "/", "\\")
		}
		return p, nil
	}
	return trimmed, nil
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

type rootCandidate struct {
	rootIdx int
	rel     string
}

func openContainedFile(roots []openedRoot, cwdAbs, cwdReal, rawPath string) (*os.File, error) {
	candidates := candidateRootPaths(roots, cwdAbs, cwdReal, rawPath)
	if len(candidates) == 0 {
		return nil, fmt.Errorf("media path %q resolves outside allowed media_roots", rawPath)
	}

	var firstErr error
	for _, cand := range candidates {
		root := roots[cand.rootIdx].root
		st, err := root.Stat(cand.rel)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if !st.Mode().IsRegular() {
			if firstErr == nil {
				firstErr = fmt.Errorf("media path is not a regular file: %s", rawPath)
			}
			continue
		}
		f, err := root.Open(cand.rel)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		return f, nil
	}
	if firstErr != nil {
		return nil, fmt.Errorf("media path %q rejected: %w", rawPath, firstErr)
	}
	return nil, fmt.Errorf("media path %q resolves outside allowed media_roots", rawPath)
}

func candidateRootPaths(roots []openedRoot, cwdAbs, cwdReal, rawPath string) []rootCandidate {
	candidates := make([]rootCandidate, 0, len(roots)*2)
	seen := make(map[rootCandidate]struct{}, len(roots)*2)
	add := func(rootIdx int, rel string) {
		c := rootCandidate{rootIdx: rootIdx, rel: rel}
		if _, ok := seen[c]; !ok {
			seen[c] = struct{}{}
			candidates = append(candidates, c)
		}
	}
	addMatchingRoots := func(target string) {
		for i, r := range roots {
			if rel, ok := relWithinBase(r.absRoot, target); ok {
				add(i, rel)
			}
			if r.realRoot != r.absRoot {
				if rel, ok := relWithinBase(r.realRoot, target); ok {
					add(i, rel)
				}
			}
		}
	}

	if filepath.IsAbs(rawPath) {
		addMatchingRoots(filepath.Clean(rawPath))
		return candidates
	}

	if cwdAbs != "" {
		addMatchingRoots(filepath.Clean(filepath.Join(cwdAbs, rawPath)))
	}
	if cwdReal != "" && cwdReal != cwdAbs {
		addMatchingRoots(filepath.Clean(filepath.Join(cwdReal, rawPath)))
	}

	if rel, ok := cleanRootRelPath(rawPath); ok {
		for i := range roots {
			add(i, rel)
		}
	}

	return candidates
}

func relWithinBase(base, target string) (string, bool) {
	if base == "" || target == "" {
		return "", false
	}
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return "", false
	}
	return cleanRootRelPath(rel)
}

func cleanRootRelPath(raw string) (string, bool) {
	cleaned := filepath.Clean(raw)
	if cleaned == "" || cleaned == "." || cleaned == ".." || filepath.IsAbs(cleaned) || filepath.VolumeName(cleaned) != "" {
		return "", false
	}
	if strings.HasPrefix(cleaned, ".."+string(os.PathSeparator)) {
		return "", false
	}
	return cleaned, true
}

// Sniff identifies supported image, audio, video, and document types purely by magic bytes.
func Sniff(head []byte) (kind, mime string, ok bool) {
	if len(head) >= 8 && bytes.Equal(head[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "image", "image/png", true
	}
	if len(head) >= 3 && head[0] == 0xFF && head[1] == 0xD8 && head[2] == 0xFF {
		return "image", "image/jpeg", true
	}
	if len(head) >= 6 && (bytes.Equal(head[:6], []byte("GIF87a")) || bytes.Equal(head[:6], []byte("GIF89a"))) {
		return "image", "image/gif", true
	}
	if len(head) >= 12 && bytes.Equal(head[:4], []byte("RIFF")) {
		tag := string(head[8:12])
		switch tag {
		case "WEBP":
			return "image", "image/webp", true
		case "WAVE":
			return "audio", "audio/wav", true
		}
	}
	if len(head) >= 4 && bytes.Equal(head[:4], []byte("fLaC")) {
		return "audio", "audio/flac", true
	}
	if len(head) >= 4 && bytes.Equal(head[:4], []byte("OggS")) {
		return "audio", "audio/ogg", true
	}
	if len(head) >= 3 && bytes.Equal(head[:3], []byte("ID3")) {
		return "audio", "audio/mpeg", true
	}
	if len(head) >= 3 && head[0] == 0xFF && (head[1]&0xE0) == 0xE0 &&
		(head[1]&0x18) != 0x08 && (head[1]&0x06) == 0x02 &&
		(head[2]&0xF0) != 0x00 && (head[2]&0xF0) != 0xF0 && (head[2]&0x0C) != 0x0C {
		return "audio", "audio/mpeg", true
	}
	if len(head) >= 12 && bytes.Equal(head[4:8], []byte("ftyp")) {
		brand := string(head[8:12])
		if brand == "M4A " || brand == "M4B " {
			return "audio", "audio/mp4", true
		}
		return "video", "video/mp4", true
	}
	if len(head) >= 4 && bytes.Equal(head[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}) {
		if bytes.Contains(bytes.ToLower(head), []byte("webm")) {
			return "video", "video/webm", true
		}
		return "video", "video/x-matroska", true
	}
	if len(head) >= 5 && bytes.Equal(head[:5], []byte("%PDF-")) {
		return "file", "application/pdf", true
	}
	return "", "", false
}
