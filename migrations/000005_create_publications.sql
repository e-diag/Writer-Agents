-- +goose Up
CREATE TABLE publications (
    id                   UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    draft_id             UUID REFERENCES drafts(id) ON DELETE SET NULL,
    event_id             UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    channel_id           UUID NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    telegram_message_id  BIGINT,
    decision             VARCHAR(32) NOT NULL,
    decision_reason      TEXT NOT NULL DEFAULT '',
    scheduled_for        TIMESTAMPTZ,
    published_at         TIMESTAMPTZ,
    status               VARCHAR(32) NOT NULL DEFAULT 'scheduled'
);

-- +goose Down
DROP TABLE IF EXISTS publications;
