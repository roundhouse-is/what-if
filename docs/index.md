---
okf_version: "0.2"
---

# what-if

`what-if` is a single static Go binary (MCP server and CLI) that asks decision models closed questions about text, JSON, images, audio, video, or PDFs and returns calibrated probabilities and confidence scores in one pass. It talks over standard `POST /v1/systemone`, `POST /v1/decisions`, and `POST /v1/rerank` endpoints with zero vendor-specific request headers.

> [!NOTE]
> `what-if` runs no model weights inside its own process. Point it at Roundhouse, `llama.cpp`, `vLLM`, FastFlowLM, TypeSafe, OpenAI, OpenRouter, or Liquid AI.

## Where to start

| If you want to... | Read |
|---|---|
| Understand decision models, `noul`/`choice`/`score`/`span`, and how `what-if` works | [Overview](overview.md) |
| Install the binary, run `what-if doctor`, and make your first CLI or MCP call | [Quickstart](usage/quickstart.md) |
| Learn how confidence, `top2_margin`, and phrasing rules avoid silent drift | [Question design](usage/question-design.md) |
| Wire an MCP host, save Decision Packs, and add agent or CI gates | [Integrations and hooks](usage/integrations.md) |
| Browse runnable CLI, `filter`, VCR replay, `eval`, `lint`, and quorum outputs | [Usage examples and demos](usage/examples.md) |

## Sections

- [Overview](overview.md) - What `what-if` solves, non-goals, and design invariants.
- [Usage](usage/index.md) - Quickstart setup for MCP, CLI, and question design rules.
- [Architecture](architecture/index.md) - Pipeline components, wire selection, and media containment.
- [Reference](reference/index.md) - MCP tool schemas, configuration precedence, and CLI flags.
- [Decisions](adr/index.md) - Architecture decision records, one decision per page.
- [Contribution](contribution/index.md) - Development workflow and verification gates.
- [Change log](log.md) - Evolution of this documentation bundle.
