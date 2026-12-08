-- +goose Up
CREATE UNIQUE INDEX idx_event_sources_dedup
    ON event_sources (source_id, telegram_message_id);

CREATE INDEX idx_events_editorial_state
    ON events (editorial_state)
    WHERE publication_status != 'published';

CREATE INDEX idx_events_importance ON events (importance DESC);

CREATE INDEX idx_events_embedding ON events
    USING hnsw (embedding vector_cosine_ops);

CREATE INDEX idx_publications_channel_published
    ON publications (channel_id, published_at DESC);

CREATE INDEX idx_outbox_unpublished
    ON outbox_events (created_at)
    WHERE published_at IS NULL;

CREATE INDEX idx_drafts_status ON drafts (status, channel_id);
CREATE INDEX idx_audit_logs_created ON audit_logs (created_at DESC);

-- +goose Down
DROP INDEX IF EXISTS idx_audit_logs_created;
DROP INDEX IF EXISTS idx_drafts_status;
DROP INDEX IF EXISTS idx_outbox_unpublished;
DROP INDEX IF EXISTS idx_publications_channel_published;
DROP INDEX IF EXISTS idx_events_embedding;
DROP INDEX IF EXISTS idx_events_importance;
DROP INDEX IF EXISTS idx_events_editorial_state;
DROP INDEX IF EXISTS idx_event_sources_dedup;
