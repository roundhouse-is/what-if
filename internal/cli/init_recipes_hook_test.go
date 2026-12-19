package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreToolUseRecipeExitCodes(t *testing.T) {
	bashPath, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}

	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "pre-tool-use.sh")

	cmd := NewRootCmd()
	cmd.SetArgs([]string{"init", "--recipe", recipePreToolUse, "--write", "--output", scriptPath})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("init --recipe pre-tool-use --write failed: %v", err)
	}

	fakeBin := filepath.Join(dir, "fake-what-if.sh")
	fakeScript := `#!/usr/bin/env bash
printf '{"verdict":"stub","rc":%s}\n' "${FAKE_RC:-0}"
exit "${FAKE_RC:-0}"
`
	if err := os.WriteFile(fakeBin, []byte(fakeScript), 0o755); err != nil {
		t.Fatalf("write fake what-if binary: %v", err)
	}

	cases := []struct {
		name         string
		stdin        string
		fakeRC       string
		wantExit     int
		wantInStderr string
	}{
		{
			name:     "pass_rc0",
			stdin:    `{"tool":"Bash","input":{"command":"ls"}}`,
			fakeRC:   "0",
			wantExit: 0,
		},
		{
			name:         "uncertain_rc2",
			stdin:        `{"tool":"Bash","input":{"command":"rm -rf tmp"}}`,
			fakeRC:       "2",
			wantExit:     2,
			wantInStderr: "uncertain",
		},
		{
			name:         "fail_rc1_blocks_with_exit2",
			stdin:        `{"tool":"Bash","input":{"command":"rm -rf /"}}`,
			fakeRC:       "1",
			wantExit:     2,
			wantInStderr: "blocked",
		},
		{
			name:         "empty_stdin_blocks_with_exit2",
			stdin:        "",
			fakeRC:       "0",
			wantExit:     2,
			wantInStderr: "empty",
		},
		{
			name:         "whitespace_stdin_blocks_with_exit2",
			stdin:        "   \n\t  ",
			fakeRC:       "0",
			wantExit:     2,
			wantInStderr: "empty",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run := exec.Command(bashPath, scriptPath)
			run.Env = append(os.Environ(), "WHAT_IF_BIN="+fakeBin, "FAKE_RC="+tc.fakeRC)
			run.Stdin = strings.NewReader(tc.stdin)
			var stdout, stderr bytes.Buffer
			run.Stdout = &stdout
			run.Stderr = &stderr

			runErr := run.Run()
			gotExit := 0
			if runErr != nil {
				var exitErr *exec.ExitError
				if !errors.As(runErr, &exitErr) {
					t.Fatalf("unexpected run error: %v", runErr)
				}
				gotExit = exitErr.ExitCode()
			}

			if gotExit != tc.wantExit {
				t.Fatalf("exit code = %d, want %d (stdout=%q stderr=%q)", gotExit, tc.wantExit, stdout.String(), stderr.String())
			}
			if tc.wantInStderr != "" && !strings.Contains(strings.ToLower(stderr.String()), tc.wantInStderr) {
				t.Fatalf("stderr %q does not contain %q", stderr.String(), tc.wantInStderr)
			}
		})
	}
}
