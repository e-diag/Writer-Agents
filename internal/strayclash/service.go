package strayclash

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/config"
	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/telegram"
)

type Service struct {
	cfg     *config.Config
	pool    *pgxpool.Pool
	bot     *telegram.Bot
	model   *llm.Client
	loc     *time.Location
	x       *XClient
	threads *ThreadsClient
}

func New(cfg *config.Config, pool *pgxpool.Pool, bot *telegram.Bot, model *llm.Client) (*Service, error) {
	loc, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		return nil, err
	}
	if cfg.StrayModel != config.StrayAstra || bot == nil || cfg.AlertChatID == 0 {
		return nil, errors.New("stray requires Astra 6.3, Telegram bot and alert chat")
	}
	x, th := Clients(cfg)
	return &Service{cfg, pool, bot, model, loc, x, th}, nil
}

func (s *Service) Tomorrow() string {
	return time.Now().In(s.loc).AddDate(0, 0, 1).Format(time.DateOnly)
}

func (s *Service) RunPlanner(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	var nextPlan time.Time
	for {
		now := time.Now().In(s.loc)
		if now.Hour() >= s.cfg.StrayPlanHour && now.After(nextPlan) {
			nextPlan = now.Add(15 * time.Minute)
			if err := s.Plan(ctx, s.Tomorrow()); err != nil {
				slog.Error("Stray plan failed", "error", err)
			}
		} else if err := s.deliver(ctx); err != nil {
			slog.Error("Stray draft delivery failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) RunPublisher(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := s.publishDue(ctx); err != nil {
			slog.Error("Stray publication failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Commit a fail-closed claim before external I/O. A crash with an unknown
// delivery outcome requires manual reconciliation, never a blind second send.
func (s *Service) publishDue(ctx context.Context) error {
	var id int64
	var platform, text string
	err := s.pool.QueryRow(ctx, `
 UPDATE stray_posts SET last_error='delivery unconfirmed',updated_at=now()
 WHERE id=(SELECT id FROM stray_posts WHERE status='approved' AND last_error='' AND scheduled_at<=now()
 ORDER BY scheduled_at,id LIMIT 1 FOR UPDATE SKIP LOCKED)
 RETURNING id,platform,text`).Scan(&id, &platform, &text)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var external, link string
	if platform == "x" {
		if _, err = s.x.VerifyMe(ctx); err == nil {
			external, err = s.x.CreateTweet(ctx, text)
		}
		if err == nil {
			link = "https://x.com/StrayClash/status/" + external
		}
	} else {
		if _, err = s.threads.VerifyMe(ctx); err == nil {
			external, err = s.threads.PublishText(ctx, text)
		}
		if err == nil {
			link, _ = s.threads.api().Permalink(ctx, s.threads.token, external)
		}
	}
	final, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err != nil {
		_, dbErr := s.pool.Exec(final, `UPDATE stray_posts SET status='failed',last_error=$2,updated_at=now() WHERE id=$1`, id, err.Error())
		return errors.Join(fmt.Errorf("stray post %d: %w", id, err), dbErr)
	}
	_, err = s.pool.Exec(final, `UPDATE stray_posts SET status='published',external_id=$2,external_url=$3,last_error='',published_at=now(),updated_at=now() WHERE id=$1`, id, external, link)
	return err
}
