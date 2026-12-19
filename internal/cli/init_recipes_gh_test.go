package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/roundhouse-is/what-if/internal/version"
)

func TestGitHubActionsRecipeMatchesReleaseAssets(t *testing.T) {
	releaseBytes, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatalf("read release.yml: %v", err)
	}
	releaseYAML := string(releaseBytes)
	for _, want := range []string{"SHA256SUMS", "what-if-${VERSION}-${os}-${arch}.tar.gz"} {
		if !strings.Contains(releaseYAML, want) {
			t.Fatalf("release.yml missing expected asset pattern %q", want)
		}
	}

	origVersion := version.Version
	t.Cleanup(func() { version.Version = origVersion })
	version.Version = "dev"

	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"init", "--recipe", recipeGitHubActions})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("init --recipe %s failed: %v", recipeGitHubActions, err)
	}
	got := out.String()

	required := []string{
		`WHAT_IF_VERSION: "v0.5.1"`,
		"actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1",
		`tarball="what-if-${WHAT_IF_VERSION}-linux-amd64.tar.gz"`,
		"$base/SHA256SUMS",
		"$tmp/SHA256SUMS",
		`awk -v f="$tarball" '$2 == f' "$tmp/SHA256SUMS" > "$tmp/expected.sha256"`,
		`test -s "$tmp/expected.sha256"`,
		`(cd "$tmp" && sha256sum --check expected.sha256)`,
	}
	for _, want := range required {
		if !strings.Contains(got, want) {
			t.Errorf("github-actions recipe missing %q", want)
		}
	}

	forbidden := []string{
		"v0.4.0",
		"checksums.txt",
		"what-if_${ver}_linux_amd64.tar.gz",
		"actions/checkout@v4",
		"--ignore-missing",
		`ver="${WHAT_IF_VERSION#v}"`,
	}
	for _, bad := range forbidden {
		if strings.Contains(got, bad) {
			t.Errorf("github-actions recipe contains forbidden string %q", bad)
		}
	}

	if strings.Contains(got, "\t") {
		t.Errorf("github-actions recipe contains tab indentation")
	}

	if bashPath, lookErr := exec.LookPath("bash"); lookErr == nil {
		script := extractInstallStepScript(t, got)
		check := exec.Command(bashPath, "-n")
		check.Stdin = strings.NewReader(script)
		if checkOut, berr := check.CombinedOutput(); berr != nil {
			t.Fatalf("bash -n on install step failed: %v\n%s", berr, string(checkOut))
		}
	}
}

func TestGitHubActionsRecipeVersionSelection(t *testing.T) {
	origVersion := version.Version
	t.Cleanup(func() { version.Version = origVersion })

	cases := []struct {
		buildVersion string
		want         string
	}{
		{buildVersion: "dev", want: "v0.5.1"},
		{buildVersion: "v0.5.1-2-gabc", want: "v0.5.1"},
		{buildVersion: "v0.5.1-dirty", want: "v0.5.1"},
		{buildVersion: "v1.2.3", want: "v1.2.3"},
		{buildVersion: " v2.0.1 ", want: "v2.0.1"},
	}
	for _, tc := range cases {
		t.Run(strings.TrimSpace(tc.buildVersion), func(t *testing.T) {
			version.Version = tc.buildVersion
			if got := defaultRecipeVersion(); got != tc.want {
				t.Errorf("defaultRecipeVersion() for %q = %q, want %q", tc.buildVersion, got, tc.want)
			}
			cmd := NewRootCmd()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"init", "--recipe", recipeGitHubActions})
			if err := cmd.Execute(); err != nil {
				t.Fatalf("init --recipe %s failed: %v", recipeGitHubActions, err)
			}
			wantLine := `WHAT_IF_VERSION: "` + tc.want + `"`
			if !strings.Contains(out.String(), wantLine) {
				t.Errorf("for version.Version=%q: expected %q in recipe output", tc.buildVersion, wantLine)
			}
		})
	}
}

func extractInstallStepScript(t *testing.T, workflowYAML string) string {
	t.Helper()
	const marker = "- name: Install verified what-if binary\n        run: |\n"
	_, rest, ok := strings.Cut(workflowYAML, marker)
	if !ok {
		t.Fatalf("install step marker not found in workflow YAML")
	}
	var lines []string
	for _, line := range strings.Split(rest, "\n") {
		if strings.HasPrefix(line, "          ") {
			lines = append(lines, strings.TrimPrefix(line, "          "))
			continue
		}
		if line == "" {
			lines = append(lines, "")
			continue
		}
		break
	}
	if len(lines) == 0 {
		t.Fatalf("extracted empty install script")
	}
	return strings.Join(lines, "\n") + "\n"
}
