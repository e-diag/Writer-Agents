-- +goose Up
CREATE TABLE events (
    id                  UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    title               VARCHAR(512) NOT NULL,
    summary             TEXT NOT NULL DEFAULT '',
    embedding           vector(1536),
    importance          DOUBLE PRECISION NOT NULL DEFAULT 0.0,
    confidence          DOUBLE PRECISION NOT NULL DEFAULT 0.5,
    editorial_state     VARCHAR(64) NOT NULL DEFAULT 'collecting',
    publication_status  VARCHAR(64) NOT NULL DEFAULT 'none',
    metadata            JSONB NOT NULL DEFAULT '{}',
    version             INT NOT NULL DEFAULT 1,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE event_sources (
    id                   UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    event_id             UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    source_id            UUID NOT NULL REFERENCES sources(id) ON DELETE RESTRICT,
    telegram_message_id  BIGINT NOT NULL,
    content_hash         VARCHAR(128) NOT NULL DEFAULT '',
    excerpt              VARCHAR(500) NOT NULL DEFAULT '',
    reliability          DOUBLE PRECISION NOT NULL DEFAULT 0.5,
    fetched_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE event_entities (
    id           UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    event_id     UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    entity_type  VARCHAR(64) NOT NULL,
    name         VARCHAR(512) NOT NULL,
    attributes   JSONB NOT NULL DEFAULT '{}'
);

CREATE TABLE event_media (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    event_id    UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    media_type  VARCHAR(32) NOT NULL,
    file_id     TEXT NOT NULL DEFAULT '',
    url         TEXT NOT NULL DEFAULT '',
    sort_order  INT NOT NULL DEFAULT 0
);

CREATE TABLE event_revisions (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    event_id    UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    action      VARCHAR(64) NOT NULL,
    actor       VARCHAR(128) NOT NULL,
    snapshot    JSONB,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE event_relations (
    id                UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    event_id          UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    related_event_id  UUID NOT NULL REFERENCES events(id) ON DELETE CASCADE,
    relation_type     VARCHAR(64) NOT NULL,
    UNIQUE (event_id, related_event_id, relation_type)
);

-- +goose Down
DROP TABLE IF EXISTS event_relations;
DROP TABLE IF EXISTS event_revisions;
DROP TABLE IF EXISTS event_media;
DROP TABLE IF EXISTS event_entities;
DROP TABLE IF EXISTS event_sources;
DROP TABLE IF EXISTS events;
