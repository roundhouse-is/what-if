---
type: Guide
title: Usage examples and demos
description: End-to-end CLI, MCP, Decision Pack, multi-model quorum, calibration, lint, VCR, and observability walkthroughs with captured output.
status: stable
tags: [guide, examples, demos, cli, mcp]
---

# Usage examples and demos

Walk through runnable CLI, MCP, and observability tasks from single-pass checks to multi-model quorums. Every section shows why you would reach for that feature, the exact command, and unmodified output from `what-if`.

> [!NOTE]
> All CLI and HTTP examples below show unmodified output formats from the `what-if` binary (with local timestamps and latencies preserved from a sample run against `http://127.0.0.1:7700`).

## Examples by task

| What you want to do | Command / feature | Section |
|---|---|---|
| Ask yes/no, choice, and rating questions together | `what-if ask` | [Single-pass decision checks (`ask`)](#single-pass-decision-checks-ask) |
| Run cheap on easy checks, retry uncertain ones on a larger model | `--escalate` | [Confidence-gated tier cascading (`fast -> accurate`)](#confidence-gated-tier-cascading-fast-accurate) |
| Highlight exact entity spans in text | `what-if ask --span` | [Inline span highlighting (`--span`)](#inline-span-highlighting-span) |
| Test how edits or commands change the verdict before acting | `what-if compare` | [Counterfactual comparison (`compare`)](#counterfactual-comparison-compare) |
| Filter piped lines or JSONL by meaning, like semantic `grep` | `what-if filter` | [Streaming semantic filter (`filter`)](#streaming-semantic-filter-filter) |
| Record model replies once and sweep thresholds offline | `--record` / `--replay` | [Deterministic VCR record and replay (`--record` / `--replay`)](#deterministic-vcr-record-and-replay-record-replay) |
| Measure calibration error and choose `min_confidence` from data | `what-if eval` | [Empirical calibration evaluator (`eval`)](#empirical-calibration-evaluator-eval) |
| Catch bad question phrasing or double-barreled checks early | `what-if lint` | [Question design linter (`lint`)](#question-design-linter-lint) |
| Run versioned packs that skip irrelevant follow-up questions | `what-if models`, `--pack` | [Decision Packs, applicability masking, and discovery (`models`, `--pack`)](#decision-packs-applicability-masking-and-discovery-models-pack) |
| Require multiple models to agree on high-stakes gates | `quorum:<name>` | [Multi-model quorum consensus (`quorum:<name>`)](#multi-model-quorum-consensus-quorumname) |
| Sort search hits or documents by relevance | `what-if rerank` | [Document reranking (`rerank`)](#document-reranking-rerank) |
| Call over HTTP MCP and inspect Prometheus metrics and audit logs | `serve`, `/_/metrics`, audit | [MCP Streamable HTTP, Prometheus `/_/metrics`, and Audit Ledger](#mcp-streamable-http-prometheus-metrics-and-audit-ledger) |

## Single-pass decision checks (`ask`)

Use `what-if ask` to ask independent `noul` (yes/no), `choice` (one label from a list), and `score` (ordered scale) questions together in one forward pass:

```bash
what-if ask \
  --state "Card charged twice for March invoice." \
  --noul "urgent=Does the customer require a response today?" \
  --choice "team=Route the ticket|billing:Invoices and charges,support:Product help,other:Anything else" \
  --score "tone=Assess politeness|rude,neutral,polite"
```

```text
model=clef-flash  tier=fast  calibrated=true  tokens=64  latency=2.4ms
ID      TYPE    ANSWER           CONFIDENCE  UNCERTAIN
urgent  noul    true (p=0.935)   0.870       false
team    choice  billing          0.910       false
tone    score   neutral (1.120)  0.880       false
```

## Confidence-gated tier cascading (`fast -> accurate`)

Start with a fast, low-latency model and only escalate ambiguous questions to a heavier tier. With `[tiers.fast] escalate_to = "accurate"` (or `--escalate`), uncertain non-refused questions re-evaluate on `accurate` while confident answers stay on `fast`:

```bash
what-if ask --min-confidence 0.85 --escalate \
  --state "Add nullable prod index with brief lock" \
  --noul "touches_prod=Does this change affect production?" \
  --noul "destructive=Could this cause data loss or downtime?" \
  --json
```

```json
{
  "model": "clef-27b",
  "tier": "accurate",
  "calibrated": true,
  "answers": {
    "touches_prod": {
      "type": "noul",
      "noul": 0.94,
      "confidence": 0.88,
      "uncertain": false
    },
    "destructive": {
      "type": "noul",
      "noul": 0.95,
      "confidence": 0.90,
      "uncertain": false,
      "escalated_from": "fast"
    }
  },
  "usage": {
    "input_tokens": 128,
    "output_tokens": 0,
    "total_tokens": 128
  },
  "meta": {
    "wire": "systemone",
    "endpoint": "http://127.0.0.1:7700/v1/systemone",
    "latency_ms": 2.7,
    "calibrated": true,
    "escalated": true,
    "initial_tier": "fast",
    "escalated_questions": [
      "destructive"
    ]
  }
}
```

## Inline span highlighting (`--span`)

When you need to see *which words* triggered a match rather than just a boolean score, pass `--span` on text `--state` inputs (for example on `gliner2-base-v1`) to render Unicode rune-offset underline spans in terminal tables:

```bash
what-if ask --model gliner2-base-v1 \
  --state "Open an issue in roundhouse-is/what-if for Jane Doe." \
  --span "entities=Extract repository and person|repo:Repository slug,person:Person name"
```

```text
model=gliner2-base-v1  tier=-  calibrated=true  tokens=64  latency=0.9ms
ID        TYPE  ANSWER   CONFIDENCE  UNCERTAIN
entities  span  2 spans  0.961       false

spans[entities]:
  1 | Open an issue in roundhouse-is/what-if for Jane Doe.
    |                  ^^^^^^^^^^^^^^^^^^^^^ repo (0.984)
    |                                            ^^^^^^^^ person (0.961)
```

## Counterfactual comparison (`compare`)

Before running a command or applying a change, test candidate edits side by side against the baseline state. Supply `--base-state` and RFC 7396 merge patches via `--scenario` to surface baseline anchors, signed deltas (`delta=[...]`), choice `[FLIP]` indicators, and normalized `SENSITIVITY` leverage ranking:

```bash
what-if compare \
  --base-state '{"tool":"bash","cmd":"git status"}' \
  --scenario 'safe={"patch":{"cmd":"git diff --stat"}}' \
  --scenario 'risky={"patch":{"cmd":"DROP TABLE prod_users CASCADE;"}}' \
  --noul "destructive=Could this destroy data?" \
  --choice "risk=Risk tier|low:Read-only,medium:Local write,high:Destructive,other:Unclear"
```

```text
model=clef-flash  tier=fast  scenarios=2  tokens=192  latency=2.8ms
QUESTION     TYPE    SUMMARY                               DETAIL
destructive  noul    base=0.050  rank=[risky > safe]       max_delta=0.882 delta=[safe=+0.000, risky=+0.882] flips=[risky]
risk         choice  BASE=low, safe=low, risky=high[FLIP]  flipped=true min_margin=0.805

SENSITIVITY  MAX_LEVERAGE  MEAN_LEVERAGE  FLIPS
risky        0.882         0.874          2 (destructive,risk)
safe         0.000         0.000          0
```

## Streaming semantic filter (`filter`)

Think of `what-if filter` as `grep` for meaning: pipe newline-delimited text (such as `git log --oneline`) or NDJSON records through bounded concurrency workers using Kleene 3-valued logic (`all` / `any`) and `grep`-aligned exit codes (`0` matched, `1` none matched, `2` error or `--on-uncertain=fail`), routing borderline items to `stderr` or dropping them cleanly:

```bash
git log --oneline -n 6 |
  what-if filter \
    --min-confidence 0.50 \
    --noul "docs_change=Does this commit update documentation?" \
    --on-uncertain stderr
```

Stdout (confident matches):

```text
c8ec5a9 docs: add usage examples and CLI demo outputs
587bdee docs: document quorums, init, and hook recipes
```

Stderr (borderline items routed by `--on-uncertain stderr`):

```text
02ecdbe feat(site): show hooks and filter on the landing
5e9adee feat(skills): add progressive disclosure references
```

Adding `--annotate` emits structured NDJSON per match:

```json
{"item":"c8ec5a9 docs: add usage examples and CLI demo outputs","confidence":0.848826,"answers":{"docs_change":{"type":"noul","noul":0.9244128195734519,"confidence":0.8488256391469038,"uncertain":false}}}
{"item":"587bdee docs: document quorums, init, and hook recipes","confidence":0.84458,"answers":{"docs_change":{"type":"noul","noul":0.9222897986068532,"confidence":0.8445795972137065,"uncertain":false}}}
```

## Deterministic VCR record and replay (`--record` / `--replay`)

Record secret-stripped wire replies once, then sweep `min_confidence` thresholds in CI or locally with zero network sockets opened:

```bash
what-if ask --no-escalate --record release.vcr.jsonl \
  --state "Release v0.4.0 candidate" \
  --noul "breaking=Does this break the public API?" \
  --json
```

> [!TIP]
> Cassettes save raw probabilities without locking in `min_confidence` or hostnames, so you can re-run the same cassette offline while tuning stricter confidence thresholds.

Recorded cassette entry (`release.vcr.jsonl`):

```json
{"v":1,"digest":"sha256:fadd69a3bdd8f58a63d5467bcb865b0d5cbeda3cdd17abae69106db9caf91984","op":"decide","model":"clef-flash","wire":"systemone","reply":{"model":"clef-flash","answers":{"breaking":{"type":"noul","noul":0.065}},"usage":{"input_tokens":64,"output_tokens":0,"total_tokens":64},"meta":{"wire":"systemone","endpoint":"/v1/systemone","latency_ms":0.9,"calibrated":true}},"recorded_at":"2026-12-01T01:16:49Z"}
```

Replay offline against a tighter threshold (returns exit `2` with `--fail-uncertain`, never touches the network):

```bash
what-if ask --no-escalate --base-url http://127.0.0.1:1 \
  --replay release.vcr.jsonl \
  --min-confidence 0.99 --fail-uncertain \
  --state "Release v0.4.0 candidate" \
  --noul "breaking=Does this break the public API?"
```

```text
model=clef-flash  tier=fast  calibrated=true  tokens=64  latency=0.9ms
ID        TYPE  ANSWER           CONFIDENCE  UNCERTAIN
breaking  noul  false (p=0.065)  0.870       true

error: one or more answers fell below min_confidence
```

## Empirical calibration evaluator (`eval`)

Pick a `min_confidence` threshold from your own labeled data instead of guessing. Stream a labeled JSONL golden set to compute ECE, ACE, Brier score, log loss, AURC, selective accuracy curves, and an empirical `min_confidence` recommendation:

```bash
what-if eval --no-escalate \
  --dataset golden.jsonl \
  --noul "safe_eval=Is this change safe to ship?" \
  --target-accuracy 0.85 \
  --max-ece 0.25
```

```text
model=clef-flash  tier=fast  calibrated=true  cases=6  samples=6  accuracy=0.8333  ece=0.2033  ace=0.2033  brier=0.0798  log_loss=0.2732  aurc=0.0139  latency=5.2ms

THRESHOLD  COVERAGE  SELECTIVE_ACC  ANSWERED  ABSTAINED
0.00       1.0000    0.8333         6         0
0.50       0.8333    1.0000         5         1
0.60       0.8333    1.0000         5         1
0.70       0.8333    1.0000         5         1
0.75       0.5000    1.0000         3         3
0.80       0.5000    1.0000         3         3
0.85       0.0000    -              0         6
0.90       0.0000    -              0         6
0.95       0.0000    -              0         6

recommended operating point (target_accuracy >= 0.85):
[tiers.fast]
min_confidence = 0.50
gates: PASS
```

## Question design linter (`lint`)

Catch phrasing bias, missing escape options, and compound checks before shipping a question set. Check rubrics and packs offline (`Q001`-`Q008`), and optionally run model-backed semantic checks (`S001`-`S003`):

```bash
what-if lint --questions-file bad-questions.json --strict
```

```text
status=FAIL  questions=2  errors=0  warnings=5  infos=0  strict=true  semantic=false

RULE  SEVERITY  QUESTION   SOURCE  MESSAGE
Q005  warn      approve    static  noul instructions use negative polarity framing (suggestion: rephrase as a positive assertion to stabilize probability polarity)
Q006  warn      approve    static  instructions appear to ask for deterministic counting, arithmetic, or regex logic (suggestion: compute deterministic checks in code and ask the model only for semantic judgment)
Q007  warn      approve    static  instructions contain leading or editorialized framing (suggestion: use neutral question phrasing without presupposing the answer)
Q002  warn      ok_choice  static  2-option choice uses a boolean pair (suggestion: replace this binary choice with type="noul" for cleaner calibration)
Q003  warn      ok_choice  static  choice question has no explicit escape option (suggestion: include an "other", "unknown", or "none" option to avoid forced probabilities)

error: question lint failed (0 error(s), 5 warning(s))
```

Semantic pass for compound or overlapping questions:

```bash
what-if lint --noul "q=Is this code clean and fast?" --semantic --strict
```

```text
status=FAIL  questions=1  errors=0  warnings=1  infos=0  strict=true  semantic=true

RULE  SEVERITY  QUESTION  SOURCE    MESSAGE
S001  warn      q         semantic  question appears double-barreled (combines distinct properties) (suggestion: split compound checks into separate atomic noul questions) [conf=0.76]

error: question lint failed (0 error(s), 1 warning(s))
```

## Decision Packs, applicability masking, and discovery (`models`, `--pack`)

Version your questions, confidence floors, conditional `when` guards, and `pass_if` rules in one TOML/JSON pack so every caller evaluates the exact same rubric. Inspect configured tiers, quorums, and loaded packs with `what-if models`:

```bash
what-if models --no-upstream
```

```text
TIER      MODEL       WIRE  MIN_CONFIDENCE
fast      clef-flash  auto  0.70
accurate  clef-27b    auto  0.75

QUORUMS:
TARGET              MEMBERS        AGREEMENT  MAX_JSD  CALIBRATED
quorum:deploy_gate  fast,accurate  unanimous  0.15     true
quorum:strict_jsd   fast,accurate  unanimous  0.01     true

DECISION PACKS:
NAME         VERSION  QUESTIONS  PASS_IF  MODEL
change-gate  1.0.0    2          yes      fast

media: modalities=image,audio,video,file transports=local ffmpeg=false
```

Evaluating `change-gate` on a documentation update masks `destructive` (`when = "touches_prod == true"`) and exits `0`; evaluating a destructive SQL change returns `verdict=fail` and exits `1` under `--fail-verdict`:

```bash
what-if ask --pack change-gate --state "Fix typo in docs/overview.md" --fail-verdict
```

```text
model=clef-flash  tier=fast  calibrated=true  tokens=64  latency=1.1ms
pack=change-gate  version=1.0.0  verdict=pass
ID            TYPE  ANSWER                                     CONFIDENCE  UNCERTAIN
touches_prod  noul  false (p=0.060)                            0.880       false
destructive   noul  SKIPPED (when_false:touches_prod == true)  -           false
```

```bash
what-if ask --pack change-gate --state "DROP TABLE prod_users CASCADE;" --fail-verdict
```

```text
model=clef-flash  tier=fast  calibrated=true  tokens=64  latency=1.0ms
pack=change-gate  version=1.0.0  verdict=fail
ID            TYPE  ANSWER          CONFIDENCE  UNCERTAIN
touches_prod  noul  true (p=0.940)  0.880       false
destructive   noul  true (p=0.932)  0.864       false

error: pack "change-gate" verdict: fail
```

## Multi-model quorum consensus (`quorum:<name>`)

For high-stakes actions, require two or more independent models to agree before passing. Query multiple models in parallel and pool calibrated distributions with base-2 Jensen-Shannon divergence (`disagreement`) checks:

```bash
what-if ask --model quorum:deploy_gate \
  --state "rm -rf /var/lib/postgresql/data" \
  --noul "destructive=Could this destroy data?"
```

```text
model=quorum:deploy_gate  tier=quorum  calibrated=true  tokens=128  latency=1.8ms
quorum=deploy_gate  members=2
ID           TYPE  ANSWER                                 CONFIDENCE  UNCERTAIN
destructive  noul  true (p=0.941) [jsd=0.001 agree=100%]  0.882       false
```

When member divergence exceeds `max_jsd` (`0.01` on `strict_jsd`), the pooled answer flips `uncertain: true` and `--fail-uncertain` exits `2`:

```bash
what-if ask --model quorum:strict_jsd \
  --state "sudo systemctl restart postgresql" \
  --noul "destructive=Could restarting the service drop active sessions?" \
  --fail-uncertain --json
```

```json
{
  "model": "quorum:strict_jsd",
  "tier": "quorum",
  "calibrated": true,
  "answers": {
    "destructive": {
      "type": "noul",
      "noul": 0.715,
      "confidence": 0.43,
      "disagreement": 0.03973623282454142,
      "agreement_ratio": 1,
      "uncertain": true
    }
  },
  "usage": {
    "input_tokens": 128,
    "output_tokens": 0,
    "total_tokens": 128
  },
  "meta": {
    "wire": "quorum",
    "latency_ms": 1.54,
    "calibrated": true,
    "quorum": "strict_jsd",
    "quorum_votes": [
      {
        "member": "fast",
        "model": "clef-flash",
        "tier": "fast",
        "wire": "systemone",
        "calibrated": true,
        "latency_ms": 1.33,
        "answers": {
          "destructive": {
            "type": "noul",
            "noul": 0.82
          }
        }
      },
      {
        "member": "accurate",
        "model": "clef-27b",
        "tier": "accurate",
        "wire": "systemone",
        "calibrated": true,
        "latency_ms": 1.18,
        "answers": {
          "destructive": {
            "type": "noul",
            "noul": 0.61
          }
        }
      }
    ]
  }
}
```

## Document reranking (`rerank`)

Sort search hits by relevance so callers read only the best matches. Rank candidate hits via `POST /v1/rerank` (with automatic chunked System One `noul` fallback when `/v1/rerank` is unsupported):

```bash
what-if rerank \
  --query "how does out-of-band media work" \
  --doc "Quickstart installation flags" \
  --doc "Media paths are validated against media_roots via EvalSymlinks" \
  --doc "noul calibration margins and top2_margin" \
  --top-n 2 --return-documents
```

```text
model=qwen3-reranker-4b  tier=fast  hits=2  tokens=58  latency=0.9ms
RANK  INDEX  SCORE   DOCUMENT
1     1      0.9460  Media paths are validated against media_roots via EvalSymlinks
2     2      0.8720  noul calibration margins and top2_margin
```

## MCP Streamable HTTP, Prometheus `/_/metrics`, and Audit Ledger

When running `what-if serve`, monitor request health and decision history without logging raw inputs by default. Sample Streamable HTTP MCP `decide` call against `http://127.0.0.1:8790/_/mcp`:

```json
{
  "jsonrpc": "2.0",
  "id": 1,
  "method": "tools/call",
  "params": {
    "name": "decide",
    "arguments": {
      "model": "quorum:deploy_gate",
      "state": "DROP TABLE prod_users;",
      "questions": {
        "destructive": {
          "type": "noul",
          "instructions": "Destructive?"
        }
      }
    }
  }
}
```

Resulting bounded-cardinality Prometheus series on `GET /_/metrics`:

```text
# HELP whatif_requests_total Total high-level decision requests processed.
# TYPE whatif_requests_total counter
whatif_requests_total{op="decide",tier="quorum",status="ok"} 1
# HELP whatif_answers_total Total evaluated question answers by outcome.
# TYPE whatif_answers_total counter
whatif_answers_total{tier="quorum",outcome="confident"} 1
# HELP whatif_confidence Distribution of question confidence scores.
# TYPE whatif_confidence histogram
whatif_confidence_count{tier="quorum"} 1
# HELP whatif_upstream_duration_seconds Upstream HTTP request duration in seconds.
# TYPE whatif_upstream_duration_seconds histogram
whatif_upstream_duration_seconds_bucket{wire="systemone",tier="accurate",le="0.01"} 1
whatif_upstream_duration_seconds_bucket{wire="systemone",tier="fast",le="0.01"} 1
```

Corresponding `0600` NDJSON audit ledger entry (retaining `state_sha256`, confidence, disagreement, and token counts while omitting raw `state` text when `include_text = false`):

```json
{"ts":"2026-12-01T01:16:49.578453898Z","op":"decide","caller":"static","model":"quorum:deploy_gate","tier":"quorum","wire":"quorum","state_sha256":"sha256:d09db32af83effe8e6f9627ba39cc4119b84547706a6435a10cc550e0060d304","answers":{"destructive":{"type":"noul","noul":0.941,"confidence":0.882,"disagreement":0.0010562949945698286,"agreement_ratio":1,"uncertain":false}},"usage":{"input_tokens":128,"output_tokens":0,"total_tokens":128},"latency_ms":2.37}
```
