---
type: Log
title: "Show hooks and filter on the landing page"
description: "Turned the landing page's uses flow into three tabs (in the loop, before tool calls, in your shell) and added a four-step path from a question to a gate on the integrations page."
status: stable
tags: [log, site, hooks, filter]
---

# Show hooks and filter on the landing page

The features that landed since the uses section shipped were invisible to a first-time visitor, so the landing page now shows the two that change where what-if sits in your work.

- The "Where it sits in your agent's work" flow became three tabs with one fixed height: "In the loop" (the PR #412 `decide` flow), "Before tool calls" (a `pre-tool-use` hook runs the `tool-call-safety` pack, and the call runs, asks you, or is blocked) and "In your shell" (`git log | what-if filter`, with confident matches on stdout and uncertain lines on stderr, and grep's exit codes). A new square "Fail" status pairs the crit colour with a word.
- The "Your agent is / It calls / Then" table was cut; the tabs, the hero and the tools list carry those moments.
- Smaller features fold into existing sections: a "Checking it" row pointing at `what-if eval`, the tier retry in the cost row, packs and lint beside the bundled skill, `what-if init --client` and an agent hook tab in the quickstart, baseline deltas in the hero's `what_if` answer, JSON object documents in the rerank example, and metrics, traces and the audit log beside the endpoints.
- `docs/usage/integrations.md` opens with "From a question to a gate": save a pack, lint it, measure it with `eval`, then gate tool calls with the hook, as a four-panel SVG diagram that follows the reader's light or dark setting, and a numbered table that links to each recipe.
