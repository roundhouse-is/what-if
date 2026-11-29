package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/roundhouse-is/what-if/skills"
)

const (
	// SkillsExtensionID identifies the MCP Skills extension capability (SEP-2640).
	SkillsExtensionID = "io.modelcontextprotocol/skills"

	skillCacheTTLMs = 300000
	skillScheme     = "skill://"
)

// SkillResource describes one file belonging to an MCP skill manifest.
type SkillResource struct {
	URI    string   `json:"uri"`
	Digest string   `json:"digest"`
	Size   int64    `json:"size"`
	Meta   mcp.Meta `json:"_meta,omitempty"`
}

// SkillEntry represents one indexed skill returned by skills/list or skills/get.
type SkillEntry struct {
	URI         string          `json:"uri"`
	Frontmatter map[string]any  `json:"frontmatter"`
	Resources   []SkillResource `json:"resources"`
	Meta        mcp.Meta        `json:"_meta,omitempty"`
}

// ListSkillsParams carries pagination options for skills/list.
type ListSkillsParams struct {
	mcp.ParamsBase
	Cursor string `json:"cursor,omitempty"`
}

// ListSkillsResult returns the catalog of skills hosted by this MCP server.
type ListSkillsResult struct {
	mcp.ResultBase
	mcp.Cacheable
	Skills     []SkillEntry `json:"skills"`
	NextCursor string       `json:"nextCursor,omitempty"`
}

// GetSkillParams selects one skill by its canonical SKILL.md URI.
type GetSkillParams struct {
	mcp.ParamsBase
	URI string `json:"uri"`
}

// GetSkillResult returns the refreshed skill manifest entry.
type GetSkillResult struct {
	mcp.ResultBase
	mcp.Cacheable
	Skill SkillEntry `json:"skill"`
}

// ReadDirectoryParams identifies a skill directory URI for resources/directory/read.
type ReadDirectoryParams struct {
	mcp.ParamsBase
	URI    string `json:"uri"`
	Cursor string `json:"cursor,omitempty"`
}

// ReadDirectoryResult returns direct children inside a skill directory.
type ReadDirectoryResult struct {
	mcp.ResultBase
	mcp.Cacheable
	Contents   []*mcp.Resource `json:"contents"`
	NextCursor string          `json:"nextCursor,omitempty"`
}

type embeddedSkillFile struct {
	uri      string
	name     string
	mimeType string
	size     int64
	digest   string
	data     []byte
}

type skillCatalog struct {
	entries []SkillEntry
	byURI   map[string]SkillEntry
	files   map[string]embeddedSkillFile
	dirs    map[string][]*mcp.Resource
}

