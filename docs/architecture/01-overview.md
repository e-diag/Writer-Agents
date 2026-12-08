# AI Newsroom — Архитектурный обзор

## Vision

AI Newsroom — event-centric платформа автономной AI-редакции для Telegram-каналов. Система не хранит «сообщения» как сущность домена; единственный агрегат новостного цикла — **Event**. Любой входящий сигнал из источника либо обогащает существующий Event, либо порождает новый.

## Ключевые принципы

| Принцип | Реализация |
|---------|------------|
| **Event-Centric Domain** | Event — aggregate root; SourceSignal — ephemeral DTO |
| **Clean Architecture** | domain → application (ports) → infrastructure (adapters) |
| **DDD** | Bounded contexts: Ingestion, Editorial, Publication, Analytics, Admin |
| **SOLID** | Один сервис — одна ответственность; зависимости через интерфейсы |
| **Event-Driven Architecture** | NATS JetStream как backbone; Outbox pattern в PostgreSQL |
| **Idempotency** | Idempotency-Key на каждом шаге pipeline (`source:channel_id:message_id`) |
| **Replaceability** | LLM, embeddings, Telethon, Hermes — swappable adapters |

## High-Level Architecture

```
┌─────────────────────────────────────────────────────────────────────────────┐
│                           ADMIN PLANE (Telegram Bot)                        │
│  admin-bot ──► api-gateway ──► PostgreSQL / Redis                           │
└─────────────────────────────────────────────────────────────────────────────┘

┌─────────────────────────────────────────────────────────────────────────────┐
│                           INGESTION PLANE                                   │
│  telethon-collector (Python) ──► NATS: ingest.signal.received               │
└─────────────────────────────────────────────────────────────────────────────┘

┌─────────────────────────────────────────────────────────────────────────────┐
│                     EDITORIAL PIPELINE (Go workers)                         │
│                                                                             │
│  duplicate-detector ──► event-manager ──► merge-worker ──► fact-checker     │
│         │                      │                                            │
│         └──── Hermes AI Agents (via ai-orchestrator + MCP tools) ──────── │
│                                                                             │
│  editor ──► formatter ──► publisher ──► analytics ──► memory-manager        │
└─────────────────────────────────────────────────────────────────────────────┘

┌─────────────────────────────────────────────────────────────────────────────┐
│                           DATA PLANE                                        │
│  PostgreSQL (+ pgvector)  │  Redis (cache/locks/rate-limit)  │  NATS       │
└─────────────────────────────────────────────────────────────────────────────┘

┌─────────────────────────────────────────────────────────────────────────────┐
│                           AI PLANE (Hermes Agent)                           │
│  Gateway + Kanban + Specialized Agent Profiles + newsroom-mcp (Go MCP)    │
│  OpenRouter (models)                                                        │
└─────────────────────────────────────────────────────────────────────────────┘
```

## Bounded Contexts

### 1. Ingestion Context
- Telethon User Account читает каналы
- Нормализация в `SourceSignal` (DTO, не persistable entity)
- Публикация в `ingest.signal.received`

### 2. Editorial Context
- Duplicate detection → Event create/update
- Merge, fact-check, edit, format
- Управление lifecycle Event

### 3. Publication Context
- Publisher принимает решение: now / schedule / digest / hold / reject
- Telegram Bot API для публикации
- Draft и Publication records

### 4. Analytics Context
- Сбор метрик пост-фактум
- Feedback loop в Memory

### 5. Admin Context
- Telegram Bot UI (inline keyboards)
- CRUD каналов, источников, настроек, администраторов
- Просмотр черновиков, истории, логов, статистики

## Рекомендуемые улучшения относительно исходного ТЗ

### 1. NATS JetStream + Redis (вместо «только Redis queue»)

**Redis** остаётся для: distributed locks, rate limiting, hot cache, idempotency keys (TTL).

**NATS JetStream** — для durable event streaming между сервисами:
- at-least-once delivery с ack/nack
- consumer groups для horizontal scaling
- replay для debugging и reprocessing
- subject hierarchy: `newsroom.{context}.{event}.{version}`

