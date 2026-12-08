package postgres

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/domain/channel"
)

type ChannelMemoryRepository struct {
	pool *pgxpool.Pool
}

func NewChannelMemoryRepository(pool *pgxpool.Pool) *ChannelMemoryRepository {
	return &ChannelMemoryRepository{pool: pool}
}

func (r *ChannelMemoryRepository) GetByChannelID(ctx context.Context, channelID uuid.UUID) (*channel.Memory, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT id, channel_id, best_publications, failed_patterns, style_hints,
			preferred_words, avoid_words, admin_preferences, updated_at
		FROM channel_memories WHERE channel_id = $1
	`, channelID)

	var m channel.Memory
	var best, failed, hints, pref, avoid, admin []byte
	if err := row.Scan(&m.ID, &m.ChannelID, &best, &failed, &hints, &pref, &avoid, &admin, &m.UpdatedAt); err != nil {
		if err == pgx.ErrNoRows {
			return channel.NewMemory(channelID), nil
		}
		return nil, err
	}
	_ = json.Unmarshal(best, &m.BestPublications)
	_ = json.Unmarshal(failed, &m.FailedPatterns)
	_ = json.Unmarshal(hints, &m.StyleHints)
	_ = json.Unmarshal(pref, &m.PreferredWords)
	_ = json.Unmarshal(avoid, &m.AvoidWords)
	_ = json.Unmarshal(admin, &m.AdminPreferences)
	if m.AdminPreferences == nil {
		m.AdminPreferences = map[string]string{}
	}
	return &m, nil
}

func (r *ChannelMemoryRepository) Upsert(ctx context.Context, m *channel.Memory) error {
	best, _ := json.Marshal(m.BestPublications)
	failed, _ := json.Marshal(m.FailedPatterns)
	hints, _ := json.Marshal(m.StyleHints)
	pref, _ := json.Marshal(m.PreferredWords)
	avoid, _ := json.Marshal(m.AvoidWords)
	admin, _ := json.Marshal(m.AdminPreferences)
	m.UpdatedAt = time.Now().UTC()

	_, err := r.pool.Exec(ctx, `
		INSERT INTO channel_memories (id, channel_id, best_publications, failed_patterns, style_hints,
			preferred_words, avoid_words, admin_preferences, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (channel_id) DO UPDATE SET
			best_publications = EXCLUDED.best_publications,
			failed_patterns = EXCLUDED.failed_patterns,
			style_hints = EXCLUDED.style_hints,
			preferred_words = EXCLUDED.preferred_words,
			avoid_words = EXCLUDED.avoid_words,
			admin_preferences = EXCLUDED.admin_preferences,
			updated_at = EXCLUDED.updated_at
	`, m.ID, m.ChannelID, best, failed, hints, pref, avoid, admin, m.UpdatedAt)
	return err
}

var _ ports.ChannelMemoryRepository = (*ChannelMemoryRepository)(nil)
