package postgres

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/domain/source"
)

type SourceRepository struct {
	pool *pgxpool.Pool
}

func NewSourceRepository(pool *pgxpool.Pool) *SourceRepository {
	return &SourceRepository{pool: pool}
}

func (r *SourceRepository) Upsert(ctx context.Context, s *source.Source) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO sources (id, telegram_channel_id, username, title, reliability_score, is_active, discovered_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (telegram_channel_id) DO UPDATE SET
			username = EXCLUDED.username,
			title = EXCLUDED.title,
			is_active = EXCLUDED.is_active
	`, s.ID, s.TelegramChannelID, s.Username, s.Title, s.ReliabilityScore, s.IsActive, s.DiscoveredAt)
	return err
}

func (r *SourceRepository) GetByID(ctx context.Context, id uuid.UUID) (*source.Source, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT id, telegram_channel_id, username, title, reliability_score, is_active, discovered_at
		FROM sources WHERE id = $1
	`, id)
	var s source.Source
	if err := row.Scan(&s.ID, &s.TelegramChannelID, &s.Username, &s.Title, &s.ReliabilityScore, &s.IsActive, &s.DiscoveredAt); err != nil {
		return nil, err
	}
	return &s, nil
}

func (r *SourceRepository) GetByTelegramChannelID(ctx context.Context, channelID int64) (*source.Source, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT id, telegram_channel_id, username, title, reliability_score, is_active, discovered_at
		FROM sources WHERE telegram_channel_id = $1
	`, channelID)
	var s source.Source
	if err := row.Scan(&s.ID, &s.TelegramChannelID, &s.Username, &s.Title, &s.ReliabilityScore, &s.IsActive, &s.DiscoveredAt); err != nil {
		if err == pgx.ErrNoRows {
			return nil, pgx.ErrNoRows
		}
		return nil, err
	}
	return &s, nil
}

func (r *SourceRepository) ListActive(ctx context.Context) ([]*source.Source, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, telegram_channel_id, username, title, reliability_score, is_active, discovered_at
		FROM sources WHERE is_active = TRUE ORDER BY title
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSourceRows(rows)
}

func (r *SourceRepository) ListByChannelID(ctx context.Context, channelID uuid.UUID) ([]*source.Source, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT s.id, s.telegram_channel_id, s.username, s.title, s.reliability_score, s.is_active, s.discovered_at
		FROM sources s
		JOIN channel_sources cs ON cs.source_id = s.id
		WHERE cs.channel_id = $1 AND cs.is_enabled = TRUE
		ORDER BY s.title
	`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSourceRows(rows)
}

func scanSourceRows(rows pgx.Rows) ([]*source.Source, error) {
	var list []*source.Source
	for rows.Next() {
		var s source.Source
		if err := rows.Scan(&s.ID, &s.TelegramChannelID, &s.Username, &s.Title, &s.ReliabilityScore, &s.IsActive, &s.DiscoveredAt); err != nil {
			return nil, err
		}
		list = append(list, &s)
	}
	return list, rows.Err()
}

var _ ports.SourceRepository = (*SourceRepository)(nil)
