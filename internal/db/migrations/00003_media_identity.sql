-- +goose Up
-- Identity of a downloaded file, so the same photo attached from several
-- sources can be dropped before an album is sent.
ALTER TABLE story_media ADD COLUMN IF NOT EXISTS file_unique_id TEXT NOT NULL DEFAULT '';
ALTER TABLE story_media ADD COLUMN IF NOT EXISTS source_url TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE story_media DROP COLUMN IF EXISTS source_url;
ALTER TABLE story_media DROP COLUMN IF EXISTS file_unique_id;
