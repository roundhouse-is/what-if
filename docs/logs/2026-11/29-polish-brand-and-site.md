---
type: Log
title: "Polish the brand, landing page and docs theme"
description: "Aligned the site with the shared agync design language: stone and zinc neutrals with a cerulean accent, a new fork mark, one palette for landing and docs, and a rewritten landing page."
status: stable
tags: [log, site, brand, theme]
---

# Polish the brand, landing page and docs theme

Brought the site in line with the design language shared with Roundhouse, Tendril and Nocturne.

## Summary of changes

- New mark: a filled state square forking into a picked (filled) and an unpicked (outlined) answer, on a 26 by 20 grid in `site/brand/mark.svg`. Square accent tile for the favicon and touch icon; a 1200 by 630 social card in `site/brand/card.html`, rendered by the new `make site/brand` target.
- One palette in `site/assets/css/tokens.css` for the landing page and the docs. `make docs/render` stages it into the theme with `site/theme/tokens.wiki.css`; the duplicated theme fonts are now copied from `site/assets/fonts`. Fixed the docs focus ring, which was set to an invalid value, and the docs mark, which was drawn in `currentColor` and so black in the dark theme.
- Rewrote `site/index.html`: plain-language hero, a tabbed request and answer readout for `decide`, `what_if` and `rerank` that keeps its height when switching, a chat-model comparison, the four tools, the call flow, media handling, setup tabs, scope and non-goals, and supported endpoints. Example numbers follow the real confidence and margin formulas.
- Skip link, en-GB, Open Graph and touch icons, an icon theme toggle that shares the docs' `wiki-theme` key, keyboard-operable tabs, and text Copy buttons. Inline styles removed to fit the CSP.
- Updated `docs/contribution/development.md` with the site and brand rules.
- Second pass for lower cognitive load: cut the landing page from nine sections to seven, with shorter copy. Media folds into "How it works" and the scope notes fold into "Works with". Every code box keeps the same height across its tabs at 320, 390, 768 and 1280 px. Touch targets are at least 44 px and nothing scrolls sideways at 320 px. Tab panels are hidden from assistive tech only after the script has run.
- Marked what-if as a Roundhouse project on the landing page, the social card, the README and the docs nav, and added a short nod to Professor Farnsworth's What-If Machine.
- Moved the site to `what-if.roundhouse.is`; the canonical, Open Graph, sitemap and docs nav links follow. Cloudflare Workers Builds now builds and deploys it, and the GitHub workflow only checks the build. Without podman, `make docs/render` downloads the pinned okf-wiki v1.3.0 release and verifies its checksum; the pinned image renders byte-identical output.
- Added an original pixel-art professor beside the What-If Machine quote: a 40 by 46 grid of seven paths coloured from the palette, so it follows the theme; decorative and hidden from assistive tech.