func registerSkills(srv *mcp.Server) error {
	cat, err := loadEmbeddedSkills(skills.FS)
	if err != nil {
		return err
	}

	for _, uri := range sortedKeys(cat.files) {
		file := cat.files[uri]
		f := file
		res := &mcp.Resource{
			URI:      f.uri,
			Name:     f.name,
			MIMEType: f.mimeType,
			Size:     f.size,
		}
		if entry, ok := cat.byURI[f.uri]; ok {
			if desc, _ := entry.Frontmatter["description"].(string); desc != "" {
				res.Description = desc
			}
			if skillName, _ := entry.Frontmatter["name"].(string); skillName != "" {
				res.Title = skillName + " Agent Skill"
			}
		}
		srv.AddResource(res, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			if req == nil || req.Params == nil || req.Params.URI != f.uri {
				uri := ""
				if req != nil && req.Params != nil {
					uri = req.Params.URI
				}
				return nil, mcp.ResourceNotFoundError(uri)
			}
			rc := &mcp.ResourceContents{
				URI:      f.uri,
				MIMEType: f.mimeType,
			}
			if utf8.Valid(f.data) {
				rc.Text = string(f.data)
			} else {
				rc.Blob = append([]byte(nil), f.data...)
			}
			return &mcp.ReadResourceResult{
				Cacheable: mcp.Cacheable{
					TTLMs:      skillCacheTTLMs,
					CacheScope: "public",
				},
				Contents: []*mcp.ResourceContents{rc},
			}, nil
		})
	}

	if err := mcp.AddReceivingCustomMethod(srv, "skills/list",
		func(_ context.Context, _ *mcp.ServerSession, _ *ListSkillsParams) (*ListSkillsResult, error) {
			return &ListSkillsResult{
				Cacheable: mcp.Cacheable{
					TTLMs:      skillCacheTTLMs,
					CacheScope: "public",
				},
				Skills: cat.entries,
			}, nil
		}); err != nil {
		return fmt.Errorf("register skills/list: %w", err)
	}

	if err := mcp.AddReceivingCustomMethod(srv, "skills/get",
		func(_ context.Context, _ *mcp.ServerSession, params *GetSkillParams) (*GetSkillResult, error) {
			uri := ""
			if params != nil {
				uri = params.URI
			}
			entry, ok := cat.byURI[uri]
			if !ok {
				return nil, mcp.ResourceNotFoundError(uri)
			}
			return &GetSkillResult{
				Cacheable: mcp.Cacheable{
					TTLMs:      skillCacheTTLMs,
					CacheScope: "public",
				},
				Skill: entry,
			}, nil
		}); err != nil {
		return fmt.Errorf("register skills/get: %w", err)
	}

	if err := mcp.AddReceivingCustomMethod(srv, "resources/directory/read",
		func(_ context.Context, _ *mcp.ServerSession, params *ReadDirectoryParams) (*ReadDirectoryResult, error) {
			uri := ""
			if params != nil {
				uri = strings.TrimRight(params.URI, "/")
			}
			contents, ok := cat.dirs[uri]
			if !ok {
				return nil, mcp.ResourceNotFoundError(uri)
			}
			return &ReadDirectoryResult{
				Cacheable: mcp.Cacheable{
					TTLMs:      skillCacheTTLMs,
					CacheScope: "public",
				},
				Contents: contents,
			}, nil
		}); err != nil {
		return fmt.Errorf("register resources/directory/read: %w", err)
	}

	return nil
}

