package postgres

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/domain/draft"
)

type DraftRepository struct {
	pool *pgxpool.Pool
}

func NewDraftRepository(pool *pgxpool.Pool) *DraftRepository {
	return &DraftRepository{pool: pool}
}

func (r *DraftRepository) Create(ctx context.Context, d *draft.Draft) error {
	entities, _ := json.Marshal(d.Content.Entities)
	media, _ := json.Marshal(d.MediaGroup)
	var keyboard []byte
	if d.InlineKeyboard != nil {
		keyboard, _ = json.Marshal(d.InlineKeyboard)
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO drafts (id, event_id, channel_id, content, parse_mode, entities, inline_keyboard, media_group, status, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
	`, d.ID, d.EventID, d.ChannelID, d.Content.Text, d.Content.ParseMode, entities, keyboard, media, string(d.Status), d.CreatedAt)
	return err
}

func (r *DraftRepository) Update(ctx context.Context, d *draft.Draft) error {
	entities, _ := json.Marshal(d.Content.Entities)
	media, _ := json.Marshal(d.MediaGroup)
	var keyboard []byte
	if d.InlineKeyboard != nil {
		keyboard, _ = json.Marshal(d.InlineKeyboard)
	}
	_, err := r.pool.Exec(ctx, `
		UPDATE drafts SET content=$2, parse_mode=$3, entities=$4, inline_keyboard=$5, media_group=$6, status=$7
		WHERE id=$1
	`, d.ID, d.Content.Text, d.Content.ParseMode, entities, keyboard, media, string(d.Status))
	return err
}

func (r *DraftRepository) GetByID(ctx context.Context, id uuid.UUID) (*draft.Draft, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT id, event_id, channel_id, content, parse_mode, entities, inline_keyboard, media_group, status, created_at
		FROM drafts WHERE id = $1
	`, id)
	return scanDraft(row)
}

func (r *DraftRepository) ListPending(ctx context.Context, channelID uuid.UUID, limit int) ([]*draft.Draft, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, event_id, channel_id, content, parse_mode, entities, inline_keyboard, media_group, status, created_at
		FROM drafts WHERE channel_id = $1 AND status = 'pending' ORDER BY created_at DESC LIMIT $2
	`, channelID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*draft.Draft
	for rows.Next() {
		d, err := scanDraft(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	return list, rows.Err()
}

func scanDraft(row pgx.Row) (*draft.Draft, error) {
	var d draft.Draft
	var status string
	var entities, keyboard, media []byte
	if err := row.Scan(&d.ID, &d.EventID, &d.ChannelID, &d.Content.Text, &d.Content.ParseMode,
		&entities, &keyboard, &media, &status, &d.CreatedAt); err != nil {
		return nil, err
	}
	d.Status = draft.Status(status)
	_ = json.Unmarshal(entities, &d.Content.Entities)
	_ = json.Unmarshal(media, &d.MediaGroup)
	if len(keyboard) > 0 {
		d.InlineKeyboard = &draft.InlineKeyboard{}
		_ = json.Unmarshal(keyboard, d.InlineKeyboard)
	}
	return &d, nil
}

var _ ports.DraftRepository = (*DraftRepository)(nil)
