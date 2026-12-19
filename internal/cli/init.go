package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/spf13/cobra"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/skills"
)

const (
	clientClaudeCode    = "claude-code"
	clientClaudeDesktop = "claude-desktop"
	clientOpenCode      = "opencode"
	clientCursor        = "cursor"
	clientCodex         = "codex"
	clientMCPJSON       = "mcp-json"
	clientConfigTOML    = "config-toml"
)

var validClients = []string{
	clientClaudeCode,
	clientClaudeDesktop,
	clientOpenCode,
	clientCursor,
	clientCodex,
	clientMCPJSON,
	clientConfigTOML,
}

func newInitCmd(flags *PersistentFlags) *cobra.Command {
	var (
		client    string
		transport string
		recipe    string
		skill     bool
		serverURL string
		output    string
		write     bool
		force     bool
		doctor    bool
	)

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Generate secret-free MCP client configs, config.toml, Agent Skill files, or hook/CI recipes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			clientChanged := cmd.Flags().Changed("client")
			recipeChanged := cmd.Flags().Changed("recipe")
			transportChanged := cmd.Flags().Changed("transport")
			client = strings.ToLower(strings.TrimSpace(client))
			recipe = strings.ToLower(strings.TrimSpace(recipe))
			transport = strings.ToLower(strings.TrimSpace(transport))

			if skill && clientChanged {
				return errors.New("cannot combine --skill with --client")
			}
			if skill && (recipeChanged || recipe != "") {
				return errors.New("cannot combine --skill with --recipe")
			}
			if skill {
				if transportChanged && transport != "stdio" {
					return errors.New("--transport cannot be combined with --skill")
				}
				return runInitSkill(cmd, flags, output, write, force, doctor)
			}
			if clientChanged && (recipeChanged || recipe != "") {
				return errors.New("cannot combine --client with --recipe")
			}
			if recipe == "" && client == "" {
				client = clientMCPJSON
			}
			if recipe != "" {
				if transportChanged && transport != "stdio" {
					return errors.New("--transport cannot be combined with --recipe")
				}
				return runInitRecipe(cmd, flags, recipe, output, write, force, doctor)
			}

			if !slices.Contains(validClients, client) {
				return fmt.Errorf("unknown client %q (expected one of %s)", client, strings.Join(validClients, ", "))
			}
			switch transport {
			case "", "stdio":
				transport = "stdio"
			case "http":
				if client == clientConfigTOML {
					return errors.New("--transport http does not apply to --client config-toml")
				}
			default:
				return fmt.Errorf("invalid transport %q (expected stdio or http)", transport)
			}

			baseURL, err := resolveNonSecretBaseURL(flags)
			if err != nil {
				return err
			}
			cleanServerURL, err := sanitizeHTTPServerURL(serverURL)
			if err != nil {
				return err
			}

			if write {
				if err := writeInitClient(client, transport, baseURL, cleanServerURL, output, force); err != nil {
					return err
				}
			} else {
				content, err := renderInitClient(client, transport, baseURL, cleanServerURL)
				if err != nil {
					return err
				}
				if _, err := fmt.Fprint(cmd.OutOrStdout(), content); err != nil {
					return err
				}
			}

			return maybeRunInitDoctor(cmd, flags, doctor)
		},
	}

	f := cmd.Flags()
	f.StringVar(&client, "client", "", "Target client or config: claude-code, claude-desktop, opencode, cursor, codex, mcp-json, config-toml")
	f.StringVar(&transport, "transport", "stdio", "MCP transport for client configs: stdio or http")
	f.StringVar(&recipe, "recipe", "", "Emit a hook or CI template instead of client config: pre-tool-use, pre-commit, github-actions")
	f.BoolVar(&skill, "skill", false, "Emit SKILL.md to stdout or install the bundled what-if Agent Skill directory (.agents/skills/what-if with --write)")
	f.StringVar(&serverURL, "server-url", "http://127.0.0.1:8790/_/mcp", "Streamable HTTP MCP URL used when --transport=http")
	f.StringVar(&output, "output", "", "Override destination file or skill directory path when --write is set")
	f.BoolVar(&write, "write", false, "Atomically write or merge into the target config file or skill directory (with 0600 .bak backup)")
	f.BoolVar(&force, "force", false, "Allow overwriting existing skill/non-JSON files or replacing an existing codex entry when --write is set")
	f.BoolVar(&doctor, "doctor", false, "Run environment health checks on stderr after generating output")
	return cmd
}

