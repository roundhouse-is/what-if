---
type: Overview
title: Overview
description: What what-if is, why decision models act as bounded sensors rather than prose generators, and where it fits in agent and developer workflows.
status: stable
tags: [overview, decision-models, mcp]
---

# Overview

`what-if` exposes specialized **System One** and **OpenAI Decisions** models to AI agents over the Model Context Protocol (MCP) and to developers over a single static Go CLI.

## Why a decision model instead of a chat prompt?

When code or an AI agent needs to route a support ticket, gate a risky tool call, or filter a log stream, asking a chat LLM a yes-or-no question means paying for generated tokens, parsing prose or fragile JSON, and guessing whether the model was confident. A **decision model** turns that around: you pass raw evidence (text, JSON, images, audio, video, or PDFs) paired with closed typed questions (`noul`, `choice`, `score`, or `span`). In a single forward pass with zero output tokens generated, it scores every allowed answer so deterministic code can branch on the numbers or stop when confidence is low.

<img src="usage/assets/chat-vs-decision.svg" alt="Side-by-side comparison of a chat model versus a decision model with what-if. A chat model uses prompt and open generation, generates tokens on every call, and guesses when unsure, yielding free-form text or JSON with no confidence score. A decision model with what-if evaluates evidence plus a typed question in one pass, scoring true at 0.94 and false at 0.06 with confidence 0.88, and routing into confident true, uncertain, or confident false." width="640" height="324">

## Four question types

Every MCP tool and CLI command uses the same four question types. You can mix up to 400 independent questions in a single request pass:

| Type | Plain meaning | What you send | What comes back |
|---|---|---|---|
| `noul` | Yes or no (`true` / `false`) | A closed assertion (for example, `"Breaks the public API?"`) | Probability `p` in `[0, 1]`, `confidence = \|2p - 1\|`, and `uncertain` |
| `choice` | Pick one from mutually exclusive labels | 2 to 255 named options (including an escape option such as `other`) | Winning option, full `probabilities` map, `top2_margin`, `confidence`, and `uncertain` |
| `score` | Rate along an ordered scale | 2 to 10 ascending labels (for example, `["rude", "neutral", "polite"]`) | Weighted numeric `score`, `legend`, `probabilities`, `confidence`, and `uncertain` |
| `span` | Extract matching phrases from text (opt-in) | Named span labels when `enable_spans = true` or `--span` is set | Unicode code-point offsets (`start`, `end`), matched `text`, and per-span `score` |

> [!TIP]
> **`noul` is System One's calibrated yes/no type.** Prefer `noul` over a 2-option `choice` (`yes`/`no`) whenever a check has a binary answer: `noul` computes `confidence = |2p - 1|` directly from the true/false split and works with `what-if filter` and `what-if eval`.

## Core design posture

| Principle | How `what-if` applies it |
|---|---|
| **Decision model as a sensor** | Every `choice` answer includes `top2_margin = p1 - p2`; every `noul` answer includes `confidence = \|2p - 1\|`; low-confidence answers are flagged `uncertain: true` without discarding raw probabilities. |
| **Zero vendor lock-in** | Uses standard `Authorization: Bearer <key>` over `POST /v1/systemone`, `POST /v1/decisions`, and `POST /v1/rerank` with zero custom request headers. Works out of the box with Roundhouse, `llama.cpp`, `vLLM`, FastFlowLM, TypeSafe, OpenAI, OpenRouter, and Liquid AI. |
| **Out-of-band omni media** | Agents pass workspace file paths, never base64 strings. `what-if` checks symlink bounds, sniffs magic bytes, transcodes non-WAV audio via `ffmpeg` when configured, and encodes right before HTTP egress. |
| **Unified semantic tiers** | Callers may omit `model` (auto-routing text/image to `fast` and audio/video to `omni`), pick a tier (`fast`, `accurate`, `omni`), use a multi-model `quorum:<name>`, or pass an explicit upstream model ID unless locked by operator policy. |
| **Bundled Skill over MCP** | `skills/what-if/SKILL.md` ships embedded in the binary, is advertised via `io.modelcontextprotocol/skills` (`skills/list`, `skills/get`, `resources/read`, `resources/directory/read`) with SHA-256 digests, and is installable to local skill directories with `what-if init --skill --write`. |

## Architecture at a glance

```mermaid
flowchart LR
  Caller["Agent or CLI"] -->|"paths + questions"| WhatIf["what-if<br/>tiers + media + conf"]
  WhatIf -->|"/v1/systemone<br/>/v1/decisions<br/>/v1/rerank"| Endpoint["Endpoint"]
  Endpoint -->|"probabilities"| WhatIf
  WhatIf -->|"answers + uncertain"| Caller
```

## Non-goals

- `what-if` does not run PyTorch, weights, or local model inference inside its own process; inference runs behind an HTTP endpoint.
- `what-if` does not accept inline base64 media payloads from MCP tool callers.
- `what-if` does not replace deterministic rules, regexes, arithmetic, or OS sandboxes.

> [!IMPORTANT]
> **Keep deterministic checks in code and high-stakes ambiguity with people.** Never ask a decision model to count items, evaluate regexes, or compare numbers, and always fail closed or ask a human when a safety or approval gate returns `uncertain: true`.
