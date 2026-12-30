# Fractal factory

`plan` → `plan-review` → `implement` (gate: `make check`) → `review` → `publish`
(opens the pull request). `fctl graph` draws it.

Once per machine:

    docker build -t fractal-factory-runner:1 images/runner
    claude setup-token
    fctl auth login
    fctl auth github
    fctl auth check

Run a task from this directory:

    fctl run --timeout 4h "Do task 06 in plan.md. Read the sections 'Decisions' and 'Rules for every task' first."

If the planner has questions, fctl asks them on the terminal. Without a
terminal the run stops (exit 3); answer with
`fctl runs resume <id> --answer "..."`.

Do not pass `--deliver`: it overrides every stage, so the loop stages would push
unreviewed work.

Workers clone the repository from GitHub, so push anything a task depends on
first.
