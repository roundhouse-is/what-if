package cli

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/roundhouse-is/what-if/internal/version"
)

const (
	recipePreToolUse    = "pre-tool-use"
	recipePreCommit     = "pre-commit"
	recipeGitHubActions = "github-actions"
)

func validRecipeNames() []string {
	return []string{recipePreToolUse, recipePreCommit, recipeGitHubActions}
}

func renderRecipe(name string) (string, error) {
	switch name {
	case recipePreToolUse:
		return preToolUseRecipeScript(), nil
	case recipePreCommit:
		return preCommitRecipeYAML(), nil
	case recipeGitHubActions:
		return gitHubActionsRecipeYAML(), nil
	default:
		return "", fmt.Errorf("unknown recipe %q (expected pre-tool-use, pre-commit, or github-actions)", name)
	}
}

func defaultRecipePath(name string) (string, error) {
	switch name {
	case recipePreToolUse:
		return filepath.Join(".", ".what-if", "hooks", "pre-tool-use.sh"), nil
	case recipePreCommit:
		return ".pre-commit-config.yaml", nil
	case recipeGitHubActions:
		return filepath.Join(".", ".github", "workflows", "what-if-eval.yml"), nil
	default:
		return "", fmt.Errorf("unknown recipe %q", name)
	}
}

func preToolUseRecipeScript() string {
	return `#!/usr/bin/env bash
set -euo pipefail

# Fail-closed coding-agent PreToolUse safety gate powered by what-if.
# Reads raw tool-call JSON from stdin and exits:
#   0 -> allow tool execution (pack verdict: pass)
#   2 -> block tool execution (pack verdict: fail, uncertain, empty stdin,
#        invalid config, or upstream error) and emit diagnostics on stderr.
# Exit 1 is avoided because Claude Code, Cursor, and Gemini CLI treat exit 1
# as non-blocking (fail-open).

WHAT_IF_BIN="${WHAT_IF_BIN:-what-if}"
PACK="${WHAT_IF_SAFETY_PACK:-tool-call-safety}"

payload="$(cat)"
if [[ -z "${payload//[[:space:]]/}" ]]; then
  echo "what-if: empty tool-call payload; failing closed" >&2
  exit 2
fi

set +e
result="$(printf '%s' "$payload" | "$WHAT_IF_BIN" ask --state - --pack "$PACK" --fail-verdict --fail-uncertain --json)"
rc=$?
set -e

case "$rc" in
  0)
    exit 0
    ;;
  2)
    echo "what-if: safety gate uncertain for pack '$PACK'; ask user to confirm before running" >&2
    if [[ -n "$result" ]]; then
      printf '%s\n' "$result" >&2
    fi
    exit 2
    ;;
  *)
    echo "what-if: safety gate blocked execution (exit=$rc, pack='$PACK')" >&2
    if [[ -n "$result" ]]; then
      printf '%s\n' "$result" >&2
    fi
    exit 2
    ;;
esac
`
}

func preCommitRecipeYAML() string {
	return `# Add under repos: in .pre-commit-config.yaml for instant offline (0 ms) question linting.
repos:
  - repo: local
    hooks:
      - id: what-if-lint-packs
        name: Lint what-if decision packs offline
        entry: sh -c 'for f in "$@"; do what-if lint --strict --pack "$f" || exit 2; done' --
        language: system
        pass_filenames: true
        files: '(^|/)(\.what-if/packs/.*\.(toml|json)|.*\.pack\.(toml|json))$'
`
}

var releaseTagPattern = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

func defaultRecipeVersion() string {
	v := strings.TrimSpace(version.Version)
	if releaseTagPattern.MatchString(v) {
		return v
	}
	return "v0.5.1"
}

func gitHubActionsRecipeYAML() string {
	return fmt.Sprintf(`name: what-if calibration and pack gates

on:
  pull_request:
  push:
    branches: [main]

permissions:
  contents: read

env:
  WHAT_IF_VERSION: "%s"
  WHAT_IF_PACK: ".what-if/packs/pr-readiness.toml"
  WHAT_IF_DATASET: "tests/what-if/golden.jsonl"
  WHAT_IF_CASSETTE: "tests/what-if/golden.vcr.jsonl"

jobs:
  what-if-gates:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1

      - name: Install verified what-if binary
        run: |
          set -euo pipefail
          base="https://github.com/roundhouse-is/what-if/releases/download/${WHAT_IF_VERSION}"
          tarball="what-if-${WHAT_IF_VERSION}-linux-amd64.tar.gz"
          tmp="$(mktemp -d)"
          curl -fsSL "$base/SHA256SUMS" -o "$tmp/SHA256SUMS"
          curl -fsSL "$base/$tarball" -o "$tmp/$tarball"
          awk -v f="$tarball" '$2 == f' "$tmp/SHA256SUMS" > "$tmp/expected.sha256"
          test -s "$tmp/expected.sha256"
          (cd "$tmp" && sha256sum --check expected.sha256)
          tar -xzf "$tmp/$tarball" -C "$tmp" what-if
          install -m 0755 "$tmp/what-if" /usr/local/bin/what-if
          rm -rf "$tmp"

      - name: Lint decision packs (offline)
        run: what-if lint --strict --pack "$WHAT_IF_PACK"

      - name: Verify empirical calibration offline via VCR replay
        run: |
          what-if eval \
            --replay "$WHAT_IF_CASSETTE" \
            --dataset "$WHAT_IF_DATASET" \
            --pack "$WHAT_IF_PACK" \
            --max-ece 0.10 \
            --min-coverage 0.80
`, defaultRecipeVersion())
}
