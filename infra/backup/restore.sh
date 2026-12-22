#!/usr/bin/env bash
# Replace the instance's database with a dump: restore.sh <file>
# `make restore` asks for confirmation before calling this. OFFBOOK_COMPOSE is
# the compose command of the instance; Postgres must be running.
set -euo pipefail

file="${1:?usage: restore.sh <file>}"
# shellcheck disable=SC2206  # a controlled value, split into words on purpose
compose=( ${OFFBOOK_COMPOSE:?set by the Makefile} )

"${compose[@]}" exec -T postgres sh -c '
	dropdb -U "$POSTGRES_USER" --if-exists --force "$POSTGRES_DB" &&
	createdb -U "$POSTGRES_USER" "$POSTGRES_DB" &&
	pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --no-owner --exit-on-error
' < "$file"
echo "Restored $file. Restart the backend so it reconnects: command make deploy"
