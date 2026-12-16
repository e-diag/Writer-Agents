// Package api exposes health checks, the collector ingest API and the
// operator API used by the agent «Редакция».
//
// Auth: /internal/* requires "Authorization: Bearer $INGEST_TOKEN",
// /api/* requires "Authorization: Bearer $API_TOKEN". An empty token disables
// that part of the API (it answers 503), so nothing is ever open by accident.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/analytics"
	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/ingest"
	"github.com/timofey/newsroom/internal/moderation"
	"github.com/timofey/newsroom/internal/ops"
	"github.com/timofey/newsroom/internal/publisher"
	"github.com/timofey/newsroom/internal/queue"
)

// Server holds API dependencies.
type Server struct {
	Pool        *pgxpool.Pool
	Ingest      *ingest.Service
	Analytics   *analytics.Service
	Moderation  *moderation.Service
	Ops         *ops.Ops
	Profiles    []editorial.Profile
	APIToken    string
	IngestToken string
	Log         *slog.Logger
	// Components reports which optional parts are running (for /readyz).
	Components map[string]string
}

// Handler builds the router.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID, middleware.Recoverer, middleware.Timeout(60*time.Second))
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
	r.Get("/readyz", s.ready)

	r.Route("/internal/v1", func(r chi.Router) {
		r.Use(bearer(s.IngestToken))
		r.Post("/signals", s.postSignal)
		r.Put("/sources/{kind}", s.syncSources)
		r.Post("/heartbeat", s.heartbeat)
		r.Get("/posts/recent", s.recentPosts)
		r.Post("/post-stats", s.postStats)
		r.Post("/channel-stats", s.channelStats)
		r.Get("/channels", s.channels)
	})

	r.Route("/api", func(r chi.Router) {
		r.Use(bearer(s.APIToken))
		r.Get("/status", s.status)
		r.Get("/channels", s.channels)
		r.Post("/pause", s.pauseAll(true))
		r.Post("/resume", s.pauseAll(false))
		r.Post("/channels/{id}/pause", s.pauseChannel(true))
		r.Post("/channels/{id}/resume", s.pauseChannel(false))
		r.Get("/posts", s.listPosts)
		r.Get("/posts/{id}", s.getPost)
		r.Post("/posts/{id}/requeue", s.requeuePost)
		r.Post("/posts/{id}/cancel", s.cancelPost)
		r.Post("/posts/{id}/deletion-request", s.requestDeletion)
		r.Get("/deletion-requests", s.listDeletionRequests)
		r.Get("/stories/{id}", s.getStory)
		r.Get("/sources", s.listSources)
		r.Get("/alerts", s.listAlerts)
		r.Get("/jobs", s.listJobs)
		r.Post("/jobs/{id}/retry", s.retryJob)
		r.Get("/usage", s.usage)
		r.Get("/insights/latest", s.latestInsights)
	})
	return r
}

func bearer(token string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if token == "" {
				writeError(w, http.StatusServiceUnavailable, "this API is disabled: token not configured")
				return
			}
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := s.Pool.Ping(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "db unavailable"})
		return
	}
	if s.Ops != nil && s.Ops.PublisherStalled(time.Now()) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "publisher loop stalled", "components": s.Components})
		return
	}
	writeJSON(w, 200, map[string]any{"status": "ready", "components": s.Components})
}

