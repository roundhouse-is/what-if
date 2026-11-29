---
type: Guide
title: Quickstart
description: Connect what-if to an MCP client, local llama.cpp or Roundhouse gateway, or terminal workflow.
status: stable
tags: [guide, quickstart, mcp, cli]
---

# Quickstart

## Prerequisites

- An upstream decision endpoint (`Roundhouse`, `llama.cpp`, `vLLM`, FastFlowLM, TypeSafe, OpenAI, OpenRouter, or Liquid AI).
- Optional: `ffmpeg` on `PATH` if you pass compressed audio files (`.mp3`, `.m4a`, `.ogg`, `.flac`) instead of `.wav`.

## Connect via MCP (`stdio`)

Configure your MCP client with the `what-if` binary:

```json
{
  "mcpServers": {
    "what-if": {
      "command": "what-if",
      "args": ["mcp"],
      "env": {
        "WHAT_IF_BASE_URL": "http://127.0.0.1:7700",
        "WHAT_IF_API_KEY": "your-api-key",
        "WHAT_IF_MODEL": "clef-flash",
        "WHAT_IF_MODEL_OMNI": "clef-omni"
      }
    }
  }
}
```

## Run as an HTTP service

```bash
what-if serve --listen 127.0.0.1:8790
```

- MCP Streamable HTTP endpoint: `http://127.0.0.1:8790/_/mcp`
- Liveness check: `http://127.0.0.1:8790/healthz`

## Run from the CLI

```bash
what-if ask \
  --state "Card charged twice for March invoice." \
  --noul "urgent=Does the customer require a response today?" \
  --choice "team=Route the ticket|billing:Invoices and charges,support:Product help,other:Anything else" \
  --score "tone=Assess politeness|rude,neutral,polite"
```
