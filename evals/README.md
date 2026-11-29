# evals/

Checks on the AI tooling itself: `CLAUDE.md`, `.claude/skills/`, `.claude/agents/`, and `.claude/hooks/`. When that configuration changes, these confirm Claude still behaves as intended. Examples:

- Asking Claude to "add a field to SystemInfo" edits `proto/`, runs `make proto`, and never touches `server/gen/`
- `write-intent` produces a file with exactly the template headings
- The protect-generated hook blocks edits to every generated path

Empty for now. Add an eval whenever Claude makes the same mistake twice (alongside the `CLAUDE.md` fix), and whenever an incident traces back to agent-written code.
