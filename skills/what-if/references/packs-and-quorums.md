# Decision Packs and Quorums

Reference for authoring or debugging Decision Packs (`pack://<name>`) and multi-model `[quorums.<name>]` ensembles.

## Decision Pack schema

Store `.toml` or `.json` packs in `pack_dirs` (defaults include the user config `packs` dir and `./.what-if/packs`; max file size `256 KiB`; max `400` questions). Invalid packs, cyclic `when` dependencies, and type-invalid expressions are rejected at load time.

Top-level fields:
- `schema_version`: required `"1"`
- `name`: required lowercase identifier matching `^[a-z0-9][a-z0-9._-]{0,63}$`
- `version`, `description`: optional metadata surfaced in `list_deciders`, `pack://<name>`, and `pack` response headers
- `model`, `escalate_to` (`"fast"`, `"accurate"`, or `"omni"`), `stage2_model`, `min_confidence`: optional pack-level defaults
- `pass_if`: optional Strong Kleene boolean expression producing `pack.verdict` (`"pass"`, `"fail"`, or `"uncertain"`)

Per-question fields under `[questions.<id>]` (`^[A-Za-z_][A-Za-z0-9_]*$`, excluding expression keywords):
- `type`, `instructions`, `criteria`, optional `min_confidence`: standard question fields (`span` requires `enable_spans = true` or `--span`)
- `when`: optional Strong Kleene boolean expression referencing earlier/prerequisite questions (DAG only; cycles fail at load)
- `stage`: `1` (default) or `2` (batch `items` funnel only; requires >= 1 stage-1 question and non-empty `when` on stage-2; stage-1 `when` cannot reference stage-2)

```toml
schema_version = "1"
name = "change-gate"
version = "1.0.0"
model = "fast"
stage2_model = "accurate"
pass_if = "!touches_prod || (!destructive && !destructive.uncertain)"

[questions.touches_prod]
type = "noul"
stage = 1
min_confidence = 0.70
instructions = "Does this change touch production databases, auth, or live traffic?"

[questions.destructive]
type = "noul"
stage = 2
when = "touches_prod == true"
min_confidence = 0.80
instructions = "Does this change drop, delete, truncate, or overwrite live state?"
```

## `when` and `pass_if` expression grammar

Expressions use Strong Kleene 3-valued logic (`true`, `false`, `unknown`):
- **Operators:** `||`, `&&`, `!`, `( ... )`, `==`, `!=`, `<`, `<=`, `>`, `>=` (numbers only), `in [...]` (literal list)
- **Bare question IDs:** `noul` -> `bool`, `choice` -> `string`, `score` -> `number`, `span` -> disallowed bare (must use accessor)
- **Dot accessors:** `.uncertain`, `.skipped`, `.refused` (`bool`); `.confidence`, `.margin` (`number`); `.p` (`number`, `noul` only)
- **Uncertainty and skipping:** `skipped`, `refused`, or `uncertain` values evaluate to `unknown` (`false && unknown == false`, `true || unknown == true`, `!unknown == unknown`). If `pass_if` evaluates to `unknown`, `pack.verdict` is `"uncertain"`. Guard strict gates explicitly with `!q.uncertain`.

## Question design and lint rules (`Q001`-`Q008`, `S001`-`S003`)

Run `what-if lint --pack <name-or-path> --strict` (offline zero-network check; add `--semantic` for model checks):

| Rule | Severity | What it catches / fix |
|---|---|---|
| `Q001` | `error` | Schema bounds (`<= 400` questions, valid types, `min_confidence` in `[0, 1]`, spans enabled) |
| `Q002` | `warn` | 2-option `choice` uses boolean pair (`yes/no`, `true/false`, `pass/fail`, etc.) -> use `noul` |
| `Q003` | `warn` | `choice` lacks explicit escape option (`other`, `unknown`, `none`, `unclear`, `abstain`, etc.) |
| `Q004` | `warn` | Nil/blank `choice` criteria descriptions or invalid/duplicate adjacent `score` labels |
| `Q005` | `warn` | Negative-polarity `noul` (`not`, `never`, `without`, `lack`) -> phrase positively |
| `Q006` | `warn` | Deterministic counting, arithmetic, regex, or threshold wording -> compute in code |
| `Q007` | `warn` | Leading/editorialized phrasing (`confirm that`, `obviously`, `clearly`) -> neutralize |
| `Q008` | `info` | Gate ID (`allow`, `safe`, `approve`, `merge`, `deploy`, `delete`) with `min_confidence <= 0` |
| `S001`-`S003` | `warn` | `--semantic` checks: compound (`S001`), overlapping `choice` (`S002`), unobservable (`S003`) |

## Multi-model quorums (`[quorums.<name>]`)

Configure opt-in parallel ensembles in `config.toml` and invoke as `model: "quorum:<name>"`:

```toml
[quorums.deploy_gate]
members = ["fast", "accurate"] # 2..5 distinct tiers or allowlisted model IDs (no nested quorum:)
min_agreement = "unanimous"    # "unanimous" (fail closed on any error/split) or "majority" (floor(K/2)+1)
max_jsd = 0.15                 # ceiling on base-2 normalized JSD in [0, 1]; exceeded -> uncertain=true
require_calibrated = true      # forces uncertain=true + warning "quorum_uncalibrated_member" if uncalibrated
```

- Responses report `tier: "quorum"`, `meta.wire: "quorum"`, `meta.quorum`, `meta.quorum_votes[]`, plus per-answer `disagreement` (normalized base-2 JSD) and `agreement_ratio` (and `quorum_partial_failure` warning if `"majority"` drops a minority member error).
- Do not pass `escalate: true` with a quorum or pass `quorum:<name>` to `rerank`.
