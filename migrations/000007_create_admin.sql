-- +goose Up
CREATE TABLE admins (
    id                UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    telegram_user_id  BIGINT NOT NULL UNIQUE,
    username          VARCHAR(255) NOT NULL DEFAULT '',
    role              VARCHAR(32) NOT NULL DEFAULT 'admin',
    is_active         BOOLEAN NOT NULL DEFAULT TRUE,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE admin_channel_access (
    admin_id           UUID NOT NULL REFERENCES admins(id) ON DELETE CASCADE,
    channel_id         UUID NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    permission_level   VARCHAR(32) NOT NULL DEFAULT 'view',
    PRIMARY KEY (admin_id, channel_id)
);

CREATE TABLE audit_logs (
    id              UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    admin_id        UUID REFERENCES admins(id) ON DELETE SET NULL,
    action          VARCHAR(128) NOT NULL,
    resource_type   VARCHAR(64) NOT NULL,
    resource_id     UUID NOT NULL,
    details         JSONB NOT NULL DEFAULT '{}',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- +goose Down
DROP TABLE IF EXISTS audit_logs;
DROP TABLE IF EXISTS admin_channel_access;
DROP TABLE IF EXISTS admins;
