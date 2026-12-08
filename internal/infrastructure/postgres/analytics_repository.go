package postgres

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/domain/admin"
	"github.com/timofey/newsroom/internal/domain/analytics"
)

type AnalyticsRepository struct {
	pool *pgxpool.Pool
}

func NewAnalyticsRepository(pool *pgxpool.Pool) *AnalyticsRepository {
	return &AnalyticsRepository{pool: pool}
}

func (r *AnalyticsRepository) Create(ctx context.Context, s *analytics.Snapshot) error {
	reactions, _ := json.Marshal(s.ReactionsByType)
	clicks, _ := json.Marshal(s.ButtonClicks)
	_, err := r.pool.Exec(ctx, `
		INSERT INTO analytics_snapshots (id, publication_id, views, reactions_total, reactions_by_type,
			forwards, comments, subscriber_delta, button_clicks, collected_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
	`, s.ID, s.PublicationID, s.Views, s.ReactionsTotal, reactions,
		s.Forwards, s.Comments, s.SubscriberDelta, clicks, s.CollectedAt)
	return err
}

func (r *AnalyticsRepository) GetLatestByPublicationID(ctx context.Context, publicationID uuid.UUID) (*analytics.Snapshot, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT id, publication_id, views, reactions_total, reactions_by_type,
			forwards, comments, subscriber_delta, button_clicks, collected_at
		FROM analytics_snapshots WHERE publication_id = $1 ORDER BY collected_at DESC LIMIT 1
	`, publicationID)
	var s analytics.Snapshot
	var reactions, clicks []byte
	if err := row.Scan(&s.ID, &s.PublicationID, &s.Views, &s.ReactionsTotal, &reactions,
		&s.Forwards, &s.Comments, &s.SubscriberDelta, &clicks, &s.CollectedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(reactions, &s.ReactionsByType)
	_ = json.Unmarshal(clicks, &s.ButtonClicks)
	return &s, nil
}

var _ ports.AnalyticsRepository = (*AnalyticsRepository)(nil)

type AdminRepository struct {
	pool *pgxpool.Pool
}

func NewAdminRepository(pool *pgxpool.Pool) *AdminRepository {
	return &AdminRepository{pool: pool}
}

func (r *AdminRepository) GetByTelegramUserID(ctx context.Context, userID int64) (*admin.Admin, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT id, telegram_user_id, username, role, is_active, created_at
		FROM admins WHERE telegram_user_id = $1
	`, userID)
	var a admin.Admin
	var role string
	if err := row.Scan(&a.ID, &a.TelegramUserID, &a.Username, &role, &a.IsActive, &a.CreatedAt); err != nil {
		return nil, err
	}
	a.Role = admin.Role(role)
	return &a, nil
}

func (r *AdminRepository) List(ctx context.Context) ([]*admin.Admin, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, telegram_user_id, username, role, is_active, created_at FROM admins ORDER BY created_at
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*admin.Admin
	for rows.Next() {
		var a admin.Admin
		var role string
		if err := rows.Scan(&a.ID, &a.TelegramUserID, &a.Username, &role, &a.IsActive, &a.CreatedAt); err != nil {
			return nil, err
		}
		a.Role = admin.Role(role)
		list = append(list, &a)
	}
	return list, rows.Err()
}

func (r *AdminRepository) Create(ctx context.Context, a *admin.Admin) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO admins (id, telegram_user_id, username, role, is_active, created_at)
		VALUES ($1,$2,$3,$4,$5,$6)
		ON CONFLICT (telegram_user_id) DO UPDATE SET username = EXCLUDED.username, is_active = EXCLUDED.is_active
	`, a.ID, a.TelegramUserID, a.Username, string(a.Role), a.IsActive, a.CreatedAt)
	return err
}

func (r *AdminRepository) CreateAuditLog(ctx context.Context, log admin.AuditLog) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO audit_logs (id, admin_id, action, resource_type, resource_id, details, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
	`, log.ID, log.AdminID, log.Action, log.ResourceType, log.ResourceID, log.Details, log.CreatedAt)
	return err
}

var _ ports.AdminRepository = (*AdminRepository)(nil)