func loadEmbeddedSkills(fsys fs.FS) (skillCatalog, error) {
	cat := skillCatalog{
		byURI: make(map[string]SkillEntry),
		files: make(map[string]embeddedSkillFile),
		dirs:  make(map[string][]*mcp.Resource),
	}

	topEntries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return cat, fmt.Errorf("read embedded skills root: %w", err)
	}

	sort.Slice(topEntries, func(i, j int) bool {
		return topEntries[i].Name() < topEntries[j].Name()
	})

	dirSeen := make(map[string]map[string]struct{})
	addDirChild := func(dirURI string, child *mcp.Resource) {
		if _, ok := dirSeen[dirURI]; !ok {
			dirSeen[dirURI] = make(map[string]struct{})
		}
		if _, dup := dirSeen[dirURI][child.URI]; dup {
			return
		}
		dirSeen[dirURI][child.URI] = struct{}{}
		cat.dirs[dirURI] = append(cat.dirs[dirURI], child)
	}

	for _, top := range topEntries {
		if !top.IsDir() {
			continue
		}
		skillDir := top.Name()
		skillMDPath := path.Join(skillDir, "SKILL.md")
		skillMDBytes, err := fs.ReadFile(fsys, skillMDPath)
		if err != nil {
			continue
		}

		fm, err := parseSkillFrontmatter(skillMDBytes)
		if err != nil {
			return cat, fmt.Errorf("parse %s frontmatter: %w", skillMDPath, err)
		}
		fmName, _ := fm["name"].(string)
		if fmName == "" {
			return cat, fmt.Errorf("%s missing frontmatter name", skillMDPath)
		}
		if fmName != skillDir {
			return cat, fmt.Errorf("%s frontmatter name %q must match directory %q", skillMDPath, fmName, skillDir)
		}
		fmDesc, _ := fm["description"].(string)
		if fmDesc == "" {
			return cat, fmt.Errorf("%s missing frontmatter description", skillMDPath)
		}

		var relFiles []string
		err = fs.WalkDir(fsys, skillDir, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			rel := strings.TrimPrefix(p, skillDir)
			rel = strings.TrimPrefix(rel, "/")
			if d.IsDir() {
				if rel != "" {
					parentRel := path.Dir(rel)
					parentURI := skillScheme + skillDir
					if parentRel != "." {
						parentURI += "/" + parentRel
					}
					addDirChild(parentURI, &mcp.Resource{
						URI:      skillScheme + p,
						Name:     d.Name(),
						MIMEType: "inode/directory",
					})
				}
				return nil
			}
			relFiles = append(relFiles, rel)
			return nil
		})
		if err != nil {
			return cat, fmt.Errorf("walk skill %q: %w", skillDir, err)
		}
		sort.Strings(relFiles)

		manifest := make([]SkillResource, 0, len(relFiles))
		for _, rel := range relFiles {
			fullPath := path.Join(skillDir, rel)
			raw, rerr := fs.ReadFile(fsys, fullPath)
			if rerr != nil {
				return cat, fmt.Errorf("read %s: %w", fullPath, rerr)
			}
			sum := sha256.Sum256(raw)
			uri := skillScheme + fullPath
			mimeType := detectSkillMIME(fullPath)
			f := embeddedSkillFile{
				uri:      uri,
				name:     path.Base(fullPath),
				mimeType: mimeType,
				size:     int64(len(raw)),
				digest:   "sha256:" + hex.EncodeToString(sum[:]),
				data:     raw,
			}
			cat.files[uri] = f
			manifest = append(manifest, SkillResource{
				URI:    f.uri,
				Digest: f.digest,
				Size:   f.size,
			})

			parentRel := path.Dir(rel)
			parentURI := skillScheme + skillDir
			if parentRel != "." {
				parentURI += "/" + parentRel
			}
			addDirChild(parentURI, &mcp.Resource{
				URI:      f.uri,
				Name:     f.name,
				MIMEType: f.mimeType,
				Size:     f.size,
			})
		}

		entry := SkillEntry{
			URI:         skillScheme + skillMDPath,
			Frontmatter: fm,
			Resources:   manifest,
		}
		cat.entries = append(cat.entries, entry)
		cat.byURI[entry.URI] = entry
	}

	if len(cat.entries) == 0 {
		return cat, errors.New("no embedded skills found")
	}

	for _, contents := range cat.dirs {
		sort.Slice(contents, func(i, j int) bool {
			return contents[i].URI < contents[j].URI
		})
	}

	return cat, nil
}

func parseSkillFrontmatter(raw []byte) (map[string]any, error) {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return nil, errors.New("missing opening YAML frontmatter delimiter")
	}
	rest := text[len("---\n"):]
	endIdx := strings.Index(rest, "\n---\n")
	if endIdx < 0 {
		if strings.HasSuffix(rest, "\n---") {
			endIdx = len(rest) - len("\n---")
		} else {
			return nil, errors.New("missing closing YAML frontmatter delimiter")
		}
	}

	fm := make(map[string]any)
	for _, line := range strings.Split(rest[:endIdx], "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, val, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if len(val) >= 2 {
			if (val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'') {
				val = val[1 : len(val)-1]
			}
		}
		fm[key] = val
	}
	return fm, nil
}

func detectSkillMIME(p string) string {
	ext := strings.ToLower(path.Ext(p))
	switch ext {
	case ".md", ".markdown":
		return "text/markdown"
	case ".json":
		return "application/json"
	case ".txt":
		return "text/plain"
	case ".yaml", ".yml":
		return "application/yaml"
	default:
		if mt := mime.TypeByExtension(ext); mt != "" {
			return mt
		}
		return "application/octet-stream"
	}
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
