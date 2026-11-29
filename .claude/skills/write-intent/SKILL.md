---
name: write-intent
description: Capture a proposed change as intent/NNNN-slug/intent.md. Use when the user wants to start a new feature, turn an issue or idea into an intent, or record a problem worth solving.
---

# Write an intent

1. Brainstorm with the user until the **problem** is concrete. An intent describes the problem and the desired outcome, not a solution. Push back on solution-first framing.
2. Pick the next free number: `ls intent/` and add 1 to the highest `NNNN`. The slug is 2–4 kebab-case words.
3. Write `intent/NNNN-slug/intent.md` using exactly this template:

```markdown
# Intent: <title>

Author: <name> (with Claude)
Status: Draft
Issue: <#123 or "none">

## Problem
<What is wrong or missing, for whom, and the evidence. 1–3 paragraphs.>

## Proposed outcome
<What is true when this is done, observable and testable. No implementation detail.>

## Affected users and systems
<Bullets: user groups, and components (server, web, android, proto/API, media pipeline).>

## Constraints
<Hard limits: compatibility, performance, deployment simplicity, licensing, etc.>

## Open questions
<Bullets. Anything that must be resolved before or during the spec.>
```

4. Show the user the draft and ask them to correct it. The maintainer decides whether it's accepted, so don't set `Status: Accepted` yourself.
5. Don't write a spec in the same step unless asked.
