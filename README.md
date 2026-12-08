# AI Newsroom

Production-ready платформа автономной AI-редакции для Telegram-каналов.

## Статус

**Все фазы реализованы** (Phase 0–6)

## Архитектура

Event-centric pipeline из 14 сервисов:

```
telethon-collector → duplicate-detector → event-manager → merge-worker
→ fact-checker → editor → formatter → publisher → analytics → memory-manager
```

Управление: **admin-bot** + **api-gateway**  
AI: **ai-orchestrator** (OpenRouter) + **newsroom-mcp** (domain tools)

## Быстрый старт

```bash
cp deployments/.env.example deployments/.env
# Заполните OPENROUTER_API_KEY, TELEGRAM_BOT_TOKEN, TELETHON_API_ID/HASH

make compose-up    # Docker: infra + migrate + все сервисы
make migrate       # Локальные миграции
make build         # Сборка всех Go-бинарников
```

## Сервисы

| Сервис | Порт | Назначение |
|--------|------|------------|
| api-gateway | 8080 | REST API |
| ai-orchestrator | 8091 | Embeddings + LLM |
| newsroom-mcp | 8092 | Domain tools для Hermes |
| admin-bot | — | Telegram UI |

## Pipeline NATS subjects

- `newsroom.ingest.signal.received.v1`
- `newsroom.editorial.duplicate.resolved.v1`
- `newsroom.editorial.event.updated.v1`
- `newsroom.editorial.event.merged.v1`
- `newsroom.editorial.event.verified.v1`
- `newsroom.editorial.event.edited.v1`
- `newsroom.editorial.draft.ready.v1`
- `newsroom.publication.completed.v1`
- `newsroom.analytics.snapshot.created.v1`

## Документация

[docs/architecture/](docs/architecture/)

## CI/CD

GitHub Actions: lint → test → migrate → build → docker → **deploy** (только `main`/`master`).

Подробнее: [docs/ci-cd.md](docs/ci-cd.md)

```bash
make test      # unit tests
make lint      # golangci-lint
make migrate   # apply migrations locally
```

## License

Private
