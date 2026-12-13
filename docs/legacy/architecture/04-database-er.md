# ER-диаграмма базы данных

## Диаграмма (Mermaid)

```mermaid
erDiagram
    channels ||--o{ channel_sources : has
    sources ||--o{ channel_sources : assigned_to
    channels ||--o{ drafts : produces
    channels ||--o{ publications : publishes_to
    channels ||--|| channel_memories : learns
    channels ||--o{ channel_schedules : configured_by

    events ||--o{ event_sources : references
    sources ||--o{ event_sources : cited_in
    events ||--o{ event_entities : contains
    events ||--o{ event_media : has
    events ||--o{ event_revisions : tracks
    events ||--o{ event_relations : relates
    events ||--o{ drafts : generates
    events ||--o{ publications : results_in

    drafts ||--o| publications : becomes
    publications ||--o{ analytics_snapshots : measured_by
    publications ||--o{ publication_reactions : has

    admins ||--o{ admin_channel_access : grants
    channels ||--o{ admin_channel_access : protected_by
    admins ||--o{ audit_logs : performs

    events {
        uuid id PK
        varchar title
        text summary
        vector embedding
        float importance
        float confidence
        varchar editorial_state
        varchar publication_status
        jsonb metadata
        int version
        timestamptz created_at
        timestamptz updated_at
    }

    event_sources {
        uuid id PK
        uuid event_id FK
        uuid source_id FK
        bigint telegram_message_id
        varchar content_hash
        varchar excerpt
        float reliability
        timestamptz fetched_at
    }

    event_entities {
        uuid id PK
        uuid event_id FK
        varchar entity_type
        varchar name
        jsonb attributes
    }

    event_media {
        uuid id PK
        uuid event_id FK
        varchar media_type
        text file_id
        text url
        int sort_order
    }

    event_revisions {
        uuid id PK
        uuid event_id FK
        varchar action
        varchar actor
        jsonb snapshot
        timestamptz created_at
    }

    event_relations {
        uuid id PK
        uuid event_id FK
        uuid related_event_id FK
        varchar relation_type
    }

    sources {
        uuid id PK
        bigint telegram_channel_id UK
        varchar username
        varchar title
        float reliability_score
        boolean is_active
        timestamptz discovered_at
    }

    channels {
        uuid id PK
        bigint telegram_channel_id UK
        varchar title
        boolean auto_publish
        int max_posts_per_day
        interval min_publish_interval
        varchar tone
        varchar style
        varchar target_length
        float min_importance
        jsonb feature_flags
        boolean is_active
        timestamptz created_at
    }

    channel_sources {
        uuid channel_id FK
        uuid source_id FK
        boolean is_enabled
        timestamptz assigned_at
    }

    channel_schedules {
        uuid id PK
        uuid channel_id FK
        varchar timezone
        jsonb active_hours
        jsonb blackout_periods
        jsonb optimal_slots
    }

    channel_memories {
        uuid id PK
        uuid channel_id FK UK
        jsonb best_publications
        jsonb failed_patterns
        jsonb style_hints
        jsonb preferred_words
        jsonb avoid_words
        jsonb admin_preferences
        timestamptz updated_at
    }

    drafts {
        uuid id PK
        uuid event_id FK
        uuid channel_id FK
        text content
        varchar parse_mode
        jsonb entities
        jsonb inline_keyboard
        jsonb media_group
        varchar status
        timestamptz created_at
    }

    publications {
        uuid id PK
        uuid draft_id FK
        uuid event_id FK
        uuid channel_id FK
        bigint telegram_message_id
        varchar decision
        text decision_reason
        timestamptz scheduled_for
        timestamptz published_at
        varchar status
    }

    analytics_snapshots {
        uuid id PK
        uuid publication_id FK
        int views
        int reactions_total
        jsonb reactions_by_type
        int forwards
        int comments
        int subscriber_delta
        jsonb button_clicks
        timestamptz collected_at
    }

    publication_reactions {
        uuid id PK
        uuid publication_id FK
        varchar reaction_type
        int count
        timestamptz snapshot_at
    }

    admins {
        uuid id PK
        bigint telegram_user_id UK
        varchar username
        varchar role
        boolean is_active
        timestamptz created_at
    }

    admin_channel_access {
        uuid admin_id FK
        uuid channel_id FK
        varchar permission_level
    }

    audit_logs {
        uuid id PK
        uuid admin_id FK
        varchar action
        varchar resource_type
        uuid resource_id
        jsonb details
        timestamptz created_at
    }

    outbox_events {
        uuid id PK
        varchar aggregate_type
        uuid aggregate_id
        varchar event_type
        jsonb payload
        timestamptz created_at
        timestamptz published_at
    }

    digest_queues {
        uuid id PK
        uuid channel_id FK
        uuid event_id FK
        timestamptz queued_at
        timestamptz digest_scheduled_for
        varchar status
    }
```

