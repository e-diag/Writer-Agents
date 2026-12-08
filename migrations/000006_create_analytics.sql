-- +goose Up
CREATE TABLE analytics_snapshots (
    id                 UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    publication_id     UUID NOT NULL REFERENCES publications(id) ON DELETE CASCADE,
    views              INT NOT NULL DEFAULT 0,
    reactions_total    INT NOT NULL DEFAULT 0,
    reactions_by_type  JSONB NOT NULL DEFAULT '{}',
    forwards           INT NOT NULL DEFAULT 0,
    comments           INT NOT NULL DEFAULT 0,
    subscriber_delta   INT NOT NULL DEFAULT 0,
    button_clicks      JSONB NOT NULL DEFAULT '{}',
    collected_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE publication_reactions (
    id              UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    publication_id  UUID NOT NULL REFERENCES publications(id) ON DELETE CASCADE,
    reaction_type   VARCHAR(64) NOT NULL,
    count           INT NOT NULL DEFAULT 0,
    snapshot_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- +goose Down
DROP TABLE IF EXISTS publication_reactions;
DROP TABLE IF EXISTS analytics_snapshots;
