// Package alerts stores critical situations and delivers them to the owner's
// Telegram (ALERT_TELEGRAM_CHAT_ID) through the bot. Alerts with the same key
// are rate limited so a broken component does not spam the owner.
package alerts

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/policy"
	"github.com/timofey/newsroom/internal/telegram"
)

// Severity levels.
const (
	Critical = "critical"
	Warning  = "warning"
)

// Raiser is what components depend on.
type Raiser interface {
	Raise(ctx context.Context, key, severity, message string)
}

// Alerter persists and delivers alerts.
type Alerter struct {
	pool     *pgxpool.Pool
	bot      *telegram.Bot
	chatID   int64
	cooldown time.Duration
	// keyCooldown overrides cooldown for specific keys.
	keyCooldown map[string]time.Duration
	log         *slog.Logger
}

// New creates an alerter. bot may be nil and chatID 0: alerts are then only
// stored and logged (visible through GET /api/alerts).
func New(pool *pgxpool.Pool, bot *telegram.Bot, chatID int64, log *slog.Logger) *Alerter {
	return &Alerter{pool: pool, bot: bot, chatID: chatID, cooldown: 30 * time.Minute, keyCooldown: map[string]time.Duration{"no-posts": 90 * time.Minute}, log: log}
}

// Raise records an alert and sends it unless the same key fired recently.
// llm-budget is sent at most once per UTC day: the budget stays exhausted
// until midnight, and a 30 minute cooldown was paging the owner all day.
func (a *Alerter) Raise(ctx context.Context, key, severity, message string) {
	a.log.Warn("alert", "key", key, "severity", severity, "message", message)
	recent, err := a.alreadyRaised(ctx, key)
	if err != nil {
		a.log.Error("alert lookup", "err", err)
	}
	if recent {
		return
	}
	var id int64
	if err := a.pool.QueryRow(ctx, `INSERT INTO alerts (key, severity, message) VALUES ($1,$2,$3) RETURNING id`, key, severity, message).Scan(&id); err != nil {
		a.log.Error("store alert", "err", err)
		return
	}
	// Only critical alerts reach the owner; warnings stay in GET /api/alerts
	// for the operating agent.
	if a.bot == nil || a.chatID == 0 || severity != Critical {
		return
	}
	text := fmt.Sprintf("🚨 <b>Редакция: %s</b>\n%s", policy.EscapeHTML(key), policy.EscapeHTML(message))
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	if _, err := a.bot.SendText(sendCtx, fmt.Sprint(a.chatID), text, nil); err != nil {
		_, _ = a.pool.Exec(ctx, `UPDATE alerts SET delivery_error=$2 WHERE id=$1`, id, err.Error())
		a.log.Error("deliver alert", "err", err)
		return
	}
	_, _ = a.pool.Exec(ctx, `UPDATE alerts SET delivered_at=now() WHERE id=$1`, id)
}

func (a *Alerter) alreadyRaised(ctx context.Context, key string) (bool, error) {
	var recent bool
	var err error
	if key == "llm-budget" {
		err = a.pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM alerts
				WHERE key=$1
				  AND created_at >= (date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')
			)`, key).Scan(&recent)
		return recent, err
	}
	err = a.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM alerts WHERE key=$1 AND created_at > now()-$2::interval)`, key, a.cooldownFor(key).String()).Scan(&recent)
	return recent, err
}

func (a *Alerter) cooldownFor(key string) time.Duration {
	if d, ok := a.keyCooldown[key]; ok {
		return d
	}
	return a.cooldown
}
