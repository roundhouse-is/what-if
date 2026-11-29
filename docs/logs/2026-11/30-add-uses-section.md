---
type: Log
title: "Add a uses section to the landing page"
description: "Added a 'What would I use it for?' section: one batch call drawn as rows with an uncertain answer, three rules for reading the numbers, and a table of jobs mapped to tools."
status: stable
tags: [log, site]
---

# Add a uses section to the landing page

People new to decision models asked what they would use what-if for, so the landing page now answers that right after the hero.

- One `decide` call drawn as rows: three support messages, one yes-or-no question, two confident answers and one marked uncertain for a person to read. Values are labelled as examples.
- Three rules for reading the result: the number is how sure the model is, uncertain means a person looks, and it sorts while people decide.
- A table of jobs (check before an agent acts, sort incoming work, screen a list, check a file, read the best sources first, compare options) mapped to `decide`, `rerank` and `what_if`, with an example question for each.
- Plain HTML and CSS from the shared palette, so it follows the theme, stays within the CSP and reads as text to assistive tech. Rows and the table stack on narrow screens. A "Uses" link joins the top nav.
