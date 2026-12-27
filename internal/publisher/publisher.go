// Package publisher sends scheduled posts to the target channels respecting
// the publishing window, daily limits and minimal intervals. It never touches
// messages it did not publish itself.
package publisher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/alerts"
	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/pipeline"
	"github.com/timofey/newsroom/internal/policy"
	"github.com/timofey/newsroom/internal/queue"
	"github.com/timofey/newsroom/internal/telegram"
)

// MaxSendAttempts before a post is marked failed.
const MaxSendAttempts = 5

// Publisher sends due posts.
type Publisher struct {
	Pool     *pgxpool.Pool
	Bot      *telegram.Bot
	Profiles []editorial.Profile
	Alerts   alerts.Raiser
	Log      *slog.Logger
	DryRun   bool
	MediaDir string
	Interval time.Duration
	Now      func() time.Time

	lastTick   atomic.Int64 // unix nano of the last completed tick
	startedAt  atomic.Int64 // unix nano of the first Run, not moved by a restart
	restarts   atomic.Int64
	loopCancel atomic.Pointer[context.CancelFunc]
}

// sendTimeout bounds a Telegram call that is detached from the loop context.
// A watchdog restart must not abort it, and a hung call must not run forever.
const sendTimeout = 2 * time.Minute

// statusTimeout bounds the post-status write after a send attempt. It uses a
// context that survives cancellation of the publish loop, so a restart cannot
// leave the post in "sending".
const statusTimeout = 30 * time.Second

// detached is a timeout that ignores cancellation of parent.
func detached(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), d)
}

