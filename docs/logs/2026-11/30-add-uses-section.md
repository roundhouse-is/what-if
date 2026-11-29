---
type: Log
title: "Add a uses section to the landing page"
description: "Added a 'Where it sits in your agent's work' section: a flow from an agent's fork through what-if to act or ask, and a table of agent moments mapped to tools."
status: stable
tags: [log, site]
---

# Add a uses section to the landing page

People new to decision models asked what they would use what-if for, so the landing page now answers that right after the hero, from the agent's side rather than the model's.

- A flow drawing of one fork in an agent's work: the agent reviewing PR #412 asks "Safe to merge?", passes the diff and a screenshot by path to `decide`, then merges when the answer is confident or asks a person when it is uncertain. It continues the hero's `decide` example, and its values are labelled as examples.
- A table of moments in an agent's work (merging a change, a batch of new messages, reading docs, choosing a rollout plan, checking a recording or a PDF) mapped to `decide`, `rerank` and `what_if`, with what the agent does next.
- One line on the bundled skill: it teaches the agent to ask closed questions and to stop when an answer is uncertain; decisions about people, money and contracts stay with a person.
- Plain HTML and CSS from the shared palette, so it follows the theme, stays within the CSP and reads as text to assistive tech. The flow and the table stack on narrow screens. A "Uses" link joins the top nav.
- A first version drew one batch call as rows with rules for reading the numbers; it described decision models in general more than what the MCP server adds, so the flow replaced it.