type embeddedSkillFile struct {
	relPath string
	data    []byte
}

func runInitSkill(cmd *cobra.Command, flags *PersistentFlags, output string, write, force, doctor bool) error {
	if !write {
		data, err := fs.ReadFile(skills.FS, path.Join("what-if", "SKILL.md"))
		if err != nil {
			return fmt.Errorf("read embedded SKILL.md: %w", err)
		}
		if _, err := cmd.OutOrStdout().Write(data); err != nil {
			return err
		}
		return maybeRunInitDoctor(cmd, flags, doctor)
	}

	targetDir := strings.TrimSpace(output)
	if targetDir == "" {
		targetDir = filepath.Join(".", ".agents", "skills", "what-if")
	}
	if info, err := os.Lstat(targetDir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to write into symlink skill directory %s", targetDir)
		}
		if !info.IsDir() {
			return fmt.Errorf("skill output path %s exists and is not a directory", targetDir)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check skill output path %s: %w", targetDir, err)
	}

	var files []embeddedSkillFile
	const rootDir = "what-if"
	err := fs.WalkDir(skills.FS, rootDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		raw, rerr := fs.ReadFile(skills.FS, p)
		if rerr != nil {
			return rerr
		}
		rel := strings.TrimPrefix(p, rootDir+"/")
		files = append(files, embeddedSkillFile{relPath: rel, data: raw})
		return nil
	})
	if err != nil {
		return fmt.Errorf("read embedded skill files: %w", err)
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].relPath < files[j].relPath
	})

	// Pre-flight parent directories, destinations, symlinks, and .bak targets before mutating disk.
	cleanTarget := filepath.Clean(targetDir)
	for _, f := range files {
		dstPath := filepath.Join(cleanTarget, filepath.FromSlash(f.relPath))
		for parent := filepath.Dir(dstPath); parent != cleanTarget && parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
			pinfo, perr := os.Lstat(parent)
			if perr == nil {
				if pinfo.Mode()&os.ModeSymlink != 0 {
					return fmt.Errorf("refusing to traverse symlink directory %s", parent)
				}
				if !pinfo.IsDir() {
					return fmt.Errorf("skill parent path %s exists and is not a directory", parent)
				}
			} else if !errors.Is(perr, os.ErrNotExist) {
				return fmt.Errorf("check skill parent path %s: %w", parent, perr)
			}
		}

		info, serr := os.Lstat(dstPath)
		if serr == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("refusing to overwrite symlink %s", dstPath)
			}
			if info.IsDir() {
				return fmt.Errorf("refusing to overwrite directory %s with skill file", dstPath)
			}
			if !force {
				return fmt.Errorf("refusing to overwrite existing %s without --force", dstPath)
			}
			bakPath := dstPath + ".bak"
			if binfo, berr := os.Lstat(bakPath); berr == nil {
				if binfo.Mode()&os.ModeSymlink != 0 {
					return fmt.Errorf("refusing to overwrite backup symlink %s", bakPath)
				}
				if binfo.IsDir() {
					return fmt.Errorf("refusing to overwrite backup directory %s", bakPath)
				}
			} else if !errors.Is(berr, os.ErrNotExist) {
				return fmt.Errorf("check backup path %s: %w", bakPath, berr)
			}
		} else if !errors.Is(serr, os.ErrNotExist) {
			return fmt.Errorf("check existing %s: %w", dstPath, serr)
		}
	}

	for _, f := range files {
		dstPath := filepath.Join(targetDir, filepath.FromSlash(f.relPath))
		if err := writeNewOrForcedFile(dstPath, f.data, 0o644, force); err != nil {
			return err
		}
	}
	return maybeRunInitDoctor(cmd, flags, doctor)
}

func runInitRecipe(cmd *cobra.Command, flags *PersistentFlags, recipe, output string, write, force, doctor bool) error {
	content, err := renderRecipe(recipe)
	if err != nil {
		return err
	}
	if write {
		targetPath := strings.TrimSpace(output)
		if targetPath == "" {
			targetPath, err = defaultRecipePath(recipe)
			if err != nil {
				return err
			}
		}
		mode := os.FileMode(0o644)
		if recipe == recipePreToolUse {
			mode = 0o755
		}
		if err := writeNewOrForcedFile(targetPath, []byte(content), mode, force); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprint(cmd.OutOrStdout(), content); err != nil {
			return err
		}
	}
	return maybeRunInitDoctor(cmd, flags, doctor)
}

