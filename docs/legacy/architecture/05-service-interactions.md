# Взаимодействие сервисов

## NATS Subject Hierarchy

```
newsroom.ingest.signal.received.v1
newsroom.editorial.duplicate.resolved.v1
newsroom.editorial.event.updated.v1
newsroom.editorial.event.merged.v1
newsroom.editorial.event.verified.v1
newsroom.editorial.event.edited.v1
newsroom.editorial.draft.ready.v1
newsroom.publication.completed.v1
newsroom.publication.scheduled.v1
newsroom.analytics.snapshot.created.v1
newsroom.admin.source.discovered.v1
newsroom.dlq.{original_subject}
```

## End-to-End Flow

```mermaid
sequenceDiagram
    participant TG as Telegram Sources
    participant TC as telethon-collector
    participant NATS as NATS JetStream
    participant DD as duplicate-detector
    participant EM as event-manager
    participant MW as merge-worker
    participant FC as fact-checker
    participant ED as editor
    participant FM as formatter
    participant PB as publisher
    participant AN as analytics
    participant MM as memory-manager
    participant AI as ai-orchestrator
    participant H as Hermes Agents
    participant MCP as newsroom-mcp
    participant PG as PostgreSQL
    participant BOT as admin-bot

    TG->>TC: New message
    TC->>NATS: ingest.signal.received
    TC->>Redis: store transient text (TTL 24h)

    NATS->>DD: consume signal
    DD->>AI: compute embedding
    AI->>H: embedding API
    DD->>PG: pgvector similarity search
    alt candidates found
        DD->>AI: invoke duplicate-agent
        AI->>H: Duplicate Agent
        H->>MCP: search_similar_events
        MCP->>PG: query
        H-->>DD: same_event: true/false
    end
    DD->>NATS: editorial.duplicate.resolved

    NATS->>EM: consume
    EM->>PG: create/attach Event (transaction)
    EM->>PG: insert outbox_event
    EM->>NATS: editorial.event.updated (via outbox relay)

    alt multi-source
        NATS->>MW: consume
        MW->>AI: invoke merge-agent
        AI->>H: Merge Agent
        H->>MCP: get_event, update_event_fields
        MW->>NATS: editorial.event.merged
    end

    NATS->>FC: consume
    FC->>FC: heuristic ad filter (Go)
    FC->>AI: invoke fact-checker-agent
    AI->>H: Fact Checker Agent
    alt rejected
        FC->>PG: Event → REJECTED
    else passed
        FC->>NATS: editorial.event.verified
    end

    NATS->>ED: consume
    ED->>PG: load Channel configs + Memory
    ED->>AI: invoke editor-agent (per channel)
    AI->>H: Editor Agent
    H->>MCP: get_channel_config, get_channel_memory
    ED->>NATS: editorial.event.edited

    NATS->>FM: consume
    FM->>AI: invoke formatter-agent
    FM->>FM: validate Telegram markup
    FM->>PG: save Draft
    FM->>NATS: editorial.draft.ready

    NATS->>PB: consume
    PB->>PG: load schedule, recent pubs, pending
    PB->>AI: invoke publisher-agent (edge cases)
    alt publish now
        PB->>TG: sendMessage via Bot API
        PB->>PG: save Publication
        PB->>NATS: publication.completed
    else schedule
        PB->>PG: save scheduled Publication
        PB->>NATS: publication.scheduled
    else digest
        PB->>PG: insert digest_queue
    end

    NATS->>AN: consume (delayed)
    AN->>TG: collect stats
    AN->>PG: analytics_snapshots
    AN->>NATS: analytics.snapshot.created

    NATS->>MM: consume
    MM->>AI: invoke memory-agent
    MM->>PG: update channel_memories

    Note over BOT,PG: Admin can preview/override at any stage via api-gateway
    BOT->>PG: CRUD via api-gateway
```

## Duplicate Detection Detail

```mermaid
flowchart TD
    A[SourceSignal received] --> B[Compute embedding]
    B --> C{pgvector search<br/>cosine > 0.82}
    C -->|No candidates| D[Action: CREATE new Event]
    C -->|Candidates found| E[Hermes Duplicate Agent]
    E --> F{LLM: same event?}
    F -->|Yes| G[Action: ATTACH to Event]
    F -->|No| H{Cosine > 0.92?}
    H -->|Yes| I[Action: ATTACH with review flag]
    H -->|No| D
    G --> J[event-manager]
    D --> J
    I --> J
```

