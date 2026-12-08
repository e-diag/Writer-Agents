#!/usr/bin/env sh
set -eu

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

mkdir -p bin

while IFS= read -r svc || [ -n "${svc:-}" ]; do
  [ -z "$svc" ] && continue
  echo "==> building $svc"
  CGO_ENABLED=0 go build -ldflags="-s -w" -o "bin/$svc" "./cmd/$svc"
done < "$ROOT/scripts/ci/go-services.txt"

echo "All Go services built successfully."