func maybeRunInitDoctor(cmd *cobra.Command, flags *PersistentFlags, doctor bool) error {
	if !doctor {
		return nil
	}
	report := runDoctor(cmd.Context(), flags)
	renderDoctorReport(cmd.ErrOrStderr(), report)
	if !report.OK {
		return &ExitError{Code: 1, Err: errors.New("doctor checks reported failures")}
	}
	return nil
}

func resolveNonSecretBaseURL(flags *PersistentFlags) (string, error) {
	if flags != nil && strings.TrimSpace(flags.BaseURL) != "" {
		return stripURLUserinfo(flags.BaseURL)
	}
	if v := strings.TrimSpace(os.Getenv("WHAT_IF_BASE_URL")); v != "" {
		return stripURLUserinfo(v)
	}
	if flags != nil && (strings.TrimSpace(flags.Config) != "" || strings.TrimSpace(os.Getenv("WHAT_IF_CONFIG")) != "") {
		cfg, err := config.Load(flags.Config)
		if err != nil {
			return "", err
		}
		return stripURLUserinfo(cfg.BaseURL)
	}
	if defPath := config.DefaultConfigPath(); defPath != "" {
		if info, err := os.Stat(defPath); err == nil && !info.IsDir() {
			if cfg, err := config.Load(defPath); err == nil {
				return stripURLUserinfo(cfg.BaseURL)
			}
		}
	}
	return config.DefaultBaseURL, nil
}

func stripURLUserinfo(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return config.DefaultBaseURL, nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("invalid base URL %q: expected http or https URL with host", raw)
	}
	u.User = nil
	return strings.TrimRight(u.String(), "/"), nil
}

func sanitizeHTTPServerURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("invalid --server-url %q: expected http or https URL with host", raw)
	}
	u.User = nil
	return u.String(), nil
}

func renderInitClient(client, transport, baseURL, serverURL string) (string, error) {
	switch client {
	case clientConfigTOML:
		return renderStarterConfigTOML(baseURL), nil
	case clientCodex:
		return renderCodexTOMLSnippet(transport, baseURL, serverURL), nil
	case clientOpenCode:
		doc := map[string]any{
			"$schema": "https://opencode.ai/config.json",
			"mcp": map[string]any{
				"what-if": openCodeServerEntry(transport, baseURL, serverURL),
			},
		}
		return marshalPrettyJSON(doc)
	case clientClaudeCode, clientClaudeDesktop, clientCursor, clientMCPJSON:
		doc := map[string]any{
			"mcpServers": map[string]any{
				"what-if": mcpServersEntry(transport, baseURL, serverURL),
			},
		}
		return marshalPrettyJSON(doc)
	default:
		return "", fmt.Errorf("unsupported client %q", client)
	}
}

func mcpServersEntry(transport, baseURL, serverURL string) map[string]any {
	if transport == "http" {
		return map[string]any{
			"type": "http",
			"url":  serverURL,
			"headers": map[string]string{
				"Authorization": "Bearer ${WHAT_IF_SERVER_TOKEN}",
			},
		}
	}
	return map[string]any{
		"command": "what-if",
		"args":    []string{"mcp"},
		"env": map[string]string{
			"WHAT_IF_BASE_URL": baseURL,
			"WHAT_IF_API_KEY":  "${WHAT_IF_API_KEY}",
		},
	}
}

func openCodeServerEntry(transport, baseURL, serverURL string) map[string]any {
	if transport == "http" {
		return map[string]any{
			"type": "remote",
			"url":  serverURL,
			"headers": map[string]string{
				"Authorization": "Bearer {env:WHAT_IF_SERVER_TOKEN}",
			},
			"enabled": true,
		}
	}
	return map[string]any{
		"type":    "local",
		"command": []string{"what-if", "mcp"},
		"environment": map[string]string{
			"WHAT_IF_BASE_URL": baseURL,
			"WHAT_IF_API_KEY":  "{env:WHAT_IF_API_KEY}",
		},
		"enabled": true,
	}
}