**Три уровня** — не только текст:
1. Embedding cosine similarity (math)
2. LLM semantic verification (meaning)
3. Entity overlap scoring (optional boost)

## Publisher Decision Detail

```mermaid
flowchart TD
    A[Draft Ready] --> B{importance >= channel.min?}
    B -->|No| C[HOLD / REJECT]
    B -->|Yes| D{similar pending + digest enabled?}
    D -->|Yes| E[Queue for DIGEST]
    D -->|No| F{rate limit OK?}
    F -->|No| G[SCHEDULE optimal slot]
    F -->|Yes| H{importance > 0.9?}
    H -->|Yes| I[PUBLISH NOW]
    H -->|No| J[Hermes Publisher Agent]
    J --> K{Decision}
    K --> I
    K --> G
    K --> E
```

Go rules обрабатывают 80% cases deterministically.
Hermes Publisher Agent — только для ambiguous cases.

## Admin Bot Interaction

```mermaid
sequenceDiagram
    participant Admin as Administrator
    participant Bot as admin-bot
    participant API as api-gateway
    participant PG as PostgreSQL

    Admin->>Bot: /start
    Bot->>Admin: Main menu (inline keyboard)

    Admin->>Bot: 📢 Каналы
    Bot->>API: GET /channels
    API->>PG: query
    Bot->>Admin: Channel list + actions

    Admin->>Bot: Toggle auto_publish
    Bot->>API: PATCH /channels/{id}
    API->>PG: update
    API->>PG: insert audit_log
    Bot->>Admin: ✅ Updated

    Admin->>Bot: 📝 Черновики → Preview
    Bot->>API: GET /drafts/{id}
    Bot->>Admin: Formatted preview

    Admin->>Bot: ✅ Approve draft
    Bot->>API: POST /drafts/{id}/approve
    API->>NATS: editorial.draft.ready (force publish)
```

## Hermes Integration Architecture

```mermaid
flowchart LR
    subgraph Go Pipeline
        W[Go Workers]
        AO[ai-orchestrator]
    end

    subgraph Hermes Plane
        GW[Hermes Gateway]
        KB[Kanban Board]
        DA[duplicate-agent]
        MA[merge-agent]
        FA[fact-checker-agent]
        EA[editor-agent]
        FMA[formatter-agent]
        PA[publisher-agent]
        MMA[memory-agent]
    end

    subgraph MCP
        MCPG[newsroom-mcp]
    end

    W --> AO
    AO -->|create task| KB
    KB --> GW
    GW --> DA & MA & FA & EA & FMA & PA & MMA
    DA & MA & FA & EA & FMA & PA & MMA -->|tools| MCPG
    MCPG --> PG[(PostgreSQL)]
    AO -->|poll result| KB
    AO --> W
```

## Failure Handling

| Failure | Behavior |
|---------|----------|
| NATS consumer crash | Redelivery after ack wait timeout |
| AI timeout | Retry 3x → DLQ → Event flagged `needs_review` |
| pgvector unavailable | Skip similarity, LLM-only dedup (degraded mode) |
| Hermes down | Circuit breaker → OpenRouter direct fallback |
| Telethon session expired | Alert admin via bot, pause ingestion |
| Telegram rate limit | Publisher reschedules with backoff |

## Scheduled Jobs

| Job | Service | Schedule |
|-----|---------|----------|
| Collect analytics | analytics | +5min, +1h, +24h after publish |
| Digest compilation | publisher | per channel schedule |
| Subscriber count poll | analytics | every 6h |
| Outbox relay | event-manager | continuous poll 100ms |
| Memory consolidation | memory-manager | daily 03:00 |
| Stale event cleanup | event-manager | daily, reject events > 7d in COLLECTING |

## Message Contracts (Protobuf recommended)

```
proto/
├── ingest/v1/signal.proto
├── editorial/v1/event.proto
├── publication/v1/draft.proto
└── analytics/v1/snapshot.proto
```

JSON на MVP допустим; Protobuf — перед production scaling.

## Trace Propagation

```
telethon-collector
  trace_id: abc123
    └─ duplicate-detector (abc123)
         └─ event-manager (abc123)
              └─ editor (abc123)
                   └─ publisher (abc123)
```

W3C Trace Context в NATS headers + structured logs.