func (s *Server) postSignal(w http.ResponseWriter, r *http.Request) {
	var sig ingest.Signal
	if !decode(w, r, &sig) {
		return
	}
	res, err := s.Ingest.Ingest(r.Context(), sig)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) syncSources(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Origin  string             `json:"origin"`
		Sources []ingest.SourceRef `json:"sources"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Origin == "" {
		writeError(w, 400, "origin is required")
		return
	}
	res, err := s.Ingest.Sync(r.Context(), chi.URLParam(r, "kind"), body.Origin, body.Sources)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) heartbeat(w http.ResponseWriter, r *http.Request) {
	var hb ingest.Heartbeat
	if !decode(w, r, &hb) {
		return
	}
	if err := s.Ingest.SaveHeartbeat(r.Context(), hb); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"status": "ok"})
}

func (s *Server) recentPosts(w http.ResponseWriter, r *http.Request) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days <= 0 || days > 30 {
		days = 7
	}
	refs, err := s.Analytics.RecentPosts(r.Context(), days)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, refs)
}

func (s *Server) postStats(w http.ResponseWriter, r *http.Request) {
	var stats []analytics.PostStat
	if !decode(w, r, &stats) {
		return
	}
	if err := s.Analytics.SavePostStats(r.Context(), stats); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]int{"saved": len(stats)})
}

func (s *Server) channelStats(w http.ResponseWriter, r *http.Request) {
	var stats []analytics.ChannelStat
	if !decode(w, r, &stats) {
		return
	}
	if err := s.Analytics.SaveChannelStats(r.Context(), stats); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]int{"saved": len(stats)})
}

func (s *Server) channels(w http.ResponseWriter, r *http.Request) {
	type ch struct {
		ID       string `json:"id"`
		Chat     string `json:"chat"`
		Title    string `json:"title"`
		Disabled bool   `json:"disabled"`
	}
	out := make([]ch, 0, len(s.Profiles))
	for _, p := range s.Profiles {
		out = append(out, ch{ID: p.ID, Chat: p.Chat, Title: p.Title, Disabled: p.Disabled})
	}
	writeJSON(w, 200, out)
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	st, err := s.Ops.Status(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, st)
}

func (s *Server) pauseAll(paused bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := publisher.SetGlobalPause(r.Context(), s.Pool, paused); err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]bool{"paused": paused})
	}
}

func (s *Server) pauseChannel(paused bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Reason string `json:"reason"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if err := SetChannelPause(r.Context(), s.Pool, chi.URLParam(r, "id"), paused, body.Reason); err != nil {
			s.fail(w, err)
			return
		}
		writeJSON(w, 200, map[string]bool{"paused": paused})
	}
}

// SetChannelPause pauses or resumes one channel ("" means global).
func SetChannelPause(ctx context.Context, pool *pgxpool.Pool, id string, paused bool, reason string) error {
	if id == "" {
		return publisher.SetGlobalPause(ctx, pool, paused)
	}
	if !paused {
		reason = ""
	}
	tag, err := pool.Exec(ctx, `UPDATE channels SET paused=$2, paused_reason=$3, updated_at=now() WHERE id=$1`, id, paused, reason)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errNotFound
	}
	return nil
}

var errNotFound = errors.New("not found")

type postView struct {
	ID          int64           `json:"id"`
	StoryID     int64           `json:"story_id"`
	ChannelID   string          `json:"channel_id"`
	Status      string          `json:"status"`
	Text        string          `json:"text"`
	Media       json.RawMessage `json:"media"`
	Importance  float64         `json:"importance"`
	Urgent      bool            `json:"urgent"`
	NotBefore   time.Time       `json:"not_before"`
	ExpiresAt   time.Time       `json:"expires_at"`
	PublishedAt *time.Time      `json:"published_at,omitempty"`
	MessageIDs  []int64         `json:"telegram_message_ids"`
	Links       []string        `json:"links,omitempty"`
	LastError   string          `json:"last_error,omitempty"`
}

const postColumns = `id, story_id, channel_id, status, text, media, importance, urgent, not_before, expires_at, published_at, telegram_message_ids, last_error`

func (s *Server) scanPost(row pgx.Row) (postView, error) {
	var p postView
	err := row.Scan(&p.ID, &p.StoryID, &p.ChannelID, &p.Status, &p.Text, &p.Media, &p.Importance, &p.Urgent, &p.NotBefore, &p.ExpiresAt, &p.PublishedAt, &p.MessageIDs, &p.LastError)
	if err != nil {
		return p, err
	}
	for _, prof := range s.Profiles {
		if prof.ID == p.ChannelID {
			for _, id := range p.MessageIDs {
				p.Links = append(p.Links, prof.PostLink(id))
			}
		}
	}
	return p, nil
}

func (s *Server) listPosts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.Pool.Query(r.Context(), `SELECT `+postColumns+` FROM posts
		WHERE ($1='' OR channel_id=$1) AND ($2='' OR status=$2) ORDER BY id DESC LIMIT $3`, q.Get("channel"), q.Get("status"), limit)
	if err != nil {
		s.fail(w, err)
		return
	}
	defer rows.Close()
	out := []postView{}
	for rows.Next() {
		p, err := s.scanPost(rows)
		if err != nil {
			s.fail(w, err)
			return
		}
		out = append(out, p)
	}
	writeJSON(w, 200, out)
}

func (s *Server) getPost(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	p, err := s.scanPost(s.Pool.QueryRow(r.Context(), `SELECT `+postColumns+` FROM posts WHERE id=$1`, id))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, p)
}

func (s *Server) requeuePost(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	tag, err := s.Pool.Exec(r.Context(), `UPDATE posts SET status='scheduled', not_before=now(), expires_at=GREATEST(expires_at, now()+interval '3 hours'), attempts=0, last_error='', updated_at=now()
		WHERE id=$1 AND status IN ('unknown','failed','expired','cancelled')`, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"requeued": tag.RowsAffected() == 1})
}

