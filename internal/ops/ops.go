// Package ops contains the watchdog (critical situation detection), usage
// accounting for LLM calls, maintenance and the status report used by the
// API, the admin bot and the operating agent.
package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/alerts"
	"github.com/timofey/newsroom/internal/analytics"
	"github.com/timofey/newsroom/internal/config"
	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/ingest"
	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/queue"
)

// UsageRecorder stores LLM usage in Postgres.
type UsageRecorder struct {
	Pool *pgxpool.Pool
	Log  *slog.Logger
}

// Record implements llm.Recorder.
func (u *UsageRecorder) Record(ctx context.Context, x llm.Usage) {
	_, err := u.Pool.Exec(context.WithoutCancel(ctx), `INSERT INTO llm_usage (purpose, provider, model, input_tokens, output_tokens, images, cost_usd, ok, error) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		x.Purpose, x.Provider, x.Model, x.InputTokens, x.OutputTokens, x.Images, x.CostUSD, x.OK, x.Error)
	if err != nil {
		u.Log.Error("record llm usage", "err", err)
	}
}

// SpentToday implements llm.Recorder (UTC day).
func (u *UsageRecorder) SpentToday(ctx context.Context) (float64, error) {
	var v float64
	err := u.Pool.QueryRow(ctx, `SELECT COALESCE(sum(cost_usd),0) FROM llm_usage WHERE at >= date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'`).Scan(&v)
	return v, err
}

// Status is a snapshot of the system.
type Status struct {
	Paused       bool                     `json:"paused"`
	Channels     []ChannelStatus          `json:"channels"`
	Jobs         map[string]int           `json:"jobs"`
	DeadJobs24h  int                      `json:"dead_jobs_24h"`
	Sources      int                      `json:"active_sources"`
	Collectors   map[string]CollectorInfo `json:"collectors"`
	LLMSpentUSD  float64                  `json:"llm_spent_today_usd"`
	LLMErrors1h  int                      `json:"llm_errors_1h"`
	Alerts24h    int                      `json:"alerts_24h"`
	PendingDelRq int                      `json:"pending_deletion_requests"`
}

// ChannelStatus is the state of one target channel.
type ChannelStatus struct {
	ID             string     `json:"id"`
	Chat           string     `json:"chat"`
	Paused         bool       `json:"paused"`
	PausedReason   string     `json:"paused_reason,omitempty"`
	Scheduled      int        `json:"scheduled"`
	PublishedToday int        `json:"published_today"`
	LastPublished  *time.Time `json:"last_published,omitempty"`
	Failed24h      int        `json:"failed_24h"`
}

// CollectorInfo is the last heartbeat of a collector.
type CollectorInfo struct {
	ingest.Heartbeat
	UpdatedAt time.Time `json:"updated_at"`
	Stale     bool      `json:"stale"`
}

// Ops bundles watchdog dependencies.
type Ops struct {
	Pool      *pgxpool.Pool
	Cfg       *config.Config
	Profiles  []editorial.Profile
	Alerts    alerts.Raiser
	Analytics *analytics.Service
	Log       *slog.Logger
	// EnsureHooks run at the end of every watchdog pass (scheduled jobs).
	EnsureHooks []func(context.Context)
	// Publisher is supervised by the watchdog (nil when this process has no publisher role).
	Publisher PublisherControl

	heal healState
	// watchFrom anchors startup grace when the publisher has not recorded
	// StartedAt yet (the watchdog ran first).
	watchFrom time.Time
	// publishingBlockedUntil is the latest moment nothing could legally go out
	// (daily cap, closed window, pause, or no publishable post). Silence
	// before that is not a stuck publisher.
	publishingBlockedUntil time.Time
}

// Status collects the current status.
func (o *Ops) Status(ctx context.Context) (Status, error) {
	st := Status{Jobs: map[string]int{}, Collectors: map[string]CollectorInfo{}}
	var raw []byte
	if err := o.Pool.QueryRow(ctx, `SELECT value FROM kv WHERE key='paused'`).Scan(&raw); err == nil {
		_ = json.Unmarshal(raw, &st.Paused)
	}
	loc, _ := time.LoadLocation(o.Cfg.Timezone)
	lt := time.Now().In(loc)
	dayStart := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc)
	rows, err := o.Pool.Query(ctx, `
		SELECT c.id, c.chat, c.paused, c.paused_reason,
		  (SELECT count(*) FROM posts p WHERE p.channel_id=c.id AND p.status='scheduled'),
		  (SELECT count(*) FROM posts p WHERE p.channel_id=c.id AND p.status='published' AND p.published_at >= $1),
		  (SELECT max(published_at) FROM posts p WHERE p.channel_id=c.id AND p.status='published'),
		  (SELECT count(*) FROM posts p WHERE p.channel_id=c.id AND p.status IN ('failed','unknown') AND p.updated_at > now()-interval '24 hours')
		FROM channels c ORDER BY c.id`, dayStart)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var c ChannelStatus
		if err := rows.Scan(&c.ID, &c.Chat, &c.Paused, &c.PausedReason, &c.Scheduled, &c.PublishedToday, &c.LastPublished, &c.Failed24h); err != nil {
			rows.Close()
			return st, err
		}
		st.Channels = append(st.Channels, c)
	}
	rows.Close()
	jr, err := o.Pool.Query(ctx, `SELECT status, count(*) FROM jobs WHERE status IN ('queued','running') GROUP BY status`)
	if err != nil {
		return st, err
	}
	for jr.Next() {
		var s string
		var n int
		if err := jr.Scan(&s, &n); err != nil {
			jr.Close()
			return st, err
		}
		st.Jobs[s] = n
	}
	jr.Close()
	_ = o.Pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE status='dead' AND updated_at > now()-interval '24 hours'`).Scan(&st.DeadJobs24h)
	_ = o.Pool.QueryRow(ctx, `SELECT count(*) FROM sources WHERE active`).Scan(&st.Sources)
	_ = o.Pool.QueryRow(ctx, `SELECT count(*) FROM llm_usage WHERE NOT ok AND at > now()-interval '1 hour'`).Scan(&st.LLMErrors1h)
	_ = o.Pool.QueryRow(ctx, `SELECT count(*) FROM alerts WHERE created_at > now()-interval '24 hours'`).Scan(&st.Alerts24h)
	_ = o.Pool.QueryRow(ctx, `SELECT count(*) FROM deletion_requests WHERE status='pending'`).Scan(&st.PendingDelRq)
	st.LLMSpentUSD, _ = (&UsageRecorder{Pool: o.Pool}).SpentToday(ctx)
	hb, err := o.Pool.Query(ctx, `SELECT key, value, updated_at FROM kv WHERE key LIKE 'heartbeat:%'`)
	if err != nil {
		return st, err
	}
	for hb.Next() {
		var key string
		var info CollectorInfo
		var v []byte
		if err := hb.Scan(&key, &v, &info.UpdatedAt); err != nil {
			hb.Close()
			return st, err
		}
		_ = json.Unmarshal(v, &info.Heartbeat)
		info.Stale = time.Since(info.UpdatedAt) > o.Cfg.CollectorStaleAfter
		st.Collectors[strings.TrimPrefix(key, "heartbeat:")] = info
	}
	hb.Close()
	return st, nil
}

// Text renders the status for the admin bot.
func (s Status) Text() string {
	var b strings.Builder
	if s.Paused {
		b.WriteString("ПАУЗА: публикации остановлены\n")
	}
	for _, c := range s.Channels {
		last := "нет"
		if c.LastPublished != nil {
			last = c.LastPublished.Format("02.01 15:04 MST")
		}
		pause := ""
		if c.Paused {
			pause = " (пауза: " + c.PausedReason + ")"
		}
		fmt.Fprintf(&b, "%s%s: сегодня %d, в очереди %d, последний %s, ошибок за сутки %d\n", c.Chat, pause, c.PublishedToday, c.Scheduled, last, c.Failed24h)
	}
	for name, c := range s.Collectors {
		fmt.Fprintf(&b, "Коллектор %s: %s, источников %d, обновлён %s", name, c.Status, c.Sources, c.UpdatedAt.Format("15:04 MST"))
		if c.Stale {
			b.WriteString(" (НЕ ОТВЕЧАЕТ)")
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "Активных источников: %d\nЗадачи: %v, мёртвых за сутки %d\nМодели: потрачено сегодня $%.2f, ошибок за час %d\nЗапросов на удаление: %d",
		s.Sources, s.Jobs, s.DeadJobs24h, s.LLMSpentUSD, s.LLMErrors1h, s.PendingDelRq)
	return b.String()
}

// RunWatchdog checks for critical situations every minute and runs
// maintenance once an hour.
func (o *Ops) RunWatchdog(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	lastMaint := time.Time{}
	for {
		o.Check(ctx)
		if time.Since(lastMaint) > time.Hour {
			o.Maintain(ctx)
			lastMaint = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Check raises alerts for critical situations.
func (o *Ops) Check(ctx context.Context) {
	st, err := o.Status(ctx)
	if err != nil {
		o.Log.Error("watchdog status", "err", err)
		return
	}
	tg, ok := st.Collectors["telegram"]
	switch {
	case !ok:
		o.Alerts.Raise(ctx, "collector-missing", alerts.Critical, "Коллектор Telegram ни разу не выходил на связь. Проверь контейнер collector и вход в аккаунт.")
	case tg.Stale:
		o.Alerts.Raise(ctx, "collector-stale", alerts.Critical, fmt.Sprintf("Коллектор Telegram молчит с %s. Новости не собираются.", tg.UpdatedAt.Format(time.RFC3339)))
	case tg.Status == "auth_required":
		o.Alerts.Raise(ctx, "collector-auth", alerts.Critical, "Сессия Telegram аккаунта недействительна, нужен повторный вход (docker compose run --rm collector login).")
	case !tg.FolderFound:
		o.Alerts.Raise(ctx, "folder-missing", alerts.Critical, "Папка News не найдена в аккаунте Telegram. Источники не обновляются.")
	case tg.Status == "error":
		o.Alerts.Raise(ctx, "collector-error", alerts.Warning, "Ошибка коллектора: "+tg.Error)
	}
	if st.Sources == 0 && ok {
		o.Alerts.Raise(ctx, "no-sources", alerts.Warning, "Нет ни одного активного источника. Добавь каналы в папку News.")
	}
	if st.LLMErrors1h >= 10 {
		o.Alerts.Raise(ctx, "llm-errors", alerts.Critical, fmt.Sprintf("За последний час %d ошибок обращения к моделям. Проверь ключи, баланс и доступность провайдеров.", st.LLMErrors1h))
	}
	var backlog int
	_ = o.Pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE status='queued' AND run_at < now()-interval '30 minutes'`).Scan(&backlog)
	if backlog > 50 {
		o.Alerts.Raise(ctx, "queue-backlog", alerts.Warning, fmt.Sprintf("В очереди %d задач ждут больше 30 минут. Воркеры не успевают или остановлены.", backlog))
	}
	if !st.Paused {
		o.checkSilence(ctx, st)
		o.checkNoPosts(ctx, st, time.Now())
	}
	if o.Analytics != nil {
		loc, _ := time.LoadLocation(o.Cfg.Timezone)
		if err := o.Analytics.MaybeEnqueueWeekly(ctx, time.Now(), loc); err != nil {
			o.Log.Error("enqueue weekly insights", "err", err)
		}
	}
	for _, hook := range o.EnsureHooks {
		hook(ctx)
	}
}