## Индексы

```sql
-- pgvector similarity search
CREATE INDEX idx_events_embedding ON events
    USING hnsw (embedding vector_cosine_ops);

-- Pipeline queries
CREATE INDEX idx_events_editorial_state ON events (editorial_state)
    WHERE publication_status != 'published';

CREATE INDEX idx_events_importance ON events (importance DESC);

-- Idempotency / dedup
CREATE UNIQUE INDEX idx_event_sources_dedup
    ON event_sources (source_id, telegram_message_id);

-- Publications analytics
CREATE INDEX idx_publications_channel_published
    ON publications (channel_id, published_at DESC);

-- Outbox relay
CREATE INDEX idx_outbox_unpublished
    ON outbox_events (created_at)
    WHERE published_at IS NULL;
```

## Ключевые решения по схеме

### 1. Сообщения не хранятся

Таблицы `messages` **нет**. Есть только `event_sources` с:
- `telegram_message_id` — ссылка
- `content_hash` — dedup
- `excerpt` — audit trail (≤500 символов)

Полный текст — transient (Redis TTL / in-memory pipeline).

### 2. pgvector

```sql
CREATE EXTENSION IF NOT EXISTS vector;

ALTER TABLE events ADD COLUMN embedding vector(1536);
```

Размерность зависит от embedding-модели OpenRouter (configurable).

### 3. JSONB для гибкости

- `channels.feature_flags` — Telegram features toggles
- `channel_memories.*` — evolving AI memory structures
- `drafts.entities` — Telegram MessageEntity[]
- `events.metadata` — extensible без миграций

### 4. Outbox Pattern

`outbox_events` — transactional outbox для reliable NATS publish.

Relay worker (в `event-manager` или отдельный `outbox-relay`):
- Poll unpublished rows
- Publish to NATS
- Mark `published_at`

### 5. Optimistic Locking

`events.version` — increment на каждый update; conflict → retry.

### 6. Digest Queue

Отдельная таблица для событий, ожидающих включения в дайджest:
- Publisher решает `digest` → insert
- Cron/scheduler собирает batch → Formatter создаёт digest Draft

## Миграции

Используем **goose** или **golang-migrate**:

```
migrations/
├── 000001_init_extensions.up.sql      -- pgvector, uuid-ossp
├── 000002_create_sources_channels.up.sql
├── 000003_create_events.up.sql
├── 000004_create_editorial.up.sql
├── 000005_create_publications.up.sql
├── 000006_create_analytics.up.sql
├── 000007_create_admin.up.sql
├── 000008_create_outbox.up.sql
└── 000009_create_indexes.up.sql
```

## Redis Keys (не ER, но связано)

| Key Pattern | Purpose | TTL |
|-------------|---------|-----|
| `signal:text:{hash}` | Transient full text for AI | 24h |
| `idempotency:{svc}:{key}` | Processed message dedup | 72h |
| `lock:event:{id}` | Distributed lock on Event | 30s |
| `rate:publish:{channel_id}` | Publish rate limiting | 24h |
| `session:telethon` | Telethon session metadata | — |
