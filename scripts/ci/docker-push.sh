#!/usr/bin/env sh
set -eu

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

REGISTRY="${REGISTRY:-ghcr.io}"
IMAGE_PREFIX="${IMAGE_PREFIX:-newsroom}"
TAG="${TAG:?TAG is required}"

owner="$(echo "${GITHUB_REPOSITORY}" | cut -d/ -f1 | tr '[:upper:]' '[:lower:]')"
base="${REGISTRY}/${owner}/${IMAGE_PREFIX}"

while IFS= read -r svc || [ -n "${svc:-}" ]; do
  [ -z "$svc" ] && continue
  image="${base}-${svc}:${TAG}"
  echo "==> pushing ${image}"
  docker push "${image}"
  docker tag "${image}" "${base}-${svc}:latest"
  docker push "${base}-${svc}:latest"
done < "$ROOT/scripts/ci/go-services.txt"

telethon_image="${base}-telethon-collector:${TAG}"
docker push "${telethon_image}"
docker tag "${telethon_image}" "${base}-telethon-collector:latest"
docker push "${base}-telethon-collector:latest"

echo "All images pushed."
