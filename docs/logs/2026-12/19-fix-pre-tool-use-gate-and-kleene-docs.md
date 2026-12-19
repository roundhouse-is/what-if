---
type: Log
title: "Fail closed pre-tool-use hook on exit 2 and clarify Kleene docs"
description: "Changed pre-tool-use.sh to exit 2 on fail, uncertain, empty stdin, and errors instead of fail-open exit 1, and corrected Strong Kleene pass_if uncertainty documentation."
status: stable
tags: [log, hooks, docs, packs]
---

# Fail closed pre-tool-use hook on exit 2 and clarify Kleene docs

Updated the emitted `pre-tool-use.sh` safety gate recipe and integration docs so every non-pass outcome fails closed with `exit 2`, and corrected documentation describing Strong Kleene 3-valued uncertainty propagation in `pass_if`.

## Summary of changes

- Updated `preToolUseRecipeScript` in `internal/cli/init_recipes.go` to exit `2` on empty/whitespace payloads, `uncertain`, `fail`, invalid config, and upstream errors, avoiding `exit 1` because Claude Code, Cursor, and Gemini CLI treat `exit 1` as non-blocking (fail-open).
- Added `TestPreToolUseRecipeExitCodes` in `internal/cli/init_recipes_hook_test.go` exercising the emitted hook via `what-if init --recipe pre-tool-use --write` across exit codes `0`, `2`, `1`, empty stdin, and whitespace stdin.
- Added `TestKleenePassIfUncertaintyPropagation` in `internal/pack/kleene_gate_test.go` demonstrating that bare `!destructive && !secret_exposure` propagates uncertainty to `"uncertain"`, whereas adding `!q.uncertain` turns it into `"fail"` under Strong Kleene (`false && unknown == false`).
- Updated [Integrations and hooks](../../usage/integrations.md) and `site/index.html` to reflect the `exit 0` / `exit 2` contract and bare `pass_if` uncertainty propagation.
