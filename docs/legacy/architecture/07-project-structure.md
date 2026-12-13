# Структура проекта

```
newsroom/
├── cmd/                              # Entry points (тонкие main.go)
│   ├── duplicate-detector/
│   ├── event-manager/
│   ├── merge-worker/
│   ├── fact-checker/
│   ├── editor/
│   ├── formatter/
│   ├── publisher/
│   ├── analytics/
│   ├── memory-manager/
│   ├── admin-bot/
│   ├── api-gateway/
│   ├── ai-orchestrator/
│   └── newsroom-mcp/
│
├── internal/                         # Private application code
│   ├── domain/                       # Entities, VOs, domain events, errors
│   │   ├── event/
│   │   ├── channel/
│   │   ├── source/
│   │   ├── draft/
│   │   ├── publication/
│   │   ├── analytics/
│   │   └── admin/
│   │
│   ├── application/                  # Use cases, ports (interfaces)
│   │   ├── ports/                    # Repository & service interfaces
│   │   ├── ingest/
│   │   ├── editorial/
│   │   ├── publication/
│   │   ├── analytics/
│   │   └── admin/
│   │
│   └── infrastructure/               # Adapters (implements ports)
│       ├── postgres/
│       ├── redis/
│       ├── nats/
│       ├── telegram/
│       ├── openrouter/
│       ├── hermes/
│       └── mcp/
│
├── pkg/                              # Public reusable packages
│   ├── config/
│   ├── logger/
│   ├── health/
│   ├── idempotency/
│   ├── retry/
│   ├── telemetry/
│   └── telegramfmt/                  # Telegram markup validation
│
├── services/                         # Non-Go services
│   └── telethon-collector/           # Python
│       ├── Dockerfile
│       ├── pyproject.toml
│       ├── collector/
│       │   ├── main.py
│       │   ├── listener.py
│       │   ├── normalizer.py
│       │   └── publisher.py
│       └── tests/
│
├── proto/                            # Protobuf schemas (Phase 6)
│   ├── ingest/v1/
│   ├── editorial/v1/
│   └── publication/v1/
│
├── migrations/                       # SQL migrations (goose)
│   └── *.sql
│
├── deployments/
│   ├── docker-compose.yml
│   ├── docker-compose.dev.yml
│   ├── .env.example
│   └── hermes/
│       ├── config.yaml
│       └── agents/
│           ├── duplicate-agent.yaml
│           ├── merge-agent.yaml
│           ├── fact-checker-agent.yaml
│           ├── editor-agent.yaml
│           ├── formatter-agent.yaml
│           ├── publisher-agent.yaml
│           └── memory-agent.yaml
│
├── docs/
│   └── architecture/
│
├── scripts/
│   ├── migrate.sh
│   └── seed-dev.sh
│
├── go.mod
├── go.sum
├── Makefile
└── README.md
```

## Clean Architecture Layers

```
┌─────────────────────────────────────────────┐
│  cmd/* (main)                               │  ← Wiring, DI, graceful shutdown
├─────────────────────────────────────────────┤
│  internal/infrastructure/*                  │  ← Adapters (PG, NATS, TG, AI)
├─────────────────────────────────────────────┤
│  internal/application/*                     │  ← Use cases, orchestration
├─────────────────────────────────────────────┤
│  internal/domain/*                          │  ← Pure business logic
└─────────────────────────────────────────────┘
         ▲                    │
         │    depends on      ▼
    interfaces only        external world
```

**Dependency Rule**: domain ← application ← infrastructure ← cmd

## Go Module

```
module github.com/timofey/newsroom
```

## Dependency Injection

Manual DI в `cmd/*/main.go` (no heavy framework):

```go
// Pattern per service
func main() {
    cfg := config.Load()
    log := logger.New(cfg)
    pg := postgres.NewPool(cfg)
    nats := natsclient.New(cfg)
    
    repo := postgres.NewEventRepository(pg)
    ai := hermes.NewOrchestrator(cfg)
    uc := editorial.NewDuplicateDetectionUseCase(repo, ai, nats)
    
    server := worker.New(uc, nats, log)
    server.Run(ctx)
}
```

## Shared vs Service-Specific

| Code | Location |
|------|----------|
| Event entity | `internal/domain/event/` |
| Duplicate detection use case | `internal/application/editorial/` |
| Duplicate detector NATS consumer | `cmd/duplicate-detector/` |
| Event PG repository | `internal/infrastructure/postgres/` |

Каждый `cmd/*` — отдельный binary, shared libraries через `internal/` и `pkg/`.

## Naming Conventions

| Element | Convention | Example |
|---------|------------|---------|
| Package | lowercase, single word | `event`, `channel` |
| Interface | noun or -er | `EventRepository`, `AIOrchestrator` |
| Use case | verb phrase | `DetectDuplicate`, `PublishDraft` |
| NATS subject | dot-separated | `newsroom.editorial.event.updated.v1` |
| Config env | SCREAMING_SNAKE | `POSTGRES_DSN`, `NATS_URL` |

## Testing Structure

```
internal/domain/event/event_test.go          # Unit
internal/application/editorial/dedup_test.go # Unit with mocks
internal/infrastructure/postgres/event_integration_test.go  # Integration (testcontainers)
```

## Makefile Targets (planned)

```makefile
make infra-up      # docker compose up postgres redis nats
make migrate       # apply migrations
make build         # build all cmd/*
make test          # unit + integration
make lint          # golangci-lint
make run-collector # telethon collector
```
