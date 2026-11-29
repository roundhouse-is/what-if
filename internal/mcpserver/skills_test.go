package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/decide"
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

	// 2. Standard resources/list contains skill://what-if/SKILL.md.
	listRes, err := session.ListResources(ctx, nil)
	if err != nil {
		t.Fatalf("ListResources: %v", err)
	}
	var found *mcp.Resource
	for _, r := range listRes.Resources {
		if r.URI == "skill://what-if/SKILL.md" {
			found = r
			break
		}
	}
	if found == nil {
		t.Fatalf("skill://what-if/SKILL.md missing from resources/list: %+v", listRes.Resources)
	}
	if found.MIMEType != "text/markdown" || found.Size <= 0 {
		t.Fatalf("unexpected skill resource metadata: %+v", found)
	}

	// 3. Standard resources/read fetches exact SKILL.md Markdown contents.
	readRes, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "skill://what-if/SKILL.md"})
	if err != nil {
		t.Fatalf("ReadResource: %v", err)
	}
	if len(readRes.Contents) != 1 || !strings.Contains(readRes.Contents[0].Text, "# what-if Agent Skill") {
		t.Fatalf("unexpected ReadResource contents: %+v", readRes.Contents)
	}
	rawBytes := []byte(readRes.Contents[0].Text)
	sum := sha256.Sum256(rawBytes)
	wantDigest := "sha256:" + hex.EncodeToString(sum[:])

	// 4. skills/list exposes frontmatter and exact sha256 manifest digest matching ReadResource bytes.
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
	if len(entry.Resources) != 1 || entry.Resources[0].Digest != wantDigest || entry.Resources[0].Size != int64(len(rawBytes)) {
		t.Fatalf("skill manifest digest/size mismatch: got=%+v wantDigest=%s wantSize=%d", entry.Resources, wantDigest, len(rawBytes))
	}

	// 5. skills/get returns matching entry and rejects unknown skill URIs cleanly.
	gotSkill, err := mcp.CallCustomMethod[*GetSkillParams, *GetSkillResult](ctx, session, "skills/get", &GetSkillParams{
		URI: "skill://what-if/SKILL.md",
	})
	if err != nil {
		t.Fatalf("skills/get: %v", err)
	}
	if gotSkill.Skill.URI != entry.URI || gotSkill.Skill.Resources[0].Digest != wantDigest {
		t.Fatalf("unexpected skills/get result: %+v", gotSkill)
	}
	if _, err := mcp.CallCustomMethod[*GetSkillParams, *GetSkillResult](ctx, session, "skills/get", &GetSkillParams{
		URI: "skill://nonexistent/SKILL.md",
	}); err == nil {
		t.Fatal("expected error for unknown skill URI")
	}

	// 6. resources/directory/read lists skill directory children (with or without trailing slash).
	for _, dirURI := range []string{"skill://what-if", "skill://what-if/"} {
		dirRes, err := mcp.CallCustomMethod[*ReadDirectoryParams, *ReadDirectoryResult](ctx, session, "resources/directory/read", &ReadDirectoryParams{
			URI: dirURI,
		})
		if err != nil {
			t.Fatalf("resources/directory/read(%q): %v", dirURI, err)
		}
		if len(dirRes.Contents) != 1 || dirRes.Contents[0].URI != "skill://what-if/SKILL.md" {
			t.Fatalf("unexpected directory contents for %q: %+v", dirURI, dirRes.Contents)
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