*Преимущество*: Redis Streams хуже масштабируются для multi-consumer pipeline; NATS — industry standard для EDA в Go.

### 2. pgvector в PostgreSQL (вместо отдельного vector DB)

Embeddings хранятся в `events.embedding` (vector(1536)) с HNSW/IVFFlat index.

*Преимущество*: один operational store, ACID-транзакции при merge Event + embedding update.

### 3. Hybrid AI Orchestration: Go Pipeline + Hermes Agents

Go-воркеры владеют **детерминированным pipeline** (ordering, retries, idempotency).

Hermes Agent владеет **недетерминированным reasoning** (duplicate verification, merge strategy, editorial decisions).

Связь через:
- `ai-orchestrator` (Go) — тонкий adapter к Hermes Kanban / task API
- `newsroom-mcp` (Go MCP server) — domain tools для агентов

*Преимущество*: бизнес-инварианты не зависят от LLM; Hermes можно заменить без переписывания pipeline.

### 4. Telethon как изолированный Python-сервис

User Account API недоступен через Bot API. Telethon-сервис:
- единственный компонент на Python
- публикует нормализованные signals в NATS
- health check + session persistence volume

*Преимущество*: Go-ядро остаётся homogeneous; Telethon изолирует MTProto-сложность.

### 5. Outbox Pattern для надёжности

Каждый шаг pipeline: PostgreSQL transaction → domain update + outbox row → relay публикует в NATS.

*Преимущество*: no lost events при crash между DB write и queue publish.

## Event Lifecycle (State Machine)

```
                    ┌──────────────┐
                    │  COLLECTING  │◄── new source signals
                    └──────┬───────┘
                           │ duplicate resolved
                    ┌──────▼───────┐
                    │   MERGING    │ (optional, multi-source)
                    └──────┬───────┘
                           │
                    ┌──────▼───────┐
                    │ FACT_CHECKING│
                    └──────┬───────┘
                           │ passed
                    ┌──────▼───────┐
                    │   EDITING    │
                    └──────┬───────┘
                           │
                    ┌──────▼───────┐
                    │  FORMATTING  │
                    └──────┬───────┘
                           │
                    ┌──────▼───────┐
                    │    READY     │
                    └──────┬───────┘
                           │ publisher decision
              ┌────────────┼────────────┐
              │            │            │
       ┌──────▼──┐  ┌──────▼──┐  ┌─────▼─────┐
       │SCHEDULED│  │ DIGEST  │  │ PUBLISHED │
       └─────────┘  │  QUEUE  │  └───────────┘
                    └─────────┘
                           │
                    ┌──────▼───────┐
                    │  REJECTED    │ (spam/ad/low quality)
                    └──────────────┘
```

## Publication Status (отдельная ось)

- `none` → `draft` → `scheduled` → `published` | `failed` | `cancelled`

## Расширяемость источников (Future)

`SourceSignal` абстрагирует origin:

```go
type SourceOrigin struct {
    Type       SourceType // telegram, rss, twitter, reddit, youtube, github, hackernews
    ExternalID string
    Metadata   map[string]string
}
```

Новый источник = новый collector adapter + тот же NATS subject `ingest.signal.received`.

Ядро Editorial/Publication/Analytics **не меняется**.

## Non-Functional Requirements

| NFR | Target |
|-----|--------|
| Availability | 99.5% (single-region MVP) |
| Latency ingest→ready | p95 < 3 min для standard events |
| Idempotency | 100% dedup на re-delivery |
| Observability | OpenTelemetry traces, structured JSON logs |
| Security | Secrets in env/vault; Telethon session encrypted volume |
| Graceful shutdown | Drain NATS consumers, finish in-flight AI tasks |

## Deployment Topology (Docker Compose MVP)

```
services:
  postgres, redis, nats
  telethon-collector (Python)
  duplicate-detector, event-manager, merge-worker, fact-checker
  editor, formatter, publisher, analytics, memory-manager
  admin-bot, api-gateway
  ai-orchestrator, newsroom-mcp
  hermes-gateway (external image or sidecar)
```

Production path: Kubernetes + Helm, но MVP на Compose.
