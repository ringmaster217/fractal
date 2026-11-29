#!/usr/bin/env bash
# PostToolUse hook: format the single file that was just edited.
# Fast and file-scoped on purpose; full lint and tests run at commit/PR time.
set -uo pipefail

file=$(jq -r '.tool_input.file_path // empty')
[[ -z "$file" || ! -f "$file" ]] && exit 0

root=${CLAUDE_PROJECT_DIR:-$PWD}

case "$file" in
  *.go)
    gofmt -w "$file"
    ;;
  *.proto)
    (cd "$root" && buf format -w "$file")
    ;;
  "$root"/web/*.ts | "$root"/web/*.html | "$root"/web/*.scss | "$root"/web/*.json)
    prettier="$root/web/node_modules/.bin/prettier"
    [[ -x "$prettier" ]] && (cd "$root/web" && "$prettier" --write --log-level warn "$file")
    ;;
esac
exit 0