// checkSilence warns when a channel has not published for a long time while
// its window is open and the sources keep posting.
func (o *Ops) checkSilence(ctx context.Context, st Status) {
	var recentSignals int
	_ = o.Pool.QueryRow(ctx, `SELECT count(*) FROM signals WHERE received_at > now()-interval '6 hours'`).Scan(&recentSignals)
	if recentSignals == 0 {
		return
	}
	for _, c := range st.Channels {
		if c.Paused || c.LastPublished == nil {
			continue
		}
		prof, ok := o.profile(c.ID)
		if !ok || !editorial.ClockFor(prof).InWindow(time.Now()) {
			continue
		}
		if time.Since(*c.LastPublished) > o.Cfg.SilenceAlertAfter {
			o.Alerts.Raise(ctx, "silence-"+c.ID, alerts.Warning, fmt.Sprintf("В %s нет публикаций с %s, хотя источники пишут. Проверь очередь и фильтры.", c.Chat, c.LastPublished.Format(time.RFC3339)))
		}
	}
}

// checkNoPosts raises a critical alert when no channel has published for
// NoPostsAlertAfter while a publishing window is open. The silence is counted
// from the later of the last post and the window opening, so the morning start
// does not alert for the night pause.
func (o *Ops) checkNoPosts(ctx context.Context, st Status, now time.Time) {
	h, herr := o.publisherHealth(ctx, st, now)
	if herr != nil {
		o.Log.Error("watchdog publisher health", "err", herr)
	}
	alertNow, expected := false, false
	if herr == nil {
		alertNow, expected = o.watchPublisher(h, now)
	}
	if o.Cfg.NoPostsAlertAfter <= 0 {
		return
	}
	ref, ok := NoPostsSince(st.Channels, o.Profiles, now)
	if !ok || now.Sub(ref) <= o.Cfg.NoPostsAlertAfter {
		// Still alert early when a stuck publisher did not recover after the restart.
		if !alertNow || h.SilentFor <= StuckAfter {
			return
		}
	}
	if herr == nil && expected {
		// Caps, pauses, a closed window, or posts held by the interval.
		// An empty queue after the daily cap is the normal end of the day.
		return
	}
	if herr == nil && h.Stuck() && !alertNow {
		// Self-healing restart is in progress; alert only if it did not help.
		return
	}
	loc, err := time.LoadLocation(o.Cfg.Timezone)
	if err != nil {
		loc = time.UTC
	}
	last := "нет данных"
	if lp := lastPublished(st.Channels); lp != nil {
		last = lp.In(loc).Format("02.01 15:04")
	}
	mins := int(now.Sub(ref).Minutes())
	if !ok {
		mins = int(h.SilentFor.Minutes())
	}
	msg := fmt.Sprintf("Ни в одном канале нет публикаций уже %d мин в окне публикаций (последний пост: %s МСК). Проверь фильтры классификатора, очередь и бюджет LLM.", mins, last)
	if herr == nil {
		msg += overdueNote(h)
		if alertNow {
			msg += " Перезапуск цикла публикации не помог."
		}
	}
	o.Alerts.Raise(ctx, "no-posts", alerts.Critical, msg)
}

