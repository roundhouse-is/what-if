package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/skills"
)

func TestInitClientsZeroSecretsAndValidOutput(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const (
		apiSecret    = "secret-api-value-do-not-emit"
		serverSecret = "secret-server-token-do-not-emit"
		rhSecret     = "secret-rh-value-do-not-emit"
	)
	t.Setenv("WHAT_IF_API_KEY", apiSecret)
	t.Setenv("WHAT_IF_SERVER_TOKEN", serverSecret)
	t.Setenv("RH_KEY", rhSecret)
	t.Setenv("WHAT_IF_BASE_URL", "https://user:urlpass@decision.example.com:7700")

	jsonClients := []string{
		clientClaudeCode,
		clientClaudeDesktop,
		clientOpenCode,
		clientCursor,
		clientMCPJSON,
	}

	runInit := func(args ...string) (string, string, error) {
		cmd := NewRootCmd()
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(append([]string{"init"}, args...))
		err := cmd.Execute()
		return out.String(), errBuf.String(), err
	}

	for _, c := range jsonClients {
		for _, tr := range []string{"stdio", "http"} {
			t.Run(c+"_"+tr, func(t *testing.T) {
				out, errOut, err := runInit(
					"--client", c,
					"--transport", tr,
					"--server-url", "https://u:srvpass@mcp.example.com/_/mcp",
				)
				if err != nil {
					t.Fatalf("init %s %s failed: %v\nerr=%s", c, tr, err, errOut)
				}
				for _, secret := range []string{apiSecret, serverSecret, rhSecret, "urlpass", "srvpass"} {
					if strings.Contains(out, secret) {
						t.Fatalf("init %s %s leaked secret %q in output:\n%s", c, tr, secret, out)
					}
				}
				var parsed map[string]any
				if err := json.Unmarshal([]byte(out), &parsed); err != nil {
					t.Fatalf("output is not valid JSON for %s %s: %v\n%s", c, tr, err, out)
				}
				if c == clientOpenCode {
					mcpMap, ok := parsed["mcp"].(map[string]any)
					if !ok || mcpMap["what-if"] == nil {
						t.Fatalf("expected opencode mcp.what-if key, got %v", parsed)
					}
				} else {
					srvMap, ok := parsed["mcpServers"].(map[string]any)
					if !ok || srvMap["what-if"] == nil {
						t.Fatalf("expected mcpServers.what-if key for %s, got %v", c, parsed)
					}
				}
				if !strings.Contains(out, "WHAT_IF_") {
					t.Fatalf("expected env var reference in %s %s output:\n%s", c, tr, out)
				}
			})
		}
	}

	// Codex TOML valid for stdio and http.
	for _, tr := range []string{"stdio", "http"} {
		out, _, err := runInit("--client", clientCodex, "--transport", tr)
		if err != nil {
			t.Fatalf("init codex %s failed: %v", tr, err)
		}
		var doc map[string]any
		if _, err := toml.Decode(out, &doc); err != nil {
			t.Fatalf("invalid codex TOML (%s): %v\n%s", tr, err, out)
		}
		if strings.Contains(out, apiSecret) || strings.Contains(out, serverSecret) {
			t.Fatalf("codex output leaked secret:\n%s", out)
		}
	}

	// Starter config-toml round-trips through config.Load.
	tomlOut, _, err := runInit("--client", clientConfigTOML)
	if err != nil {
		t.Fatalf("init config-toml failed: %v", err)
	}
	for _, secret := range []string{apiSecret, serverSecret, "urlpass"} {
		if strings.Contains(tomlOut, secret) {
			t.Fatalf("config-toml leaked secret %q:\n%s", secret, tomlOut)
		}
	}
	cfgFile := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfgFile, []byte(tomlOut), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WHAT_IF_BASE_URL", "")
	loaded, err := config.Load(cfgFile)
	if err != nil {
		t.Fatalf("generated config-toml failed config.Load: %v\n%s", err, tomlOut)
	}
	if loaded.BaseURL != "https://decision.example.com:7700" {
		t.Fatalf("unexpected BaseURL loaded from generated config-toml: %q", loaded.BaseURL)
	}
}

