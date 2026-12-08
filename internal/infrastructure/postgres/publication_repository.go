package postgres

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/domain/publication"
)

type PublicationRepository struct {
	pool *pgxpool.Pool
}

func NewPublicationRepository(pool *pgxpool.Pool) *PublicationRepository {
	return &PublicationRepository{pool: pool}
}

func (r *PublicationRepository) Create(ctx context.Context, p *publication.Publication) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO publications (id, draft_id, event_id, channel_id, telegram_message_id,
			decision, decision_reason, scheduled_for, published_at, status)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
	`, p.ID, p.DraftID, p.EventID, p.ChannelID, nullInt64(p.TelegramMessageID),
		string(p.Decision), p.DecisionReason, p.ScheduledFor, p.PublishedAt, string(p.Status))
	return err
}

func (r *PublicationRepository) Update(ctx context.Context, p *publication.Publication) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE publications SET telegram_message_id=$2, scheduled_for=$3, published_at=$4, status=$5, decision_reason=$6
		WHERE id=$1
	`, p.ID, nullInt64(p.TelegramMessageID), p.ScheduledFor, p.PublishedAt, string(p.Status), p.DecisionReason)
	return err
}

func (r *PublicationRepository) GetByID(ctx context.Context, id uuid.UUID) (*publication.Publication, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT id, draft_id, event_id, channel_id, telegram_message_id, decision, decision_reason, scheduled_for, published_at, status
		FROM publications WHERE id = $1
	`, id)
	var p publication.Publication
	var decision, status string
	var msgID *int64
	if err := row.Scan(&p.ID, &p.DraftID, &p.EventID, &p.ChannelID, &msgID,
		&decision, &p.DecisionReason, &p.ScheduledFor, &p.PublishedAt, &status); err != nil {
		return nil, err
	}
	p.Decision = publication.Decision(decision)
	p.Status = publication.Status(status)
	if msgID != nil {
		p.TelegramMessageID = *msgID
	}
	return &p, nil
}

func (r *PublicationRepository) CountPublishedToday(ctx context.Context, channelID uuid.UUID) (int, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM publications
		WHERE channel_id = $1 AND status = 'published' AND published_at >= CURRENT_DATE
	`, channelID)
	var n int
	return n, row.Scan(&n)
}

func (r *PublicationRepository) LastPublishedAt(ctx context.Context, channelID uuid.UUID) (*time.Time, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT published_at FROM publications
		WHERE channel_id = $1 AND status = 'published' AND published_at IS NOT NULL
		ORDER BY published_at DESC LIMIT 1
	`, channelID)
	var t *time.Time
	if err := row.Scan(&t); err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return t, nil
}

func nullInt64(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}

var _ ports.PublicationRepository = (*PublicationRepository)(nil)
