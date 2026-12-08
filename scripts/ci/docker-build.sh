#!/usr/bin/env sh
set -eu

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

REGISTRY="${REGISTRY:-ghcr.io}"
IMAGE_PREFIX="${IMAGE_PREFIX:-newsroom}"
TAG="${TAG:-local}"

owner="$(echo "${GITHUB_REPOSITORY:-local/newsroom}" | cut -d/ -f1 | tr '[:upper:]' '[:lower:]')"
base="${REGISTRY}/${owner}/${IMAGE_PREFIX}"

echo "Building images with tag: ${TAG} (owner: ${owner})"

while IFS= read -r svc || [ -n "${svc:-}" ]; do
  [ -z "$svc" ] && continue
  image="${base}-${svc}:${TAG}"
  echo "==> docker build ${image}"
  docker build \
    -f deployments/Dockerfile.service \
    --build-arg "SERVICE=${svc}" \
    -t "${image}" \
    .
done < "$ROOT/scripts/ci/go-services.txt"

telethon_image="${base}-telethon-collector:${TAG}"
echo "==> docker build ${telethon_image}"
docker build -f services/telethon-collector/Dockerfile -t "${telethon_image}" services/telethon-collector

echo "All Docker images built successfully."
