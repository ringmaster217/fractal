# intent/

Design history for Fractal, following the AI-native SDLC playbook. Every non-trivial change gets a folder, `NNNN-short-slug/`, and moves through three committed files. Each one is the input for the next stage:

| Stage | File | Produced by | Accepted when |
| --- | --- | --- | --- |
| Plan | `intent.md` | Brainstorm, issue, or incident (`write-intent` skill) | The maintainer agrees the problem is worth solving |
| Design | `spec.md` | Claude from `intent.md` (`write-spec` skill) | Requirements and API shape are agreed and flagged concerns are resolved |
| Build | `plan.md` | Claude in plan mode from `intent.md` and `spec.md` (`write-plan` skill) | Someone who never saw the conversation could implement from it alone |

Then the implementation PR is opened, linking the folder.

## Rules

- **Status** lives in `intent.md`'s `Status:` line: `Draft`, `Accepted`, `Specified`, `Planned`, `Done`, or `Rejected`. Update it as the change moves along.
- **Numbering**: next free four-digit number. Never reuse or renumber.
- **Source of truth**: the repo. GitHub issues and discussions are where requests start. Once accepted, an issue becomes an `intent.md` that links it (`Issue: #123`).
- **Drift**: if the implementation departs from `plan.md`, update `plan.md` in the same commit. If the spec turns out wrong, update `spec.md` and note why.
- **Small changes** (bug fixes, docs, dependency bumps) skip this. Bug fixes still start with a failing test.