// NoPostsSince returns the moment the silence started counting: the latest
// publication in any active channel, but not earlier than the opening of the
// current window. ok is false when no active channel's window is open now.
func NoPostsSince(channels []ChannelStatus, profiles []editorial.Profile, now time.Time) (time.Time, bool) {
	var windowStart time.Time
	open := false
	for _, c := range channels {
		if c.Paused {
			continue
		}
		var prof editorial.Profile
		found := false
		for _, p := range profiles {
			if p.ID == c.ID && !p.Disabled {
				prof, found = p, true
				break
			}
		}
		if !found {
			continue
		}
		clock := editorial.ClockFor(prof)
		if !clock.InWindow(now) {
			continue
		}
		ws := clock.WindowStart(now)
		if !open || ws.Before(windowStart) {
			windowStart = ws
		}
		open = true
	}
	if !open {
		return time.Time{}, false
	}
	ref := windowStart
	if lp := lastPublished(channels); lp != nil && lp.After(ref) {
		ref = *lp
	}
	return ref, true
}

func lastPublished(channels []ChannelStatus) *time.Time {
	var last *time.Time
	for _, c := range channels {
		if c.LastPublished != nil && (last == nil || c.LastPublished.After(*last)) {
			t := *c.LastPublished
			last = &t
		}
	}
	return last
}