func TestInitWriteMergeAtomicBackupAndJSONCRefusal(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()

	// 1. Existing JSON host file preserves sibling servers and creates 0600 .bak.
	mcpPath := filepath.Join(dir, "mcp.json")
	origJSON := "{\n  \"mcpServers\": {\n    \"other-srv\": {\n      \"command\": \"other\",\n      \"args\": [\"serve\"]\n    }\n  }\n}\n"
	if err := os.WriteFile(mcpPath, []byte(origJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := NewRootCmd()
	cmd.SetArgs([]string{"init", "--client", clientMCPJSON, "--write", "--output", mcpPath})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("init --write JSON merge failed: %v", err)
	}

	mergedBytes, err := os.ReadFile(mcpPath)
	if err != nil {
		t.Fatal(err)
	}
	var merged map[string]map[string]any
	if err := json.Unmarshal(mergedBytes, &merged); err != nil {
		t.Fatalf("merged file invalid JSON: %v", err)
	}
	if merged["mcpServers"]["other-srv"] == nil || merged["mcpServers"]["what-if"] == nil {
		t.Fatalf("expected both other-srv and what-if preserved: %v", merged)
	}
	bakBytes, err := os.ReadFile(mcpPath + ".bak")
	if err != nil || string(bakBytes) != origJSON {
		t.Fatalf("backup mismatch: err=%v bak=%q", err, string(bakBytes))
	}
	bakInfo, err := os.Stat(mcpPath + ".bak")
	if err != nil || (runtime.GOOS != "windows" && bakInfo.Mode().Perm() != 0o600) {
		t.Fatalf("expected 0600 backup permissions, got %v err=%v", bakInfo.Mode().Perm(), err)
	}

	// 2. Mutation test: JSON file containing // comments (JSONC) must be refused untouched.
	jsoncPath := filepath.Join(dir, "opencode.json")
	origJSONC := "{\n  // keep user comment intact\n  \"mcp\": {}\n}\n"
	if err := os.WriteFile(jsoncPath, []byte(origJSONC), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd2 := NewRootCmd()
	cmd2.SetArgs([]string{"init", "--client", clientOpenCode, "--write", "--output", jsoncPath})
	if err := cmd2.Execute(); err == nil || !strings.Contains(err.Error(), "JSONC") {
		t.Fatalf("expected JSONC comment refusal error, got %v", err)
	}
	afterJSONC, err := os.ReadFile(jsoncPath)
	if err != nil || string(afterJSONC) != origJSONC {
		t.Fatalf("JSONC file was unexpectedly modified: %q", string(afterJSONC))
	}

	// 3. OpenCode --write with HTTPS URL containing "https://" string literal (not a comment!) succeeds cleanly.
	validURLJSON := filepath.Join(dir, "opencode-valid.json")
	if err := os.WriteFile(validURLJSON, []byte(`{"mcp":{"existing":{"type":"remote","url":"https://other.example.com"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd3 := NewRootCmd()
	cmd3.SetArgs([]string{"init", "--client", clientOpenCode, "--transport", "http", "--write", "--output", validURLJSON})
	if err := cmd3.Execute(); err != nil {
		t.Fatalf("valid URL JSON should not trigger false comment refusal: %v", err)
	}

	// 4. Codex TOML preserves comments, refuses duplicate without --force, replaces cleanly with --force.
	codexPath := filepath.Join(dir, "codex.toml")
	if err := os.WriteFile(codexPath, []byte("# existing codex settings\nmodel = \"o3\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd4 := NewRootCmd()
	cmd4.SetArgs([]string{"init", "--client", clientCodex, "--write", "--output", codexPath})
	if err := cmd4.Execute(); err != nil {
		t.Fatalf("codex initial append failed: %v", err)
	}
	cmd5 := NewRootCmd()
	cmd5.SetArgs([]string{"init", "--client", clientCodex, "--write", "--output", codexPath})
	if err := cmd5.Execute(); err == nil {
		t.Fatal("expected codex overwrite without --force to fail")
	}
	cmd6 := NewRootCmd()
	cmd6.SetArgs([]string{"init", "--client", clientCodex, "--transport", "http", "--write", "--force", "--output", codexPath})
	if err := cmd6.Execute(); err != nil {
		t.Fatalf("codex --force replace failed: %v", err)
	}
	codexFinal, _ := os.ReadFile(codexPath)
	if !strings.Contains(string(codexFinal), "# existing codex settings") || !strings.Contains(string(codexFinal), "bearer_token_env_var") {
		t.Fatalf("unexpected codex TOML after --force replace:\n%s", string(codexFinal))
	}
}

func TestInitDoctorStreamIsolationAndRecipes(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"clef-flash","caps":{"decision":true}}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte("base_url = \""+upstream.URL+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// --doctor outputs purely to stderr so stdout stays valid parseable JSON.
	cmd := NewRootCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--config", cfgPath, "init", "--client", clientMCPJSON, "--doctor"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("init --doctor failed: %v\nerr=%s", err, errBuf.String())
	}
	var parsed map[string]any
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("stdout must be pure JSON with --doctor set: %v\n%s", err, out.String())
	}
	if !strings.Contains(errBuf.String(), "upstream") || !strings.Contains(errBuf.String(), "reachable") {
		t.Fatalf("expected doctor status on stderr, got:\n%s", errBuf.String())
	}

	// Unreachable upstream causes --doctor to exit 1 while still writing valid JSON to stdout.
	badCfgPath := filepath.Join(dir, "bad.toml")
	if err := os.WriteFile(badCfgPath, []byte("base_url = \"http://127.0.0.1:1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	badCmd := NewRootCmd()
	var badOut, badErr bytes.Buffer
	badCmd.SetOut(&badOut)
	badCmd.SetErr(&badErr)
	badCmd.SetArgs([]string{"--config", badCfgPath, "init", "--client", clientMCPJSON, "--doctor"})
	err := badCmd.Execute()
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 1 {
		t.Fatalf("expected ExitError(1) when doctor fails, got %v", err)
	}
	if !json.Valid(badOut.Bytes()) {
		t.Fatalf("stdout should remain valid JSON even when doctor fails: %s", badOut.String())
	}

	// Recipes: emit all 3, validate pre-tool-use with bash -n, check --write 0755 permissions, check --client/--recipe exclusion.
	for _, r := range validRecipeNames() {
		rcmd := NewRootCmd()
		var rout bytes.Buffer
		rcmd.SetOut(&rout)
		rcmd.SetArgs([]string{"init", "--recipe", r})
		if err := rcmd.Execute(); err != nil {
			t.Fatalf("init --recipe %s failed: %v", r, err)
		}
		text := rout.String()
		if strings.Contains(text, "\xe2\x80\x94") || strings.Contains(text, "\xe2\x80\x93") {
			t.Fatalf("recipe %s contains forbidden em/en-dash", r)
		}
		if r == recipePreToolUse {
			scriptPath := filepath.Join(dir, "pre-tool-use.sh")
			wcmd := NewRootCmd()
			wcmd.SetArgs([]string{"init", "--recipe", r, "--write", "--output", scriptPath})
			if err := wcmd.Execute(); err != nil {
				t.Fatalf("write pre-tool-use failed: %v", err)
			}
			st, err := os.Stat(scriptPath)
			if err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o755) {
				t.Fatalf("expected 0755 on written pre-tool-use.sh, got %v err=%v", st.Mode().Perm(), err)
			}
			if bashPath, lookErr := exec.LookPath("bash"); lookErr == nil {
				check := exec.Command(bashPath, "-n", scriptPath)
				if out, berr := check.CombinedOutput(); berr != nil {
					t.Fatalf("bash -n %s failed: %v\n%s", scriptPath, berr, string(out))
				}
			}
		}
	}

	confCmd := NewRootCmd()
	confCmd.SetArgs([]string{"init", "--client", clientMCPJSON, "--recipe", recipePreToolUse})
	if err := confCmd.Execute(); err == nil {
		t.Fatal("expected error combining --client and --recipe")
	}
}

func TestInitSkillStdoutWriteForceAndConflicts(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const (
		apiSecret    = "secret-api-skill-do-not-emit"
		serverSecret = "secret-server-skill-do-not-emit"
	)
	t.Setenv("WHAT_IF_API_KEY", apiSecret)
	t.Setenv("WHAT_IF_SERVER_TOKEN", serverSecret)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"clef-flash","caps":{"decision":true}}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte("base_url = \""+upstream.URL+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	wantSkillMD, err := fs.ReadFile(skills.FS, "what-if/SKILL.md")
	if err != nil {
		t.Fatalf("read embedded SKILL.md: %v", err)
	}

	// 1. stdout emits exact SKILL.md, zero secrets, and isolates --doctor output to stderr.
	cmd := NewRootCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--config", cfgPath, "init", "--skill", "--doctor"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("init --skill --doctor failed: %v\nstderr=%s", err, errBuf.String())
	}
	if out.String() != string(wantSkillMD) {
		t.Fatalf("stdout mismatch for init --skill")
	}
	for _, secret := range []string{apiSecret, serverSecret} {
		if strings.Contains(out.String(), secret) || strings.Contains(errBuf.String(), secret) {
			t.Fatalf("init --skill leaked secret %q", secret)
		}
	}
	if !strings.Contains(errBuf.String(), "upstream") || !strings.Contains(errBuf.String(), "reachable") {
		t.Fatalf("expected doctor output on stderr, got:\n%s", errBuf.String())
	}

	// 2. --write --output installs full embedded skill tree with 0644 permissions.
	targetDir := filepath.Join(dir, "custom", "what-if")
	wcmd := NewRootCmd()
	wcmd.SetArgs([]string{"init", "--skill", "--write", "--output", targetDir})
	if err := wcmd.Execute(); err != nil {
		t.Fatalf("init --skill --write failed: %v", err)
	}
	wantRelFiles := []string{
		"SKILL.md",
		filepath.Join("references", "cli-workflows.md"),
		filepath.Join("references", "packs-and-quorums.md"),
	}
	for _, rel := range wantRelFiles {
		wantData, rerr := fs.ReadFile(skills.FS, "what-if/"+filepath.ToSlash(rel))
		if rerr != nil {
			t.Fatalf("read embedded %s: %v", rel, rerr)
		}
		gotPath := filepath.Join(targetDir, rel)
		gotData, rerr := os.ReadFile(gotPath)
		if rerr != nil {
			t.Fatalf("read installed %s: %v", gotPath, rerr)
		}
		if !bytes.Equal(gotData, wantData) {
			t.Fatalf("content mismatch for %s", rel)
		}
		info, serr := os.Stat(gotPath)
		if serr != nil {
			t.Fatalf("stat %s: %v", gotPath, serr)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o644 {
			t.Fatalf("expected 0644 on %s, got %v", gotPath, info.Mode().Perm())
		}
	}

	// Default install path writes the full embedded tree to .agents/skills/what-if relative to CWD.
	defaultWork := t.TempDir()
	t.Chdir(defaultWork)
	dcmd := NewRootCmd()
	dcmd.SetArgs([]string{"init", "--skill", "--write"})
	if err := dcmd.Execute(); err != nil {
		t.Fatalf("init --skill --write (default path) failed: %v", err)
	}
	for _, rel := range wantRelFiles {
		wantData, rerr := fs.ReadFile(skills.FS, "what-if/"+filepath.ToSlash(rel))
		if rerr != nil {
			t.Fatalf("read embedded %s: %v", rel, rerr)
		}
		defaultPath := filepath.Join(defaultWork, ".agents", "skills", "what-if", rel)
		gotDefault, rerr := os.ReadFile(defaultPath)
		if rerr != nil || !bytes.Equal(gotDefault, wantData) {
			t.Fatalf("default skill install mismatch for %s: err=%v", rel, rerr)
		}
	}

	// 3. All-or-nothing refusal when any target file already exists without --force.
	partialDir := filepath.Join(dir, "partial")
	existingRef := filepath.Join(partialDir, "references", "cli-workflows.md")
	if err := os.MkdirAll(filepath.Dir(existingRef), 0o755); err != nil {
		t.Fatal(err)
	}
	origRef := []byte("custom user reference\n")
	if err := os.WriteFile(existingRef, origRef, 0o644); err != nil {
		t.Fatal(err)
	}
	pcmd := NewRootCmd()
	pcmd.SetArgs([]string{"init", "--skill", "--write", "--output", partialDir})
	if err := pcmd.Execute(); err == nil {
		t.Fatal("expected init --skill --write without --force to fail when reference already exists")
	}
	afterRef, err := os.ReadFile(existingRef)
	if err != nil || !bytes.Equal(afterRef, origRef) {
		t.Fatalf("existing file was modified on refusal: err=%v data=%q", err, string(afterRef))
	}
	if _, err := os.Stat(filepath.Join(partialDir, "SKILL.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected SKILL.md not to be written on all-or-nothing refusal, stat err=%v", err)
	}

	// 4. --force replaces modified file and writes 0600 .bak backup.
	skillPath := filepath.Join(targetDir, "SKILL.md")
	modified := []byte("modified local skill\n")
	if err := os.WriteFile(skillPath, modified, 0o644); err != nil {
		t.Fatal(err)
	}
	fcmd := NewRootCmd()
	fcmd.SetArgs([]string{"init", "--skill", "--write", "--force", "--output", targetDir})
	if err := fcmd.Execute(); err != nil {
		t.Fatalf("init --skill --write --force failed: %v", err)
	}
	restored, err := os.ReadFile(skillPath)
	if err != nil || !bytes.Equal(restored, wantSkillMD) {
		t.Fatalf("expected SKILL.md restored by --force, err=%v", err)
	}
	bakData, err := os.ReadFile(skillPath + ".bak")
	if err != nil || !bytes.Equal(bakData, modified) {
		t.Fatalf("backup mismatch for SKILL.md.bak: err=%v data=%q", err, string(bakData))
	}
	bakInfo, err := os.Stat(skillPath + ".bak")
	if err != nil {
		t.Fatalf("stat SKILL.md.bak: %v", err)
	}
	if runtime.GOOS != "windows" && bakInfo.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 on SKILL.md.bak, got %v", bakInfo.Mode().Perm())
	}

	// 4b. Pre-flight catches dangling symlinks, .bak directory collisions, and non-directory parents without partial writes.
	if runtime.GOOS != "windows" {
		symlinkDir := filepath.Join(dir, "dangling-symlink")
		if err := os.MkdirAll(symlinkDir, 0o755); err != nil {
			t.Fatal(err)
		}
		danglingPath := filepath.Join(symlinkDir, "SKILL.md")
		if err := os.Symlink(filepath.Join(dir, "does-not-exist"), danglingPath); err != nil {
			t.Fatal(err)
		}
		scmd := NewRootCmd()
		scmd.SetArgs([]string{"init", "--skill", "--write", "--output", symlinkDir})
		if err := scmd.Execute(); err == nil {
			t.Fatal("expected init --skill --write to refuse dangling symlink")
		}
		if info, lerr := os.Lstat(danglingPath); lerr != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("dangling symlink should remain untouched, lerr=%v info=%v", lerr, info)
		}

		realTarget := filepath.Join(dir, "real-skill-dir")
		if err := os.MkdirAll(realTarget, 0o755); err != nil {
			t.Fatal(err)
		}
		linkTarget := filepath.Join(dir, "link-skill-dir")
		if err := os.Symlink(realTarget, linkTarget); err != nil {
			t.Fatal(err)
		}
		lcmd := NewRootCmd()
		lcmd.SetArgs([]string{"init", "--skill", "--write", "--output", linkTarget})
		if err := lcmd.Execute(); err == nil {
			t.Fatal("expected init --skill --write to refuse symlink output directory")
		}
		if _, err := os.Stat(filepath.Join(realTarget, "SKILL.md")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected symlink target directory not to be modified, stat err=%v", err)
		}
	}

	bakCollisionDir := filepath.Join(dir, "bak-collision")
	refFile := filepath.Join(bakCollisionDir, "references", "cli-workflows.md")
	if err := os.MkdirAll(refFile+".bak", 0o755); err != nil {
		t.Fatal(err)
	}
	origRef2 := []byte("keep me\n")
	if err := os.WriteFile(refFile, origRef2, 0o644); err != nil {
		t.Fatal(err)
	}
	bcmd := NewRootCmd()
	bcmd.SetArgs([]string{"init", "--skill", "--write", "--force", "--output", bakCollisionDir})
	if err := bcmd.Execute(); err == nil {
		t.Fatal("expected init --skill --write --force to fail when .bak path is a directory")
	}
	if _, err := os.Stat(filepath.Join(bakCollisionDir, "SKILL.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected SKILL.md not to be written when .bak pre-flight fails, stat err=%v", err)
	}

	parentFileDir := filepath.Join(dir, "parent-file")
	if err := os.MkdirAll(parentFileDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parentFileDir, "references"), []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	pfcmd := NewRootCmd()
	pfcmd.SetArgs([]string{"init", "--skill", "--write", "--output", parentFileDir})
	if err := pfcmd.Execute(); err == nil {
		t.Fatal("expected init --skill --write to fail when references/ is a regular file")
	}
	if _, err := os.Stat(filepath.Join(parentFileDir, "SKILL.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected SKILL.md not to be written when parent dir pre-flight fails, stat err=%v", err)
	}

	// 5. Conflict and invalid path checks.
	regularFile := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(regularFile, []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirCollision := filepath.Join(dir, "dir-collision")
	if err := os.MkdirAll(filepath.Join(dirCollision, "SKILL.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "--skill", "--client", clientMCPJSON},
		{"init", "--skill", "--recipe", recipePreToolUse},
		{"init", "--skill", "--transport", "http"},
		{"init", "--skill", "--write", "--output", regularFile},
		{"init", "--skill", "--write", "--force", "--output", dirCollision},
	} {
		ecmd := NewRootCmd()
		ecmd.SetArgs(args)
		if err := ecmd.Execute(); err == nil {
			t.Fatalf("expected error for args %v", args)
		}
	}
}
