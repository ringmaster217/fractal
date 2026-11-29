---
name: write-spec
description: Produce intent/NNNN-slug/spec.md from an accepted intent.md. Use when the user asks to spec, design, or write requirements for an intent.
---

# Write a spec

Input: an `intent.md` with `Status: Accepted`. If it isn't accepted, stop and say so.

1. Read the intent, the root `CLAUDE.md`, and the code it affects. If the change touches the API, also load the `api-design` skill.
2. Write `spec.md` next to the intent:

```markdown
# Spec: <title>

From: `intent.md` (<date of intent commit>)

## Requirements
<Numbered R1, R2, …. Each is testable. Use MUST/SHOULD.>

## Non-goals
<What this deliberately does not do.>

## Design
### API
<New or changed RPCs, messages and HTTP paths, as proto snippets. Note breaking-change impact.>
### Server
<Packages affected and the data flow.>
### Web / clients
<UI and client changes.>
### Media pipeline
<If relevant: impact on transcoding and packaging. Must keep CMAF output manifest-agnostic.>

## Concerns
<Flag anything about security, privacy, performance, licensing (codecs, dependencies) or UX that needs a human decision. Write "None" if there are none.>

## Acceptance criteria
<Observable checks that prove R1..Rn. These become the "Proof" section of the plan.>

## Open questions
```

3. Resolve the intent's open questions or carry them forward explicitly.
4. Update the intent's `Status:` to `Specified` only after the user accepts the spec.
5. Don't plan file-level work here. That belongs in `plan.md`.
