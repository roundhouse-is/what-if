# `what-if` CLI Workflows

Reference for running `what-if` in shell pipelines, hooks, offline CI verification, and host setup.

## Persistent flags (all subcommands)

- `--config <path>`, `--base-url <url>`, `--wire <mode>`, `--model <id-tier-or-quorum>`, `--media-root <dir>`
- `--record <cassette.jsonl>`: record sanitized wire replies (never writes secrets)
- `--replay <cassette.jsonl>`: replay recorded wire replies offline (outbound HTTP disabled)
- `--no-cache`: bypass local disk response cache reads and writes

## Streaming semantic filter (`what-if filter`)

Filter `stdin` plain lines or JSONL records using Kleene 3-valued logic over `noul` questions or packs:

```bash
cat events.jsonl | what-if filter --input-format jsonl --field message --mode all \
  --noul "actionable=Does this log indicate an actionable service failure?" \
  --on-uncertain stderr --keep-order
```

- Flags: `--mode all|any`, `--input-format auto|lines|jsonl`, `--field <dot.path>`, `--context <str|@file>`, `--pack` (or `--noul`/`--choice`/`--score`/`--span`/`--questions-file`), `-v`/`--invert-match`, `--on-uncertain drop|keep|stderr|fail`, `--annotate`, `--keep-order`, `--parallel`, `--max-line-bytes`, `--escalate`/`--no-escalate`, `--min-confidence`.
- Exit codes (grep convention): `0` (>= 1 item emitted to `stdout`), `1` (0 items matched cleanly), `2` (error or `--on-uncertain=fail` encountered uncertainty).

## CLI decision and scenario gates (`ask`, `compare`)

- `what-if ask`: evaluate `--state` (literal, JSON, `@file`, or `-`) + repeatable `--media` against `--pack` or inline question flags (`--span` adds Unicode rune-offset span highlights under text `--state`, `NO_COLOR`/non-TTY safe).
- `what-if compare`: compare 2..16 `--scenario name=@file|val` against `--base-state` (`--include-baseline`/`--no-baseline` control baseline anchoring for signed `deltas_vs_base` and `sensitivity`).
- Exit codes: `0` passed, `1` `--fail-verdict` received `"fail"` (or input/upstream error), `2` `--fail-uncertain` or `--fail-verdict` received `"uncertain"`.

## Offline lint, empirical calibration, and VCR CI (`lint`, `eval`)

Lint rubrics before shipping:

```bash
what-if lint --pack .what-if/packs/change-gate.toml --strict
# Add --semantic to run model checks (S001 double-barreled, S002 overlapping, S003 unobservable)
```

- `lint` exits `0` cleanly (`Q008` `info` never fails even under `--strict`), `1` on parse/I/O error, `2` on lint failure.

Evaluate calibration (`ECE`, `ACE`, Brier score, log loss, `AURC`, selective accuracy curve) over a labeled JSONL dataset (`{"id":"...","state":...,"media":[...],"expected":{"qid":true}}`):

```bash
what-if eval --dataset golden.jsonl --pack .what-if/packs/change-gate.toml \
  --target-accuracy 0.85 --max-ece 0.10 --max-brier 0.15 --min-coverage 0.70
# Re-sweep thresholds offline from recorded traffic:
what-if eval --replay golden.cassette.jsonl --dataset golden.jsonl --pack .what-if/packs/change-gate.toml --max-ece 0.10
```

- `eval` exits `0` when all gates pass, `1` on schema/I/O errors, `2` when `--max-ece`, `--max-brier`, or `--min-coverage` fails.

## Host wiring and recipe generation (`what-if init`)

Emit secret-free host snippets, starter config, or hook/CI recipes using env-var references (`${WHAT_IF_API_KEY}`, `${WHAT_IF_SERVER_TOKEN}`) rather than raw credentials:

- **MCP clients & config:** `--client claude-code|claude-desktop|opencode|cursor|codex|mcp-json|config-toml` (`--transport stdio|http`, `--server-url <url>`, `--output <path>`, `--write` atomic merge with `0600` `.bak` backup, refuses `.jsonc` comments; `--doctor` prints health table on `stderr`).
- **Agent Skill:** `--skill` emits `SKILL.md` to `stdout`, or installs `SKILL.md` and `references/*.md` into `.agents/skills/what-if` (override with `--output <dir>`, e.g. `~/.agents/skills/what-if`) when `--write` is passed (`--force` backs up existing files to `0600` `.bak`).
- **Automation recipes:** `--recipe pre-tool-use|pre-commit|github-actions` (pass `--write` to install into `.what-if/` / `.github/workflows/`):
  - `pre-tool-use`: fail-closed agent tool hook (exits `0` pass, `2` uncertain/confirm, `1` fail or unreachable).
  - `pre-commit`: offline `what-if lint` hook over `.what-if/packs/*` and `*.pack.toml`/`*.pack.json`.
  - `github-actions`: checksum-verified binary download + offline `lint` + VCR `--replay` calibration gates.