func (p *Publisher) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// Recover marks posts that were being sent when the process died. They may or
// may not be in the channel, so they are never resent automatically.
func (p *Publisher) Recover(ctx context.Context) error {
	rows, err := p.Pool.Query(ctx, `UPDATE posts SET status='unknown', last_error='process stopped while sending', updated_at=now() WHERE status='sending' RETURNING id, channel_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var ch string
		if err := rows.Scan(&id, &ch); err != nil {
			return err
		}
		p.Alerts.Raise(ctx, fmt.Sprintf("post-unknown-%d", id), alerts.Critical,
			fmt.Sprintf("Пост #%d для %s отправлялся в момент остановки сервиса. Проверь канал вручную: если поста нет, верни его в очередь через POST /api/posts/%d/requeue.", id, ch, id))
	}
	return rows.Err()
}

// LastTick returns when the publish loop last completed a tick (zero if never).
func (p *Publisher) LastTick() time.Time {
	return unixNanoTime(p.lastTick.Load())
}

// StartedAt returns when Run first began (zero if the loop has not started).
// A restart of the loop does not move it.
func (p *Publisher) StartedAt() time.Time {
	return unixNanoTime(p.startedAt.Load())
}

func unixNanoTime(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

// Restarts returns how many times the publish loop was restarted by the watchdog.
func (p *Publisher) Restarts() int64 { return p.restarts.Load() }

// RestartLoop cancels the current publish loop; Run starts a new one.
// An in-flight Telegram send is not cancelled: it uses its own timeout, and
// the status write afterwards does not use the loop context.
func (p *Publisher) RestartLoop() {
	p.restarts.Add(1)
	if c := p.loopCancel.Load(); c != nil {
		(*c)()
	}
}

// Run publishes until ctx is cancelled. The loop can be restarted by RestartLoop.
func (p *Publisher) Run(ctx context.Context) {
	now := p.now().UnixNano()
	p.startedAt.CompareAndSwap(0, now)
	p.lastTick.Store(now)
	for ctx.Err() == nil {
		lctx, cancel := context.WithCancel(ctx)
		p.loopCancel.Store(&cancel)
		p.runLoop(lctx)
		cancel()
		if ctx.Err() == nil {
			p.Log.Warn("publish loop restarted", "restarts", p.restarts.Load())
		}
	}
}

func (p *Publisher) runLoop(ctx context.Context) {
	interval := p.Interval
	if interval <= 0 {
		interval = 10 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := p.Tick(ctx); err != nil && ctx.Err() == nil {
			p.Log.Error("publisher tick", "err", err)
		}
		p.lastTick.Store(p.now().UnixNano())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick publishes at most one post per channel.
func (p *Publisher) Tick(ctx context.Context) error {
	if paused, _ := GlobalPaused(ctx, p.Pool); paused {
		return nil
	}
	if _, err := p.Pool.Exec(ctx, `UPDATE posts SET status='expired', updated_at=now() WHERE status='scheduled' AND expires_at < now()`); err != nil {
		return err
	}
	var errs []error
	for _, prof := range p.Profiles {
		if prof.Disabled {
			continue
		}
		if err := p.tickChannel(ctx, prof); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", prof.ID, err))
		}
	}
	return errors.Join(errs...)
}

type duePost struct {
	ID       int64
	Text     string
	Media    []pipeline.MediaItem
	Urgent   bool
	Attempts int
	UpdateOf *int64
}

func (p *Publisher) tickChannel(ctx context.Context, prof editorial.Profile) error {
	var paused bool
	if err := p.Pool.QueryRow(ctx, `SELECT paused FROM channels WHERE id=$1`, prof.ID).Scan(&paused); err != nil {
		return err
	}
	if paused {
		return nil
	}
	now := p.now()
	clock := editorial.ClockFor(prof)
	var last *time.Time
	var today int
	err := p.Pool.QueryRow(ctx, `
		SELECT max(published_at), count(*) FILTER (WHERE published_at >= $2)
		FROM posts WHERE channel_id=$1 AND status IN ('published','dry_run')`, prof.ID, clock.DayStart(now)).Scan(&last, &today)
	if err != nil {
		return err
	}
	gate := editorial.Gate{Now: now, PublishedToday: today}
	if last != nil {
		gate.LastPublished = *last
	}

	var post duePost
	var mediaRaw []byte
	err = p.Pool.QueryRow(ctx, `
		SELECT id, text, media, (urgent AND importance >= $3) AS bypass, attempts, update_of FROM posts
		WHERE channel_id=$1 AND status='scheduled' AND not_before <= $2 AND expires_at > $2
		  AND NOT EXISTS (
		    SELECT 1 FROM posts orig
		    WHERE orig.id = posts.update_of AND orig.status IN ('scheduled', 'sending')
		  )
		ORDER BY bypass DESC, importance DESC, created_at ASC LIMIT 1`, prof.ID, now, prof.UrgentMinImportance).
		Scan(&post.ID, &post.Text, &mediaRaw, &post.Urgent, &post.Attempts, &post.UpdateOf)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if ok, _ := gate.Allows(prof, post.Urgent); !ok {
		return nil
	}
	_ = json.Unmarshal(mediaRaw, &post.Media)

	tag, err := p.Pool.Exec(ctx, `UPDATE posts SET status='sending', attempts=attempts+1, updated_at=now() WHERE id=$1 AND status='scheduled'`, post.ID)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	post.Attempts++

	// The send and the status write must finish even if RestartLoop cancels
	// the loop context while Telegram is in flight.
	sctx, cancelSend := detached(ctx, sendTimeout)
	defer cancelSend()
	dctx, cancelStatus := detached(ctx, statusTimeout)
	defer cancelStatus()

	if p.DryRun {
		p.Log.Info("dry run: post not sent", "post", post.ID, "channel", prof.ID, "text", post.Text, "media", len(post.Media))
		_, err := p.Pool.Exec(dctx, `UPDATE posts SET status='dry_run', published_at=$2, updated_at=now() WHERE id=$1`, post.ID, p.now())
		return err
	}

	ids, sendErr := p.send(sctx, prof, post, p.replyTo(sctx, post))
	if sendErr == nil {
		_, err := p.Pool.Exec(dctx, `UPDATE posts SET status='published', telegram_message_ids=$2, published_at=$3, last_error='', updated_at=now() WHERE id=$1`, post.ID, ids, p.now())
		if err != nil {
			// The message is out but we could not record it: never resend.
			p.Alerts.Raise(dctx, fmt.Sprintf("post-record-%d", post.ID), alerts.Critical, fmt.Sprintf("Пост #%d опубликован в %s, но не записан в базу: %v", post.ID, prof.Chat, err))
		}
		p.Log.Info("published", "post", post.ID, "channel", prof.ID, "messages", ids)
		return err
	}
	return p.handleSendError(dctx, prof, post, sendErr)
}

func (p *Publisher) handleSendError(ctx context.Context, prof editorial.Profile, post duePost, sendErr error) error {
	p.Log.Warn("send failed", "post", post.ID, "channel", prof.ID, "attempt", post.Attempts, "err", sendErr)
	if telegram.IsPermissionError(sendErr) {
		_, _ = p.Pool.Exec(ctx, `UPDATE posts SET status='scheduled', last_error=$2, updated_at=now() WHERE id=$1`, post.ID, sendErr.Error())
		_, _ = p.Pool.Exec(ctx, `UPDATE channels SET paused=true, paused_reason=$2, updated_at=now() WHERE id=$1`, prof.ID, "bot has no rights: "+sendErr.Error())
		p.Alerts.Raise(ctx, "bot-rights-"+prof.ID, alerts.Critical,
			fmt.Sprintf("Бот не может публиковать в %s (%v). Канал поставлен на паузу. Нужно выдать боту права администратора с публикацией и удалением сообщений, затем POST /api/channels/%s/resume.", prof.Chat, sendErr, prof.ID))
		return nil
	}
	if telegram.IsRetryable(sendErr) && post.Attempts < MaxSendAttempts {
		delay := queue.Backoff(post.Attempts)
		var api *telegram.APIError
		if errors.As(sendErr, &api) && api.RetryAfter > 0 {
			delay = time.Duration(api.RetryAfter+1) * time.Second
		}
		_, err := p.Pool.Exec(ctx, `UPDATE posts SET status='scheduled', not_before=now()+$2::interval, last_error=$3, updated_at=now() WHERE id=$1`, post.ID, delay.String(), sendErr.Error())
		return err
	}
	_, err := p.Pool.Exec(ctx, `UPDATE posts SET status='failed', last_error=$2, updated_at=now() WHERE id=$1`, post.ID, sendErr.Error())
	p.Alerts.Raise(ctx, "publish-failed-"+prof.ID, alerts.Critical, fmt.Sprintf("Не удалось опубликовать пост #%d в %s после %d попыток: %v", post.ID, prof.Chat, post.Attempts, sendErr))
	return err
}

// replyTo is the first Telegram message of the post this one continues.
// A deleted original, or one that was never delivered, is posted as a normal
// message. A missing message at send time is covered by
// allow_sending_without_reply.
func (p *Publisher) replyTo(ctx context.Context, post duePost) int64 {
	if post.UpdateOf == nil || *post.UpdateOf == 0 {
		return 0
	}
	var status string
	var ids []int64
	err := p.Pool.QueryRow(ctx, `SELECT status, telegram_message_ids FROM posts WHERE id=$1`, *post.UpdateOf).Scan(&status, &ids)
	// Deleted posts and posts that never reached Telegram have no message to
	// reply to. The send then goes out as a normal post.
	if err != nil || status != "published" || len(ids) == 0 {
		return 0
	}
	return ids[0]
}

// send delivers a post. Media that is missing on disk is skipped, duplicate
// photos are dropped, a media upload failure falls back to text only, an HTML
// parse error falls back to escaped plain text.
func (p *Publisher) send(ctx context.Context, prof editorial.Profile, post duePost, replyTo int64) ([]int64, error) {
	var usable []pipeline.MediaItem
	for _, m := range post.Media {
		if !pipeline.IsInside(p.MediaDir, m.Path) {
			continue
		}
		if _, err := os.Stat(m.Path); err != nil {
			continue
		}
		usable = append(usable, m)
	}
	var media []telegram.Media
	for _, m := range pipeline.DedupMedia(usable) {
		media = append(media, telegram.Media{Kind: m.Kind, Path: m.Path})
	}
	chat := prof.Chat
	text := editorial.WithSignatureLink(post.Text, prof)
	ids, err := p.sendOnce(ctx, chat, media, text, replyTo)
	if err != nil && telegram.IsParseError(err) {
		text = editorial.WithSignatureLink(policy.BoldFirstLine(policy.EscapeHTML(policy.PlainText(text))), prof)
		ids, err = p.sendOnce(ctx, chat, media, text, replyTo)
	}
	if err != nil && len(media) > 0 && !telegram.IsRetryable(err) && !telegram.IsPermissionError(err) {
		p.Log.Warn("media send failed, sending text only", "post", post.ID, "err", err)
		ids, err = p.sendOnce(ctx, chat, nil, text, replyTo)
	}
	return ids, err
}

func (p *Publisher) sendOnce(ctx context.Context, chat string, media []telegram.Media, text string, replyTo int64) ([]int64, error) {
	opts := telegram.SendOpts{ReplyTo: replyTo}
	switch {
	case len(media) == 0:
		m, err := p.Bot.SendText(ctx, chat, text, nil, opts)
		return []int64{m.MessageID}, err
	case len(media) == 1:
		m, err := p.Bot.SendMedia(ctx, chat, media[0], text, opts)
		return []int64{m.MessageID}, err
	default:
		msgs, err := p.Bot.SendAlbum(ctx, chat, media, text, opts)
		ids := make([]int64, 0, len(msgs))
		for _, m := range msgs {
			ids = append(ids, m.MessageID)
		}
		return ids, err
	}
}

// GlobalPaused reads the global pause flag.
func GlobalPaused(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	var raw []byte
	err := pool.QueryRow(ctx, `SELECT value FROM kv WHERE key='paused'`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var v bool
	_ = json.Unmarshal(raw, &v)
	return v, nil
}

// SetGlobalPause sets or clears the global pause flag.
func SetGlobalPause(ctx context.Context, pool *pgxpool.Pool, paused bool) error {
	_, err := pool.Exec(ctx, `INSERT INTO kv (key, value) VALUES ('paused', $1) ON CONFLICT (key) DO UPDATE SET value=$1, updated_at=now()`, fmt.Sprint(paused))
	return err
}

// SyncChannels upserts the configured profiles into the channels table.
func SyncChannels(ctx context.Context, pool *pgxpool.Pool, profiles []editorial.Profile) error {
	for _, pr := range profiles {
		if _, err := pool.Exec(ctx, `
			INSERT INTO channels (id, chat, title, enabled) VALUES ($1,$2,$3,$4)
			ON CONFLICT (id) DO UPDATE SET chat=$2, title=$3, enabled=$4, updated_at=now()`,
			pr.ID, pr.Chat, pr.Title, !pr.Disabled); err != nil {
			return err
		}
	}
	return nil
}