func (o *Ops) profile(id string) (editorial.Profile, bool) {
	for _, p := range o.Profiles {
		if p.ID == id {
			return p, true
		}
	}
	return editorial.Profile{}, false
}

// Maintain removes old jobs and media files that no pending post needs.
func (o *Ops) Maintain(ctx context.Context) {
	if n, err := queue.Cleanup(ctx, o.Pool, 7*24*time.Hour); err != nil {
		o.Log.Error("cleanup jobs", "err", err)
	} else if n > 0 {
		o.Log.Info("cleanup jobs", "deleted", n)
	}
	_, _ = o.Pool.Exec(ctx, `DELETE FROM llm_usage WHERE at < now()-interval '90 days'`)
	o.cleanupMedia(ctx, 72*time.Hour)
}

func (o *Ops) cleanupMedia(ctx context.Context, keep time.Duration) {
	dir := filepath.Clean(o.Cfg.MediaDir)
	if o.Cfg.MediaDir == "" || dir == "/" || dir == "." || !filepath.IsAbs(dir) {
		o.Log.Warn("media cleanup skipped: MEDIA_DIR must be an absolute directory", "dir", o.Cfg.MediaDir)
		return
	}
	// Stray credentials and reference material share the persistent media volume.
	inUse := map[string]bool{filepath.Clean(o.Cfg.StrayXTokensPath): true, filepath.Clean(o.Cfg.StrayKnowledgePath): true}
	rows, err := o.Pool.Query(ctx, `SELECT m->>'path' FROM posts, jsonb_array_elements(CASE WHEN jsonb_typeof(media) = 'array' THEN media ELSE '[]'::jsonb END) m WHERE status IN ('scheduled','sending')
		UNION SELECT media_path FROM stray_posts WHERE status IN ('pending_approval','approved')
		UNION SELECT path FROM story_media sm JOIN stories s ON s.id=sm.story_id WHERE s.status IN ('collecting','routed') AND s.updated_at > now()-interval '1 day'`)
	if err != nil {
		o.Log.Error("media in use", "err", err)
		return
	}
	for rows.Next() {
		var p string
		if rows.Scan(&p) == nil {
			inUse[filepath.Clean(p)] = true
		}
	}
	rows.Close()
	cutoff := time.Now().Add(-keep)
	removed := 0
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() && path == filepath.Clean(o.Cfg.StrayJokersDir) {
			return filepath.SkipDir
		}
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.ModTime().After(cutoff) || inUse[filepath.Clean(path)] {
			return nil
		}
		if os.Remove(path) == nil {
			removed++
		}
		return nil
	})
	if removed > 0 {
		o.Log.Info("cleanup media", "removed", removed)
	}
}
