-- +goose Up
-- Threads mirror of eDNews. Additive only: new tables, nothing existing changes.
-- threads_posts records each mirrored story once (post id, Threads media id,
-- permalink, status, error). threads_tokens keeps the newest access token;
-- a refreshed token replaces the env value and is never written to logs.

CREATE TABLE threads_posts (
    id               BIGSERIAL PRIMARY KEY,
    post_id          BIGINT NOT NULL REFERENCES posts (id),
    story_id         BIGINT NOT NULL REFERENCES stories (id),
    threads_media_id TEXT NOT NULL DEFAULT '',
    creation_id      TEXT NOT NULL DEFAULT '',
    permalink        TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL DEFAULT 'pending',
    error            TEXT NOT NULL DEFAULT '',
    text             TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    published_at     TIMESTAMPTZ,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (post_id),
    UNIQUE (story_id)
);
CREATE INDEX threads_posts_day_idx ON threads_posts (status, published_at DESC);

-- Single row (id = 1). access_token is a secret: never select it into logs.
CREATE TABLE threads_tokens (
    id           SMALLINT PRIMARY KEY DEFAULT 1,
    access_token TEXT NOT NULL,
    refreshed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at   TIMESTAMPTZ,
    CONSTRAINT threads_tokens_singleton CHECK (id = 1)
);

-- +goose Down
DROP TABLE IF EXISTS threads_tokens;
DROP TABLE IF EXISTS threads_posts;
