-- +goose Up
CREATE TABLE drafts (
    id               UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    event_id         UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    channel_id       UUID NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    content          TEXT NOT NULL,
    parse_mode       VARCHAR(32) NOT NULL DEFAULT 'HTML',
    entities         JSONB NOT NULL DEFAULT '[]',
    inline_keyboard  JSONB,
    media_group      JSONB NOT NULL DEFAULT '[]',
    status           VARCHAR(32) NOT NULL DEFAULT 'pending',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE digest_queues (
    id                    UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    channel_id            UUID NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    event_id              UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    queued_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    digest_scheduled_for  TIMESTAMPTZ,
    status                VARCHAR(32) NOT NULL DEFAULT 'pending'
);

-- +goose Down
DROP TABLE IF EXISTS digest_queues;
DROP TABLE IF EXISTS drafts;
