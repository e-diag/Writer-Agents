-- +goose Up
CREATE EXTENSION IF NOT EXISTS vector;

-- Target channels. Editorial profiles live in config/channels.yaml,
-- this table only keeps runtime state (pause flags) and is synced on start.
CREATE TABLE channels (
    id            TEXT PRIMARY KEY,
    chat          TEXT NOT NULL UNIQUE,
    title         TEXT NOT NULL,
    enabled       BOOLEAN NOT NULL DEFAULT TRUE,
    paused        BOOLEAN NOT NULL DEFAULT FALSE,
    paused_reason TEXT NOT NULL DEFAULT '',
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- News sources. Telegram sources are owned by the "News" folder sync:
-- a channel removed from the folder becomes inactive.
CREATE TABLE sources (
    id              BIGSERIAL PRIMARY KEY,
    kind            TEXT NOT NULL,
    external_id     TEXT NOT NULL,
    username        TEXT NOT NULL DEFAULT '',
    title           TEXT NOT NULL DEFAULT '',
    origin          TEXT NOT NULL DEFAULT '',
    active          BOOLEAN NOT NULL DEFAULT TRUE,
    reliability     DOUBLE PRECISION NOT NULL DEFAULT 0.6,
    first_seen_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_synced_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    deactivated_at  TIMESTAMPTZ,
    last_message_at TIMESTAMPTZ,
    UNIQUE (kind, external_id)
);

CREATE TABLE stories (
    id            BIGSERIAL PRIMARY KEY,
    title         TEXT NOT NULL,
    summary       TEXT NOT NULL DEFAULT '',
    fingerprint   TEXT NOT NULL DEFAULT '',
    embedding     vector(1536),
    status        TEXT NOT NULL DEFAULT 'collecting',
    reject_reason TEXT NOT NULL DEFAULT '',
    analysis      JSONB,
    importance    DOUBLE PRECISION NOT NULL DEFAULT 0,
    urgent        BOOLEAN NOT NULL DEFAULT FALSE,
    source_count  INT NOT NULL DEFAULT 1,
    first_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    analyzed_at   TIMESTAMPTZ
);
CREATE INDEX stories_recent_idx ON stories (first_seen_at DESC);
CREATE INDEX stories_embedding_idx ON stories USING hnsw (embedding vector_cosine_ops);

CREATE TABLE signals (
    id                  BIGSERIAL PRIMARY KEY,
    source_id           BIGINT NOT NULL REFERENCES sources (id),
    external_message_id TEXT NOT NULL,
    text                TEXT NOT NULL DEFAULT '',
    url                 TEXT NOT NULL DEFAULT '',
    media               JSONB NOT NULL DEFAULT '[]',
    meta                JSONB NOT NULL DEFAULT '{}',
    content_hash        TEXT NOT NULL,
    posted_at           TIMESTAMPTZ NOT NULL,
    received_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    status              TEXT NOT NULL DEFAULT 'new',
    filter_reason       TEXT NOT NULL DEFAULT '',
    story_id            BIGINT REFERENCES stories (id),
    UNIQUE (source_id, external_message_id)
);
CREATE INDEX signals_hash_idx ON signals (content_hash, received_at DESC);
CREATE INDEX signals_story_idx ON signals (story_id);

CREATE TABLE story_media (
    id           BIGSERIAL PRIMARY KEY,
    story_id     BIGINT NOT NULL REFERENCES stories (id) ON DELETE CASCADE,
    signal_id    BIGINT REFERENCES signals (id),
    kind         TEXT NOT NULL,
    path         TEXT NOT NULL,
    size_bytes   BIGINT NOT NULL DEFAULT 0,
    sort_order   INT NOT NULL DEFAULT 0,
    check_status TEXT NOT NULL DEFAULT 'pending',
    check_note   TEXT NOT NULL DEFAULT '',
    replaces_id  BIGINT REFERENCES story_media (id),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX story_media_story_idx ON story_media (story_id);

-- Posts written for target channels. Only messages listed here are ever
-- touched by the system (InsideAds posts in the same channels are never ours).
CREATE TABLE posts (
    id                   BIGSERIAL PRIMARY KEY,
    story_id             BIGINT NOT NULL REFERENCES stories (id),
    channel_id           TEXT NOT NULL REFERENCES channels (id),
    text                 TEXT NOT NULL,
    media                JSONB NOT NULL DEFAULT '[]',
    status               TEXT NOT NULL DEFAULT 'scheduled',
    importance           DOUBLE PRECISION NOT NULL DEFAULT 0,
    urgent               BOOLEAN NOT NULL DEFAULT FALSE,
    not_before           TIMESTAMPTZ NOT NULL,
    expires_at           TIMESTAMPTZ NOT NULL,
    attempts             INT NOT NULL DEFAULT 0,
    last_error           TEXT NOT NULL DEFAULT '',
    telegram_message_ids BIGINT[] NOT NULL DEFAULT '{}',
    published_at         TIMESTAMPTZ,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (story_id, channel_id)
);
CREATE INDEX posts_due_idx ON posts (channel_id, status, not_before);
CREATE INDEX posts_published_idx ON posts (channel_id, published_at DESC) WHERE status = 'published';

-- Durable job queue (replaces NATS + outbox). Jobs are enqueued in the same
-- transaction as the state change that causes them.
CREATE TABLE jobs (
    id           BIGSERIAL PRIMARY KEY,
    kind         TEXT NOT NULL,
    payload      JSONB NOT NULL DEFAULT '{}',
    dedup_key    TEXT UNIQUE,
    status       TEXT NOT NULL DEFAULT 'queued',
    run_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    attempts     INT NOT NULL DEFAULT 0,
    max_attempts INT NOT NULL DEFAULT 6,
    locked_until TIMESTAMPTZ,
    locked_by    TEXT NOT NULL DEFAULT '',
    last_error   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX jobs_ready_idx ON jobs (run_at) WHERE status = 'queued';
CREATE INDEX jobs_lease_idx ON jobs (locked_until) WHERE status = 'running';
CREATE INDEX jobs_status_idx ON jobs (status, updated_at);

CREATE TABLE alerts (
    id             BIGSERIAL PRIMARY KEY,
    key            TEXT NOT NULL,
    severity       TEXT NOT NULL,
    message        TEXT NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    delivered_at   TIMESTAMPTZ,
    delivery_error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX alerts_key_idx ON alerts (key, created_at DESC);

CREATE TABLE deletion_requests (
    id           BIGSERIAL PRIMARY KEY,
    post_id      BIGINT NOT NULL REFERENCES posts (id),
    reason       TEXT NOT NULL,
    requested_by TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT 'pending',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    decided_at   TIMESTAMPTZ,
    decided_by   TEXT NOT NULL DEFAULT '',
    error        TEXT NOT NULL DEFAULT ''
);

CREATE TABLE llm_usage (
    id            BIGSERIAL PRIMARY KEY,
    at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    purpose       TEXT NOT NULL,
    provider      TEXT NOT NULL,
    model         TEXT NOT NULL,
    input_tokens  INT NOT NULL DEFAULT 0,
    output_tokens INT NOT NULL DEFAULT 0,
    images        INT NOT NULL DEFAULT 0,
    cost_usd      DOUBLE PRECISION NOT NULL DEFAULT 0,
    ok            BOOLEAN NOT NULL DEFAULT TRUE,
    error         TEXT NOT NULL DEFAULT ''
);
CREATE INDEX llm_usage_at_idx ON llm_usage (at DESC);

CREATE TABLE post_stats (
    post_id         BIGINT NOT NULL REFERENCES posts (id),
    captured_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    views           INT NOT NULL DEFAULT 0,
    forwards        INT NOT NULL DEFAULT 0,
    reactions_total INT NOT NULL DEFAULT 0,
    reactions       JSONB NOT NULL DEFAULT '{}',
    PRIMARY KEY (post_id, captured_at)
);

CREATE TABLE channel_stats (
    channel_id  TEXT NOT NULL REFERENCES channels (id),
    captured_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    subscribers INT NOT NULL DEFAULT 0,
    raw         JSONB NOT NULL DEFAULT '{}',
    PRIMARY KEY (channel_id, captured_at)
);

CREATE TABLE insights (
    id         BIGSERIAL PRIMARY KEY,
    week_start DATE NOT NULL,
    content    JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (week_start)
);

-- Small key/value state: heartbeats, global pause, X cursors.
CREATE TABLE kv (
    key        TEXT PRIMARY KEY,
    value      JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS kv;
DROP TABLE IF EXISTS insights;
DROP TABLE IF EXISTS channel_stats;
DROP TABLE IF EXISTS post_stats;
DROP TABLE IF EXISTS llm_usage;
DROP TABLE IF EXISTS deletion_requests;
DROP TABLE IF EXISTS alerts;
DROP TABLE IF EXISTS jobs;
DROP TABLE IF EXISTS posts;
DROP TABLE IF EXISTS story_media;
DROP TABLE IF EXISTS signals;
DROP TABLE IF EXISTS stories;
DROP TABLE IF EXISTS sources;
DROP TABLE IF EXISTS channels;
