#!/bin/bash
# Before `git commit`, check that the Go code is formatted and passes vet.
set -e

CMD=$(jq -r '.tool_input.command // ""')
[[ "$CMD" =~ ^[[:space:]]*git[[:space:]]+commit ]] || exit 0
[ -f backend/go.mod ] || exit 0

UNFORMATTED=$(cd backend && gofmt -l .)
if [ -n "$UNFORMATTED" ]; then
  printf 'Run gofmt -w on:\n%s\n' "$UNFORMATTED" >&2
  exit 2
fi
(cd backend && go vet ./...) >&2 || exit 2
