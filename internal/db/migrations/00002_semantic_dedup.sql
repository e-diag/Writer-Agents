-- +goose Up
-- Meaning-based repeat check before publishing (see internal/pipeline/repeat.go).

-- Normalized short description of the event (headline, summary, key facts)
-- and its embedding. Raw source texts differ too much between sources, so
-- the repeat check compares these instead of stories.embedding.
ALTER TABLE stories ADD COLUMN IF NOT EXISTS event_summary TEXT NOT NULL DEFAULT '';
ALTER TABLE stories ADD COLUMN IF NOT EXISTS event_embedding vector(1536);
-- Set when a story turned out to be one more source of an event that was
-- already handled (published or queued) under another story.
ALTER TABLE stories ADD COLUMN IF NOT EXISTS duplicate_of BIGINT REFERENCES stories(id);

-- A post written as an explicit update to an earlier post of the same event.
ALTER TABLE posts ADD COLUMN IF NOT EXISTS update_of BIGINT REFERENCES posts(id);

-- Pairwise verdicts "is story A the same event as story B", cached so the
-- gray-zone model check is paid once per pair.
CREATE TABLE IF NOT EXISTS event_pairs (
    story_id       BIGINT NOT NULL REFERENCES stories(id),
    match_story_id BIGINT NOT NULL REFERENCES stories(id),
    cosine         DOUBLE PRECISION NOT NULL DEFAULT 0,
    method         TEXT NOT NULL DEFAULT '',
    same_event     BOOLEAN NOT NULL,
    new_fact       TEXT NOT NULL DEFAULT '',
    reason         TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (story_id, match_story_id)
);

-- One row per repeat check of a (story, channel) draft: what it matched and
-- why it was dropped or allowed.
CREATE TABLE IF NOT EXISTS repeat_checks (
    id               BIGSERIAL PRIMARY KEY,
    story_id         BIGINT NOT NULL REFERENCES stories(id),
    channel_id       TEXT NOT NULL,
    stage            TEXT NOT NULL DEFAULT '',
    match_story_id   BIGINT REFERENCES stories(id),
    match_post_id    BIGINT REFERENCES posts(id),
    match_channel_id TEXT NOT NULL DEFAULT '',
    cosine           DOUBLE PRECISION NOT NULL DEFAULT 0,
    method           TEXT NOT NULL DEFAULT '',
    verdict          TEXT NOT NULL,
    reason           TEXT NOT NULL DEFAULT '',
    new_fact         TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS repeat_checks_story_idx ON repeat_checks (story_id, channel_id);
CREATE INDEX IF NOT EXISTS repeat_checks_created_idx ON repeat_checks (created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS repeat_checks;
DROP TABLE IF EXISTS event_pairs;
ALTER TABLE posts DROP COLUMN IF EXISTS update_of;
ALTER TABLE stories DROP COLUMN IF EXISTS duplicate_of;
ALTER TABLE stories DROP COLUMN IF EXISTS event_embedding;
ALTER TABLE stories DROP COLUMN IF EXISTS event_summary;
