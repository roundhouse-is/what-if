package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/decide"
	"github.com/roundhouse-is/what-if/skills"
)

func TestBundledSkillOverMCP(t *testing.T) {
	cfg := config.Config{
		BaseURL: "http://127.0.0.1:7700",
		Wire:    "systemone",
		Tiers: map[string]config.TierConfig{
			"fast": {Model: "clef-flash"},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ct, st := mcp.NewInMemoryTransports()
	srv := New(decide.NewService(cfg))
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		_ = srv.Run(ctx, st)
	}()

	client := mcp.NewClient(&mcp.Implementation{Name: "skill-test", Version: "1.0.0"}, nil)
	if err := mcp.AddSendingCustomMethod[*ListSkillsParams, *ListSkillsResult](client, "skills/list"); err != nil {
		t.Fatalf("AddSendingCustomMethod(skills/list): %v", err)
	}
	if err := mcp.AddSendingCustomMethod[*GetSkillParams, *GetSkillResult](client, "skills/get"); err != nil {
		t.Fatalf("AddSendingCustomMethod(skills/get): %v", err)
	}
	if err := mcp.AddSendingCustomMethod[*ReadDirectoryParams, *ReadDirectoryResult](client, "resources/directory/read"); err != nil {
		t.Fatalf("AddSendingCustomMethod(resources/directory/read): %v", err)
	}

	session, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	defer func() { _ = session.Close() }()

	// 1. Initialize capabilities declare resources and io.modelcontextprotocol/skills.
	initRes := session.InitializeResult()
	if initRes == nil || initRes.Capabilities == nil || initRes.Capabilities.Resources == nil {
		t.Fatalf("expected non-nil server resources capability, got %+v", initRes)
	}
	extRaw, ok := initRes.Capabilities.Extensions[SkillsExtensionID]
	if !ok {
		t.Fatalf("missing %s extension in initialize capabilities: %+v", SkillsExtensionID, initRes.Capabilities.Extensions)
	}
	extMap, ok := extRaw.(map[string]any)
	if !ok || extMap["directoryRead"] != true {
		t.Fatalf("expected directoryRead=true in skills extension, got %#v", extRaw)
	}
	if !strings.Contains(initRes.Instructions, "skill://what-if/SKILL.md") {
		t.Fatalf("expected skill URI hint in server instructions, got %q", initRes.Instructions)
	}

	// 2. Standard resources/list contains skill://what-if/SKILL.md and reference docs.
	listRes, err := session.ListResources(ctx, nil)
	if err != nil {
		t.Fatalf("ListResources: %v", err)
	}
	resByURI := make(map[string]*mcp.Resource, len(listRes.Resources))
	for _, r := range listRes.Resources {
		resByURI[r.URI] = r
	}
	wantURIs := []string{
		"skill://what-if/SKILL.md",
		"skill://what-if/references/cli-workflows.md",
		"skill://what-if/references/packs-and-quorums.md",
	}
	for _, uri := range wantURIs {
		r, ok := resByURI[uri]
		if !ok {
			t.Fatalf("%s missing from resources/list: %+v", uri, listRes.Resources)
		}
		if r.MIMEType != "text/markdown" || r.Size <= 0 {
			t.Fatalf("unexpected skill resource metadata for %s: %+v", uri, r)
		}
	}

	// 3. Standard resources/read fetches exact embedded Markdown contents and digests.
	digestByURI := make(map[string]string, len(wantURIs))
	sizeByURI := make(map[string]int64, len(wantURIs))
	for _, uri := range wantURIs {
		readRes, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
		if err != nil {
			t.Fatalf("ReadResource(%s): %v", uri, err)
		}
		if len(readRes.Contents) != 1 || len(readRes.Contents[0].Text) == 0 {
			t.Fatalf("unexpected ReadResource(%s) contents: %+v", uri, readRes.Contents)
		}
		text := readRes.Contents[0].Text
		rawBytes := []byte(text)
		if uri == "skill://what-if/SKILL.md" {
			if !strings.Contains(text, "# what-if Agent Skill") {
				t.Fatalf("unexpected SKILL.md heading: %q", text)
			}
			lineCount := strings.Count(strings.TrimSuffix(text, "\n"), "\n") + 1
			if lineCount > 70 {
				t.Fatalf("SKILL.md exceeds compact 70-line budget: got %d lines", lineCount)
			}
		}
		if len(rawBytes) > 8192 {
			t.Fatalf("%s exceeds compact 8192-byte budget: got %d bytes", uri, len(rawBytes))
		}
		sum := sha256.Sum256(rawBytes)
		digestByURI[uri] = "sha256:" + hex.EncodeToString(sum[:])
		sizeByURI[uri] = int64(len(rawBytes))
	}

	// 4. skills/list exposes frontmatter and exact sha256 manifest digests matching ReadResource bytes.
	skillsList, err := mcp.CallCustomMethod[*ListSkillsParams, *ListSkillsResult](ctx, session, "skills/list", &ListSkillsParams{})
	if err != nil {
		t.Fatalf("skills/list: %v", err)
	}
	if len(skillsList.Skills) != 1 {
		t.Fatalf("expected 1 skill, got %d", len(skillsList.Skills))
	}
	entry := skillsList.Skills[0]
	if entry.URI != "skill://what-if/SKILL.md" {
		t.Fatalf("unexpected skill URI %q", entry.URI)
	}
	if entry.Frontmatter["name"] != "what-if" || entry.Frontmatter["description"] == "" {
		t.Fatalf("unexpected skill frontmatter: %+v", entry.Frontmatter)
	}
	if len(entry.Resources) != len(wantURIs) {
		t.Fatalf("expected %d skill resources, got %d (%+v)", len(wantURIs), len(entry.Resources), entry.Resources)
	}
	for i, res := range entry.Resources {
		if res.URI != wantURIs[i] || res.Digest != digestByURI[res.URI] || res.Size != sizeByURI[res.URI] {
			t.Fatalf("skill manifest mismatch at [%d]: got=%+v wantURI=%s wantDigest=%s wantSize=%d",
				i, res, wantURIs[i], digestByURI[wantURIs[i]], sizeByURI[wantURIs[i]])
		}
	}

	// 5. skills/get returns matching entry and rejects unknown skill URIs cleanly.
	gotSkill, err := mcp.CallCustomMethod[*GetSkillParams, *GetSkillResult](ctx, session, "skills/get", &GetSkillParams{
		URI: "skill://what-if/SKILL.md",
	})
	if err != nil {
		t.Fatalf("skills/get: %v", err)
	}
	if gotSkill.Skill.URI != entry.URI || !slices.EqualFunc(gotSkill.Skill.Resources, entry.Resources, func(a, b SkillResource) bool {
		return a.URI == b.URI && a.Digest == b.Digest && a.Size == b.Size
	}) {
		t.Fatalf("unexpected skills/get result: %+v", gotSkill)
	}
	if _, err := mcp.CallCustomMethod[*GetSkillParams, *GetSkillResult](ctx, session, "skills/get", &GetSkillParams{
		URI: "skill://nonexistent/SKILL.md",
	}); err == nil {
		t.Fatal("expected error for unknown skill URI")
	}

	// 6. resources/directory/read lists skill directory and references children (with or without trailing slash).
	for _, dirURI := range []string{"skill://what-if", "skill://what-if/"} {
		dirRes, err := mcp.CallCustomMethod[*ReadDirectoryParams, *ReadDirectoryResult](ctx, session, "resources/directory/read", &ReadDirectoryParams{
			URI: dirURI,
		})
		if err != nil {
			t.Fatalf("resources/directory/read(%q): %v", dirURI, err)
		}
		if len(dirRes.Contents) != 2 ||
			dirRes.Contents[0].URI != "skill://what-if/SKILL.md" ||
			dirRes.Contents[1].URI != "skill://what-if/references" ||
			dirRes.Contents[1].MIMEType != "inode/directory" {
			t.Fatalf("unexpected directory contents for %q: %+v", dirURI, dirRes.Contents)
		}
	}
	for _, refDirURI := range []string{"skill://what-if/references", "skill://what-if/references/"} {
		refRes, err := mcp.CallCustomMethod[*ReadDirectoryParams, *ReadDirectoryResult](ctx, session, "resources/directory/read", &ReadDirectoryParams{
			URI: refDirURI,
		})
		if err != nil {
			t.Fatalf("resources/directory/read(%q): %v", refDirURI, err)
		}
		if len(refRes.Contents) != 2 ||
			refRes.Contents[0].URI != "skill://what-if/references/cli-workflows.md" ||
			refRes.Contents[1].URI != "skill://what-if/references/packs-and-quorums.md" {
			t.Fatalf("unexpected references contents for %q: %+v", refDirURI, refRes.Contents)
		}
	}
	if _, err := mcp.CallCustomMethod[*ReadDirectoryParams, *ReadDirectoryResult](ctx, session, "resources/directory/read", &ReadDirectoryParams{
		URI: "skill://missing",
	}); err == nil {
		t.Fatal("expected error for unknown directory URI")
	}

	cancel()
	_ = session.Close()
	<-serverDone
}

func TestLoadEmbeddedSkillsWithSubdirs(t *testing.T) {
	mockFS := fstest.MapFS{
		"demo/SKILL.md":          {Data: []byte("---\nname: demo\ndescription: \"Demo: test skill\"\n---\n\n# Demo\n")},
		"demo/references/ref.md": {Data: []byte("# Ref\n")},
	}
	cat, err := loadEmbeddedSkills(mockFS)
	if err != nil {
		t.Fatalf("loadEmbeddedSkills: %v", err)
	}
	if len(cat.entries) != 1 || cat.entries[0].Frontmatter["description"] != "Demo: test skill" {
		t.Fatalf("unexpected catalog: %+v", cat.entries)
	}
	rootChildren := cat.dirs["skill://demo"]
	if len(rootChildren) != 2 || rootChildren[0].URI != "skill://demo/SKILL.md" || rootChildren[1].MIMEType != "inode/directory" {
		t.Fatalf("unexpected root dir children: %+v", rootChildren)
	}
	refChildren := cat.dirs["skill://demo/references"]
	if len(refChildren) != 1 || refChildren[0].URI != "skill://demo/references/ref.md" {
		t.Fatalf("unexpected subdir children: %+v", refChildren)
	}
}

func TestServerInstructionsMediaModes(t *testing.T) {
	cases := []struct {
		name   string
		upload bool
		remote bool
		want   string
	}{
		{
			name: "local_only",
			want: "- Pass workspace file paths in media; never paste raw base64 payloads or guess unprovided local paths.",
		},
		{
			name:   "upload_only",
			upload: true,
			want:   "- Pass workspace file paths or media://<id> handles from POST /_/media in media; never paste raw base64 payloads or guess unprovided local paths.",
		},
		{
			name:   "remote_only",
			remote: true,
			want:   "- Pass workspace file paths or allowlisted https:// URLs in media; never paste raw base64 payloads or guess unprovided local paths.",
		},
		{
			name:   "all_modes",
			upload: true,
			remote: true,
			want:   "- Pass workspace file paths, media://<id> handles from POST /_/media, or allowlisted https:// URLs in media; never paste raw base64 payloads or guess unprovided local paths.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.EnableMediaUpload = tc.upload
			cfg.AllowRemoteMedia = tc.remote
			got := ServerInstructions(cfg)
			if strings.Contains(got, "local media") {
				t.Fatalf("expected generic 'media' wording without 'local media', got %q", got)
			}
			if !strings.Contains(got, tc.want) {
				t.Fatalf("missing expected media line %q in instructions:\n%s", tc.want, got)
			}
		})
	}
}

