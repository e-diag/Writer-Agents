-- +goose Up
CREATE TABLE stray_posts (
    id BIGSERIAL PRIMARY KEY,
    plan_date DATE NOT NULL,
    platform TEXT NOT NULL CHECK (platform IN ('x','threads')),
    lang TEXT NOT NULL CHECK (lang IN ('en','ru')),
    persona TEXT NOT NULL,
    rubric TEXT NOT NULL,
    text TEXT NOT NULL,
    media_path TEXT NOT NULL DEFAULT '',
    scheduled_at TIMESTAMPTZ NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending_approval'
        CHECK (status IN ('pending_approval','approved','rejected','published','failed')),
    telegram_chat_id BIGINT NOT NULL DEFAULT 0,
    telegram_message_id BIGINT NOT NULL DEFAULT 0,
    external_id TEXT NOT NULL DEFAULT '',
    external_url TEXT NOT NULL DEFAULT '',
    last_error TEXT NOT NULL DEFAULT '',
    approved_at TIMESTAMPTZ,
    published_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX stray_due ON stray_posts(status, scheduled_at);
CREATE UNIQUE INDEX stray_slots ON stray_posts(plan_date, platform, scheduled_at);

-- +goose Down
DROP TABLE stray_posts;
