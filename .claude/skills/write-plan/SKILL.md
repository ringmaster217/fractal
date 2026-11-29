---
name: write-plan
description: Produce intent/NNNN-slug/plan.md from an accepted spec.md before implementing. Use in plan mode or when the user asks to plan implementation of a specified change.
---

# Write a plan

Input: `intent.md` and an accepted `spec.md` in the same folder.

1. Read both, plus the subfolder `CLAUDE.md` for every component touched.
2. Write `plan.md` next to them:

```markdown
# Plan: <title> (from intent.md <date>)

## Files that change
<Bullets: path, then one line on what changes. Include proto/ and note that generated files change via `make proto`.>

## Order of work
<Numbered steps. Each step leaves the build green. Proto changes and `make proto` come first.>

## Risks
<What could go wrong, plus mitigations. Include breaking-change risk.>

## Proof
<The exact tests and commands that show the spec's acceptance criteria are met. Bug fixes start with a failing test.>
```

3. Keep iterating until someone who never saw this conversation could implement from the plan alone.
4. Don't edit code until the user accepts the plan. Then set the intent's `Status:` to `Planned`.
5. During implementation, if the work departs from the plan, update `plan.md` in the same commit.
