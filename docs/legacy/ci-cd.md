# CI/CD

## Pipeline

```
lint ──┐
test ──┼──> build-go ──┐
       │                ├──> docker-build ──> publish ──> deploy (main only)
migrate┘                │
python-check ───────────┘
```

- **PR**: lint, test, migrate, build, docker build (без push/deploy)
- **Push to main/master**: полный цикл + push в GHCR + deploy

## GitHub Secrets (Settings → Secrets → Actions)

| Secret | Описание |
|--------|----------|
| `DEPLOY_HOST` | IP или hostname сервера |
| `DEPLOY_USER` | SSH пользователь (например `deploy`) |
| `DEPLOY_SSH_KEY` | Приватный SSH ключ |
| `DEPLOY_PORT` | SSH порт (опционально, default 22) |
| `DEPLOY_PATH` | Путь на сервере (опционально, default `/opt/newsroom`) |

`GITHUB_TOKEN` используется автоматически для push в GHCR.

## GitHub Environment

Создайте environment **production** (Settings → Environments):
- Required reviewers (опционально)
- Deployment branches: `main`, `master`

## Подготовка сервера

```bash
# 1. Клонировать репозиторий
sudo mkdir -p /opt/newsroom && sudo chown $USER:$USER /opt/newsroom
git clone <repo-url> /opt/newsroom
cd /opt/newsroom

# 2. Настроить env
cp deployments/.env.example deployments/.env
nano deployments/.env

# 3. Авторизовать GHCR (для pull private images)
echo $GITHUB_PAT | docker login ghcr.io -u USERNAME --password-stdin

# 4. Первый запуск (локальная сборка или pull)
docker compose -f deployments/docker-compose.prod.yml up -d
```

## Образы в GHCR

Формат: `ghcr.io/<owner>/newsroom-<service>:<sha>`

Примеры:
- `ghcr.io/timofey/newsroom-api-gateway:abc1234`
- `ghcr.io/timofey/newsroom-telethon-collector:abc1234`

## Локальный запуск CI-скриптов

```bash
bash scripts/ci/build-go.sh
bash scripts/ci/docker-build.sh   # TAG=local GITHUB_REPOSITORY=user/newsroom
go test -race ./...
golangci-lint run ./...
```

## Makefile

```bash
make test
make lint
make migrate
make build
```
