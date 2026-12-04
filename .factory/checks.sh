#!/usr/bin/env bash
# The repo's checks. Exit 0 only when the branch is fit to review.
# Runs with a job's worktree as the working directory. Non-interactive; rewrites nothing tracked.
# Mirrors .github/workflows/{proto,server,web}.yml.
set -euo pipefail

# Dependencies
npm --prefix web ci --prefer-offline --no-audit --no-fund

# Proto and Go: buf lint/format, gofmt, go vet
make lint

# Proto contract: JSON-wire and OpenAPI breaking changes against the base branch
make breaking BASE_REF=origin/main

# Go tests (race, as in CI)
(cd server && go test -race ./...)

# Web: prettier (generated client excluded), tests, then the UI build and embedded server build
(cd web && npx prettier --check "src/**/*.{ts,html,scss}" "!src/app/api/**")
npm --prefix web test -- --watch=false
make build
