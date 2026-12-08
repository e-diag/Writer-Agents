-- +goose Up
CREATE TABLE sources (
    id                  UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    telegram_channel_id BIGINT NOT NULL UNIQUE,
    username            VARCHAR(255) NOT NULL DEFAULT '',
    title               VARCHAR(512) NOT NULL DEFAULT '',
    reliability_score   DOUBLE PRECISION NOT NULL DEFAULT 0.5,
    is_active           BOOLEAN NOT NULL DEFAULT TRUE,
    discovered_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE channels (
    id                     UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    telegram_channel_id    BIGINT NOT NULL UNIQUE,
    title                  VARCHAR(512) NOT NULL DEFAULT '',
    auto_publish           BOOLEAN NOT NULL DEFAULT FALSE,
    max_posts_per_day      INT NOT NULL DEFAULT 10,
    min_publish_interval   INTERVAL NOT NULL DEFAULT INTERVAL '30 minutes',
    tone                   VARCHAR(128) NOT NULL DEFAULT 'neutral',
    style                  VARCHAR(64) NOT NULL DEFAULT 'news',
    target_length          VARCHAR(32) NOT NULL DEFAULT 'medium',
    min_importance         DOUBLE PRECISION NOT NULL DEFAULT 0.3,
    feature_flags          JSONB NOT NULL DEFAULT '{}',
    is_active              BOOLEAN NOT NULL DEFAULT TRUE,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE channel_sources (
    channel_id   UUID NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    source_id    UUID NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    is_enabled   BOOLEAN NOT NULL DEFAULT TRUE,
    assigned_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (channel_id, source_id)
);

CREATE TABLE channel_schedules (
    id               UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    channel_id       UUID NOT NULL UNIQUE REFERENCES channels(id) ON DELETE CASCADE,
    timezone         VARCHAR(64) NOT NULL DEFAULT 'UTC',
    active_hours     JSONB NOT NULL DEFAULT '{}',
    blackout_periods JSONB NOT NULL DEFAULT '[]',
    optimal_slots    JSONB NOT NULL DEFAULT '[]'
);

CREATE TABLE channel_memories (
    id                UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    channel_id        UUID NOT NULL UNIQUE REFERENCES channels(id) ON DELETE CASCADE,
    best_publications JSONB NOT NULL DEFAULT '[]',
    failed_patterns   JSONB NOT NULL DEFAULT '[]',
    style_hints       JSONB NOT NULL DEFAULT '[]',
    preferred_words   JSONB NOT NULL DEFAULT '[]',
    avoid_words       JSONB NOT NULL DEFAULT '[]',
    admin_preferences JSONB NOT NULL DEFAULT '{}',
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- +goose Down
DROP TABLE IF EXISTS channel_memories;
DROP TABLE IF EXISTS channel_schedules;
DROP TABLE IF EXISTS channel_sources;
DROP TABLE IF EXISTS channels;
DROP TABLE IF EXISTS sources;
