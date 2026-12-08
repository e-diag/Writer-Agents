package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/domain/channel"
)

type ChannelRepository struct {
	pool *pgxpool.Pool
}

func NewChannelRepository(pool *pgxpool.Pool) *ChannelRepository {
	return &ChannelRepository{pool: pool}
}

func (r *ChannelRepository) Create(ctx context.Context, c *channel.Channel) error {
	flags, err := json.Marshal(c.Features)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `
		INSERT INTO channels (id, telegram_channel_id, title, auto_publish, max_posts_per_day,
			min_publish_interval, tone, style, target_length, min_importance, feature_flags, is_active, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
	`, c.ID, c.TelegramChannelID, c.Title, c.AutoPublish, c.MaxPostsPerDay,
		c.MinPublishInterval.String(), c.Tone, string(c.Style), string(c.TargetLength),
		c.MinImportance, flags, c.IsActive, c.CreatedAt)
	return err
}

func (r *ChannelRepository) Update(ctx context.Context, c *channel.Channel) error {
	flags, err := json.Marshal(c.Features)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `
		UPDATE channels SET title=$2, auto_publish=$3, max_posts_per_day=$4, min_publish_interval=$5,
			tone=$6, style=$7, target_length=$8, min_importance=$9, feature_flags=$10, is_active=$11
		WHERE id=$1
	`, c.ID, c.Title, c.AutoPublish, c.MaxPostsPerDay, c.MinPublishInterval.String(),
		c.Tone, string(c.Style), string(c.TargetLength), c.MinImportance, flags, c.IsActive)
	return err
}

func (r *ChannelRepository) GetByID(ctx context.Context, id uuid.UUID) (*channel.Channel, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT id, telegram_channel_id, title, auto_publish, max_posts_per_day,
			min_publish_interval, tone, style, target_length, min_importance, feature_flags, is_active, created_at
		FROM channels WHERE id = $1
	`, id)
	return scanChannel(row)
}

func (r *ChannelRepository) GetByTelegramChannelID(ctx context.Context, tgID int64) (*channel.Channel, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT id, telegram_channel_id, title, auto_publish, max_posts_per_day,
			min_publish_interval, tone, style, target_length, min_importance, feature_flags, is_active, created_at
		FROM channels WHERE telegram_channel_id = $1
	`, tgID)
	return scanChannel(row)
}

func (r *ChannelRepository) ListActive(ctx context.Context) ([]*channel.Channel, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, telegram_channel_id, title, auto_publish, max_posts_per_day,
			min_publish_interval, tone, style, target_length, min_importance, feature_flags, is_active, created_at
		FROM channels WHERE is_active = TRUE ORDER BY title
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []*channel.Channel
	for rows.Next() {
		c, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		srcIDs, err := r.loadSourceIDs(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		c.SourceIDs = srcIDs
		list = append(list, c)
	}
	return list, rows.Err()
}

func (r *ChannelRepository) AssignSource(ctx context.Context, channelID, sourceID uuid.UUID) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO channel_sources (channel_id, source_id, is_enabled, assigned_at)
		VALUES ($1, $2, TRUE, NOW())
		ON CONFLICT (channel_id, source_id) DO UPDATE SET is_enabled = TRUE
	`, channelID, sourceID)
	return err
}

func (r *ChannelRepository) UnassignSource(ctx context.Context, channelID, sourceID uuid.UUID) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE channel_sources SET is_enabled = FALSE WHERE channel_id = $1 AND source_id = $2
	`, channelID, sourceID)
	return err
}

func (r *ChannelRepository) loadSourceIDs(ctx context.Context, channelID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT source_id FROM channel_sources WHERE channel_id = $1 AND is_enabled = TRUE
	`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func scanChannel(row pgx.Row) (*channel.Channel, error) {
	var c channel.Channel
	var interval string
	var style, length string
	var flags []byte
	if err := row.Scan(
		&c.ID, &c.TelegramChannelID, &c.Title, &c.AutoPublish, &c.MaxPostsPerDay,
		&interval, &c.Tone, &style, &length, &c.MinImportance, &flags, &c.IsActive, &c.CreatedAt,
	); err != nil {
		if err == pgx.ErrNoRows {
			return nil, fmt.Errorf("channel not found")
		}
		return nil, err
	}
	c.Style = channel.Style(style)
	c.TargetLength = channel.LengthPreset(length)
	if d, err := time.ParseDuration(interval); err == nil {
		c.MinPublishInterval = d
	}
	if len(flags) > 0 {
		_ = json.Unmarshal(flags, &c.Features)
	}
	return &c, nil
}

var _ ports.ChannelRepository = (*ChannelRepository)(nil)