func (s *Server) cancelPost(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	tag, err := s.Pool.Exec(r.Context(), `UPDATE posts SET status='cancelled', updated_at=now() WHERE id=$1 AND status='scheduled'`, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"cancelled": tag.RowsAffected() == 1})
}

func (s *Server) requestDeletion(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var body struct {
		Reason      string `json:"reason"`
		RequestedBy string `json:"requested_by"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.RequestedBy == "" {
		body.RequestedBy = "api"
	}
	req, err := s.Moderation.RequestDeletion(r.Context(), id, body.Reason, body.RequestedBy)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, req)
}

func (s *Server) listDeletionRequests(w http.ResponseWriter, r *http.Request) {
	s.queryJSON(w, r, `SELECT json_agg(t) FROM (SELECT d.*, p.channel_id, p.telegram_message_ids FROM deletion_requests d JOIN posts p ON p.id=d.post_id ORDER BY d.id DESC LIMIT 50) t`)
}

func (s *Server) getStory(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	s.queryJSON(w, r, `SELECT row_to_json(t) FROM (
		SELECT s.id, s.title, s.status, s.reject_reason, s.importance, s.urgent, s.source_count, s.first_seen_at, s.analysis,
		  (SELECT json_agg(json_build_object('id', g.id, 'source', src.username, 'text', g.text, 'status', g.status, 'filter_reason', g.filter_reason)) FROM signals g JOIN sources src ON src.id=g.source_id WHERE g.story_id=s.id) AS signals,
		  (SELECT json_agg(json_build_object('id', m.id, 'kind', m.kind, 'check_status', m.check_status, 'note', m.check_note)) FROM story_media m WHERE m.story_id=s.id) AS media
		FROM stories s WHERE s.id=$1) t`, id)
}

func (s *Server) listSources(w http.ResponseWriter, r *http.Request) {
	s.queryJSON(w, r, `SELECT json_agg(t) FROM (SELECT id, kind, external_id, username, title, origin, active, last_message_at, deactivated_at FROM sources ORDER BY active DESC, id) t`)
}

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request) {
	s.queryJSON(w, r, `SELECT json_agg(t) FROM (SELECT * FROM alerts ORDER BY id DESC LIMIT 100) t`)
}

func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	if status == "" {
		status = "dead"
	}
	s.queryJSON(w, r, `SELECT json_agg(t) FROM (SELECT id, kind, payload, status, attempts, run_at, last_error, updated_at FROM jobs WHERE status=$1 ORDER BY id DESC LIMIT 100) t`, status)
}

func (s *Server) retryJob(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	done, err := queue.Retry(r.Context(), s.Pool, id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"retried": done})
}

func (s *Server) usage(w http.ResponseWriter, r *http.Request) {
	s.queryJSON(w, r, `SELECT json_agg(t) FROM (SELECT date_trunc('day', at) AS day, provider, model, purpose, count(*) AS calls, sum(input_tokens) AS input_tokens, sum(output_tokens) AS output_tokens, round(sum(cost_usd)::numeric, 4) AS cost_usd, count(*) FILTER (WHERE NOT ok) AS errors
		FROM llm_usage WHERE at > now()-interval '14 days' GROUP BY 1,2,3,4 ORDER BY 1 DESC, 8 DESC) t`)
}

func (s *Server) latestInsights(w http.ResponseWriter, r *http.Request) {
	s.queryJSON(w, r, `SELECT row_to_json(t) FROM (SELECT week_start, content, created_at FROM insights ORDER BY week_start DESC LIMIT 1) t`)
}

// queryJSON runs a query that returns one JSON value.
func (s *Server) queryJSON(w http.ResponseWriter, r *http.Request, sql string, args ...any) {
	var raw []byte
	if err := s.Pool.QueryRow(r.Context(), sql, args...).Scan(&raw); err != nil {
		s.fail(w, err)
		return
	}
	if raw == nil {
		raw = []byte("null")
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

func idParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, 400, "bad id")
		return 0, false
	}
	return id, true
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(v); err != nil {
		writeError(w, 400, "bad json: "+err.Error())
		return false
	}
	return true
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, pgx.ErrNoRows), errors.Is(err, errNotFound):
		writeError(w, 404, "not found")
	case errors.Is(err, ingest.ErrInvalid):
		writeError(w, 400, err.Error())
	case errors.Is(err, moderation.ErrNotPublished):
		writeError(w, 409, err.Error())
	default:
		s.Log.Error("api error", "err", err)
		writeError(w, 500, err.Error())
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