func TestServerInstructionsModalitiesAndLocalOptOut(t *testing.T) {
	// 1. Remote upload-only + image,audio without ffmpeg or omni tier.
	cfgRemote := config.Default()
	cfgRemote.MediaRoots = []string{}
	cfgRemote.EnableMediaUpload = true
	cfgRemote.MediaModalities = []string{"image", "audio"}
	cfgRemote.Tiers = map[string]config.TierConfig{
		"fast": {Model: "clef-flash"},
	}
	gotNoFF := serverInstructions(cfgRemote, false)
	for _, forbidden := range []string{"workspace file paths", "https://", "omni"} {
		if strings.Contains(gotNoFF, forbidden) {
			t.Fatalf("did not expect %q in upload-only no-omni instructions:\n%s", forbidden, gotNoFF)
		}
	}
	for _, want := range []string{
		"over state and media",
		"media://<id> handles from POST /_/media in media (enabled modalities: image, audio)",
		"Audio requires 16 kHz mono 16-bit PCM .wav (ffmpeg unavailable).",
		"Omit model for the default fast tier.",
	} {
		if !strings.Contains(gotNoFF, want) {
			t.Fatalf("missing %q in instructions:\n%s", want, gotNoFF)
		}
	}

	// 2. With ffmpeg and omni tier configured, WAV note disappears and omni routing is advertised.
	cfgRemote.Tiers["omni"] = config.TierConfig{Model: "clef-omni"}
	gotWithFF := serverInstructions(cfgRemote, true)
	if strings.Contains(gotWithFF, "ffmpeg unavailable") {
		t.Fatalf("did not expect WAV-only note when ffmpeg is available:\n%s", gotWithFF)
	}
	if !strings.Contains(gotWithFF, "automatic routing (fast for text/image, omni for audio)") {
		t.Fatalf("expected accurate omni routing note, got:\n%s", gotWithFF)
	}

	// 3. Text-only via empty media_modalities and via no transports.
	for _, tc := range []struct {
		name string
		cfg  config.Config
	}{
		{
			name: "empty_modalities",
			cfg: config.Config{
				MediaRoots:      []string{"."},
				MediaModalities: []string{},
				Tiers: map[string]config.TierConfig{
					"fast": {Model: "clef-flash"},
					"omni": {Model: "clef-omni"},
				},
			},
		},
		{
			name: "no_transports",
			cfg: config.Config{
				MediaRoots: []string{},
				Tiers: map[string]config.TierConfig{
					"fast": {Model: "clef-flash"},
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.cfg.MediaEnabled() {
				t.Fatalf("expected MediaEnabled() == false for %s (mods=%v transports=%v)",
					tc.name, tc.cfg.EffectiveMediaModalities(), tc.cfg.EffectiveMediaTransports())
			}
			got := serverInstructions(tc.cfg, false)
			for _, forbidden := range []string{"over state and media", "(+ optional media)", "file inspection", "ffmpeg", "automatic routing", "omni for"} {
				if strings.Contains(got, forbidden) {
					t.Fatalf("did not expect %q in text-only instructions:\n%s", forbidden, got)
				}
			}
			if !strings.Contains(got, "Omit model for the default fast tier.") {
				t.Fatalf("expected fast tier default routing in text-only instructions:\n%s", got)
			}
			if !strings.Contains(got, "Media inputs are disabled on this server; evaluate structured text in state only.") {
				t.Fatalf("missing text-only rule:\n%s", got)
			}
			if slices.Equal(tc.cfg.EffectiveMediaTransports(), []string{"local"}) && tc.name == "no_transports" {
				t.Fatalf("unexpected local transport in %s", tc.name)
			}
		})
	}
}

func TestSkillAndInstructionsGuidance(t *testing.T) {
	rawSkill, err := skills.FS.ReadFile("what-if/SKILL.md")
	if err != nil {
		t.Fatalf("read embedded SKILL.md: %v", err)
	}
	fm, err := parseSkillFrontmatter(rawSkill)
	if err != nil {
		t.Fatalf("parse SKILL.md frontmatter: %v", err)
	}
	fmDesc, _ := fm["description"].(string)
	for _, want := range []string{
		"Use when",
		"triaging",
		"classifying",
		"without loading",
		"out-of-band",
		"side-by-side",
		".what-if/packs",
		"quorum",
		"Not for",
	} {
		if !strings.Contains(fmDesc, want) {
			t.Fatalf("SKILL.md frontmatter description missing %q: %q", want, fmDesc)
		}
	}
	for _, forbidden := range []string{"noul", "RFC 7396"} {
		if strings.Contains(fmDesc, forbidden) {
			t.Fatalf("SKILL.md frontmatter description should omit jargon %q: %q", forbidden, fmDesc)
		}
	}
	skillText := string(rawSkill)
	for _, want := range []string{
		"after search or retrieval",
		"filter",
		"uncertain_ids",
		"full document",
		"429",
		"5xx",
		"do not retry",
		"fail closed",
		"own reading",
		"pack.verdict",
		"skipped",
		"disagreement",
		"agreement_ratio",
		"span",
		"references/packs-and-quorums.md",
		"references/cli-workflows.md",
	} {
		if !strings.Contains(strings.ToLower(skillText), strings.ToLower(want)) {
			t.Fatalf("SKILL.md missing guidance %q", want)
		}
	}

	cfg := config.Default()
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-flash"}
	inst := ServerInstructions(cfg)
	for _, want := range []string{
		"after search or retrieval",
		"without bloating context",
		"classify",
		"filter",
		"quorum",
		"Decision Packs",
		"full source",
		"429",
		"5xx",
	} {
		if !strings.Contains(strings.ToLower(inst), strings.ToLower(want)) {
			t.Fatalf("ServerInstructions missing guidance %q:\n%s", want, inst)
		}
	}
}
