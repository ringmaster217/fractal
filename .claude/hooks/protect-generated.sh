#!/usr/bin/env bash
# PreToolUse hook: block hand edits to generated code.
# Generated files must change only via `make proto`.
set -euo pipefail

file=$(jq -r '.tool_input.file_path // .tool_input.notebook_path // empty')
[[ -z "$file" ]] && exit 0

rel=${file#"${CLAUDE_PROJECT_DIR:-$PWD}/"}

case "$rel" in
  server/gen/* | api/openapi/* | web/src/app/api/* | buf.lock)
    echo "Blocked: $rel is generated. Edit proto/ and run 'make proto' instead (see the proto-change skill)." >&2
    exit 2
    ;;
esac
exit 0
