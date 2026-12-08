#!/usr/bin/env sh
set -eu

DEPLOY_PATH="${DEPLOY_PATH:-/opt/newsroom}"
IMAGE_TAG="${IMAGE_TAG:?IMAGE_TAG is required}"
IMAGE_OWNER="${IMAGE_OWNER:?IMAGE_OWNER is required}"
REGISTRY="${REGISTRY:-ghcr.io}"

cd "${DEPLOY_PATH}/deployments"

export IMAGE_TAG
export IMAGE_OWNER
export REGISTRY

if [ ! -f .env ]; then
  echo "ERROR: ${DEPLOY_PATH}/deployments/.env not found"
  exit 1
fi

echo "==> Pull images (owner=${IMAGE_OWNER}, tag=${IMAGE_TAG})"
docker compose -f docker-compose.prod.yml pull

echo "==> Run migrations"
docker compose -f docker-compose.prod.yml run --rm migrate

echo "==> Start stack"
docker compose -f docker-compose.prod.yml up -d --remove-orphans

echo "==> Status"
docker compose -f docker-compose.prod.yml ps
