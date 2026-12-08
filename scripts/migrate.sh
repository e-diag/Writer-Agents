#!/usr/bin/env sh
set -eu

DSN="${POSTGRES_DSN:-postgres://newsroom:changeme@localhost:5432/newsroom?sslmode=disable}"

go run github.com/pressly/goose/v3/cmd/goose@v3.24.1 \
  -dir migrations \
  postgres "$DSN" \
  "$@"