func renderCodexTOMLSnippet(transport, baseURL, serverURL string) string {
	if transport == "http" {
		return fmt.Sprintf("[mcp_servers.what-if]\nurl = %s\nbearer_token_env_var = \"WHAT_IF_SERVER_TOKEN\"\n",
			strconv.Quote(serverURL),
		)
	}
	return fmt.Sprintf("[mcp_servers.what-if]\ncommand = \"what-if\"\nargs = [\"mcp\"]\nenv_vars = [\"WHAT_IF_API_KEY\"]\n\n[mcp_servers.what-if.env]\nWHAT_IF_BASE_URL = %s\n",
		strconv.Quote(baseURL),
	)
}

func renderStarterConfigTOML(baseURL string) string {
	return fmt.Sprintf(`# what-if starter configuration (secrets resolved via *_env, never hardcoded)
base_url = %s
api_key_env = "WHAT_IF_API_KEY"
wire = "auto"
min_confidence = 0.70

# [tiers.fast]
# model = "clef-flash"
# escalate_to = "accurate"
# escalate_min_margin = 0.15

# [tiers.accurate]
# model = "clef-27b"
# min_confidence = 0.75

# [quorums.deploy_gate]
# members = ["fast", "accurate"]
# min_agreement = "unanimous"
# max_jsd = 0.15

# pack_dirs = ["./.what-if/packs"]
# lock_packs = false

[cache]
enabled = false
ttl = "24h"
max_bytes = 268435456

[telemetry]
metrics_enabled = false
metrics_public = false

[audit]
# path = "./.what-if/decision-audit.jsonl"
include_text = false
`, strconv.Quote(baseURL))
}

func writeInitClient(client, transport, baseURL, serverURL, output string, force bool) error {
	targetPath := strings.TrimSpace(output)
	if targetPath == "" {
		var err error
		targetPath, err = defaultClientPath(client)
		if err != nil {
			return err
		}
	}

	switch client {
	case clientConfigTOML:
		content := renderStarterConfigTOML(baseURL)
		return writeNewOrForcedFile(targetPath, []byte(content), 0o600, force)
	case clientCodex:
		snippet := renderCodexTOMLSnippet(transport, baseURL, serverURL)
		return writeCodexTOML(targetPath, snippet, force)
	case clientOpenCode:
		return writeMergedJSONFile(targetPath, "mcp", openCodeServerEntry(transport, baseURL, serverURL), map[string]any{
			"$schema": "https://opencode.ai/config.json",
		})
	case clientClaudeCode, clientClaudeDesktop, clientCursor, clientMCPJSON:
		return writeMergedJSONFile(targetPath, "mcpServers", mcpServersEntry(transport, baseURL, serverURL), nil)
	default:
		return fmt.Errorf("unsupported client %q", client)
	}
}

func defaultClientPath(client string) (string, error) {
	switch client {
	case clientClaudeCode:
		return ".mcp.json", nil
	case clientCursor:
		return filepath.Join(".", ".cursor", "mcp.json"), nil
	case clientOpenCode:
		return "opencode.json", nil
	case clientMCPJSON:
		return "mcp.json", nil
	case clientConfigTOML:
		p := config.DefaultConfigPath()
		if p == "" {
			return "", errors.New("cannot determine default config path; specify --output")
		}
		return p, nil
	case clientCodex:
		home, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return "", errors.New("cannot determine home directory for codex config; specify --output")
		}
		return filepath.Join(home, ".codex", "config.toml"), nil
	case clientClaudeDesktop:
		return defaultClaudeDesktopConfigPath(runtime.GOOS, os.UserConfigDir, os.UserHomeDir)
	default:
		return "", fmt.Errorf("unsupported client %q", client)
	}
}

func defaultClaudeDesktopConfigPath(goos string, userConfigDir, userHomeDir func() (string, error)) (string, error) {
	if goos == "windows" && userConfigDir != nil {
		if dir, err := userConfigDir(); err == nil && strings.TrimSpace(dir) != "" {
			return filepath.Join(dir, "Claude", "claude_desktop_config.json"), nil
		}
	}
	if goos == "linux" {
		if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
			return filepath.Join(xdg, "Claude", "claude_desktop_config.json"), nil
		}
	}
	if userHomeDir == nil {
		return "", errors.New("cannot determine home directory for Claude Desktop config; specify --output")
	}
	home, err := userHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", errors.New("cannot determine home directory for Claude Desktop config; specify --output")
	}
	if goos == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json"), nil
	}
	return filepath.Join(home, ".config", "Claude", "claude_desktop_config.json"), nil
}

func writeMergedJSONFile(path, containerKey string, serverEntry, defaults map[string]any) error {
	if strings.EqualFold(filepath.Ext(path), ".jsonc") {
		return fmt.Errorf("refusing to modify JSONC file with comments: %s", path)
	}

	root := make(map[string]any)
	var origBytes []byte
	var existed bool

	raw, err := os.ReadFile(path)
	if err == nil {
		existed = true
		origBytes = raw
		if hasJSONComments(raw) {
			return fmt.Errorf("refusing to modify JSONC file with comments: %s", path)
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &root); err != nil {
				return fmt.Errorf("parse existing JSON config %s: %w", path, err)
			}
			if root == nil {
				root = make(map[string]any)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}

	for k, v := range defaults {
		if _, exists := root[k]; !exists {
			root[k] = v
		}
	}

	var servers map[string]any
	if existing, ok := root[containerKey]; ok && existing != nil {
		casted, ok := existing.(map[string]any)
		if !ok {
			return fmt.Errorf("%s in %s must be a JSON object", containerKey, path)
		}
		servers = casted
	} else {
		servers = make(map[string]any)
	}
	servers["what-if"] = serverEntry
	root[containerKey] = servers

	encoded, err := marshalPrettyJSON(root)
	if err != nil {
		return err
	}
	if existed {
		if err := writeAtomicFile(path+".bak", origBytes, 0o600); err != nil {
			return fmt.Errorf("write backup %s.bak: %w", path, err)
		}
	}
	return writeAtomicFile(path, []byte(encoded), 0o600)
}

func writeCodexTOML(path, snippet string, force bool) error {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return writeAtomicFile(path, []byte(snippet), 0o600)
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}

	var parsed map[string]any
	if _, err := toml.Decode(string(raw), &parsed); err != nil {
		return fmt.Errorf("parse existing TOML config %s: %w", path, err)
	}
	hasExisting := false
	if mcpServers, ok := parsed["mcp_servers"].(map[string]any); ok {
		if _, exists := mcpServers["what-if"]; exists {
			hasExisting = true
		}
	}
	if hasExisting && !force {
		return fmt.Errorf("%s already defines [mcp_servers.what-if]; re-run with --force to replace", path)
	}

	if err := writeAtomicFile(path+".bak", raw, 0o600); err != nil {
		return fmt.Errorf("write backup %s.bak: %w", path, err)
	}

	baseText := string(raw)
	if hasExisting {
		baseText = stripTOMLTablePrefix(baseText, "mcp_servers.what-if")
	}
	baseText = strings.TrimRight(baseText, "\r\n")
	if baseText != "" {
		baseText += "\n\n"
	}
	return writeAtomicFile(path, []byte(baseText+snippet), 0o600)
}

func stripTOMLTablePrefix(src, tablePrefix string) string {
	lines := strings.Split(src, "\n")
	out := make([]string, 0, len(lines))
	skip := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			header := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "["), "]"))
			header = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(header, "["), "]"))
			header = strings.ReplaceAll(header, `"`, "")
			skip = header == tablePrefix || strings.HasPrefix(header, tablePrefix+".")
		}
		if !skip {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func writeNewOrForcedFile(path string, data []byte, mode os.FileMode, force bool) error {
	orig, err := os.ReadFile(path)
	if err == nil {
		if !force {
			return fmt.Errorf("refusing to overwrite existing %s without --force", path)
		}
		if err := writeAtomicFile(path+".bak", orig, 0o600); err != nil {
			return fmt.Errorf("write backup %s.bak: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check existing %s: %w", path, err)
	}
	return writeAtomicFile(path, data, mode)
}

func writeAtomicFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".what-if-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

func hasJSONComments(data []byte) bool {
	inString := false
	escaped := false
	for i := 0; i < len(data); i++ {
		b := data[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if b == '\\' {
				escaped = true
				continue
			}
			if b == '"' {
				inString = false
			}
			continue
		}
		if b == '"' {
			inString = true
			continue
		}
		if b == '/' && i+1 < len(data) {
			if data[i+1] == '/' || data[i+1] == '*' {
				return true
			}
		}
	}
	return false
}

func marshalPrettyJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return buf.String(), nil
}
