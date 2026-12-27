// Package threads mirrors the best posts of the eDNews channel to Threads.
// One story is published at most once. The access token is never written to logs.
package threads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/alerts"
	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/queue"
)

const (
	// KindPlan looks at the day and enqueues at most one publish.
	KindPlan = "threads.plan"
	// KindPublish writes one short post to Threads.
	KindPublish = "threads.publish"

	tokenRefreshEvery = 7 * 24 * time.Hour
	publishAttempts   = 5
)

// TextModel is the cheap chat route used to shorten a post.
type TextModel interface {
	ChatJSON(ctx context.Context, req llm.ChatRequest) (llm.ChatResult, error)
}

// Service mirrors eDNews into Threads through the job queue.
type Service struct {
	Pool     *pgxpool.Pool
	LLM      TextModel
	Alerts   alerts.Raiser
	Log      *slog.Logger
	Client   *Client
	UserID   string
	EnvToken string
	Enabled  bool
	DryRun   bool
	// AppendLink adds the Telegram post or channel URL. Default is off.
	AppendLink  bool
	Clock       Clock
	Now         func() time.Time
	ChannelLink string
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) clock() Clock {
	if s.Clock.Loc == nil && s.Clock.StartHour == 0 {
		return DefaultClock()
	}
	return s.Clock
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.New(slog.DiscardHandler)
}

func (s *Service) link() string {
	if s.ChannelLink != "" {
		return s.ChannelLink
	}
	return ChannelLink
}

// trailer is the Telegram URL appended to a Threads post.
// Empty unless AppendLink is on, so the suffix can be turned back on
// with THREADS_APPEND_LINK=true.
func (s *Service) trailer(post loadedPost) string {
	if s == nil || !s.AppendLink {
		return ""
	}
	if post.Link != "" {
		return post.Link
	}
	return s.link()
}

// Register wires the mirror into a worker. Handlers no-op when the feature
// flag is off, so a leftover job does not page the owner.
func (s *Service) Register(w *queue.Worker) {
	w.Handle(KindPlan, s.Plan)
	w.Handle(KindPublish, s.Publish)
}

// Ensure queues the planner when it is not already waiting.
// A finished planner row does not block the next one: the dedup key is unique
// per enqueue, and only a queued or running job counts as alive.
func (s *Service) Ensure(ctx context.Context) error {
	if s == nil || !s.Enabled || s.Pool == nil {
		return nil
	}
	var alive bool
	if err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE kind=$1 AND status IN ('queued','running'))`, KindPlan).Scan(&alive); err != nil {
		return err
	}
	if alive {
		return nil
	}
	_, err := queue.Enqueue(ctx, s.Pool, KindPlan, map[string]string{}, queue.Options{
		DedupKey:    fmt.Sprintf("threads:plan:%d", s.now().UnixNano()),
		MaxAttempts: 6,
	})
	return err
}

// Plan publishes at most one short post per run and reschedules itself.
func (s *Service) Plan(ctx context.Context, _ queue.Job) error {
	if !s.Enabled {
		return nil
	}
	if _, err := s.token(ctx); err != nil {
		s.log().Warn("threads token", "err", Redact(err.Error(), s.EnvToken))
		return later(s.clock().Soon(s.now(), 30*time.Minute), "token unavailable")
	}
	if paused, err := s.paused(ctx); err != nil {
		return err
	} else if paused {
		return later(s.clock().Soon(s.now(), 15*time.Minute), "paused")
	}
	now := s.now()
	clock := s.clock()
	if !clock.InWindow(now) {
		return later(clock.NextOpen(now), "outside window")
	}
	inFlight, err := s.publishInFlight(ctx)
	if err != nil {
		return err
	}
	if inFlight {
		return later(clock.Soon(now, 15*time.Minute), "publish in flight")
	}
	sent, last, err := s.dayState(ctx, now)
	if err != nil {
		return err
	}
	cands, err := s.candidates(ctx, now)
	if err != nil {
		return err
	}
	if sent >= clock.maxPerDay() {
		return later(clock.TomorrowOpen(now), "daily cap")
	}
	if len(cands) == 0 {
		return later(clock.Poll(now), "no ednews posts")
	}
	next := clock.NextAttempt(now, last, sent)
	if next.After(now.Add(2 * time.Second)) {
		return later(next, "waiting for slot")
	}
	best := cands[0]
	ok, err := queue.Enqueue(ctx, s.Pool, KindPublish, map[string]int64{"post_id": best.PostID}, queue.Options{
		DedupKey:    fmt.Sprintf("threads:publish:%d", best.PostID),
		MaxAttempts: publishAttempts,
	})
	if err != nil {
		return err
	}
	if !ok {
		return later(clock.Soon(now, 15*time.Minute), "publish already queued")
	}
	follow := clock.NextAttempt(now, now, sent+1)
	if !follow.After(now) {
		follow = now.Add(clock.minInterval())
	}
	return later(follow, "next slot")
}

// Publish sends one claimed eDNews post. Budget exhaustion waits inside the
// window and does not alert. A hard failure alerts once, on the last attempt.
func (s *Service) Publish(ctx context.Context, job queue.Job) error {
	if !s.Enabled {
		return nil
	}
	var in struct {
		PostID int64 `json:"post_id"`
	}
	if err := json.Unmarshal(job.Payload, &in); err != nil || in.PostID == 0 {
		return &queue.Permanent{Err: fmt.Errorf("threads publish: bad payload")}
	}
	err := s.publish(ctx, in.PostID)
	if err == nil {
		return nil
	}
	if errors.Is(err, llm.ErrBudgetExceeded) {
		return later(s.clock().Soon(s.now(), 30*time.Minute), "llm budget")
	}
	var perm *queue.Permanent
	if errors.As(err, &perm) {
		return err
	}
	var api *APIError
	last := job.Attempts >= job.MaxAttempts || (errors.As(err, &api) && !api.Temporary())
	if !last {
		return err
	}
	msg := Redact(err.Error(), s.EnvToken)
	if markErr := s.markFailed(ctx, in.PostID, msg); markErr != nil {
		return markErr
	}
	s.alert(ctx, fmt.Sprintf("threads-publish-%d", in.PostID),
		fmt.Sprintf("Короткий пост eDNews #%d не ушёл в Threads: %s.", in.PostID, truncateAlert(msg)))
	return nil
}

func later(at time.Time, reason string) error {
	return &queue.RetryAt{At: at, Reason: reason}
}

func (s *Service) alert(ctx context.Context, key, message string) {
	if s.Alerts == nil {
		return
	}
	s.Alerts.Raise(ctx, key, alerts.Critical, message)
}

func truncateAlert(s string) string {
	r := []rune(s)
	if len(r) <= 300 {
		return s
	}
	return string(r[:300])
}

type mirrorRow struct {
	Status     string
	Text       string
	CreationID string
	MediaID    string
}

func (s *Service) publish(ctx context.Context, postID int64) error {
	post, err := s.loadPost(ctx, postID)
	if err != nil {
		return err
	}
	if post.ChannelID != ChannelID || post.Status != "published" {
		return nil
	}
	row, ok, err := s.loadMirror(ctx, postID)
	if err != nil {
		return err
	}
	if ok && (row.Status == "published" || row.Status == "dry_run" || row.Status == "failed" || row.Status == "skipped") {
		return nil
	}
	if IsTragedy(post.Text) {
		return s.markSkipped(ctx, post, "tragedy")
	}
	text := ""
	creationID := ""
	if ok {
		text = row.Text
		creationID = row.CreationID
	}
	link := s.trailer(post)
	if text == "" {
		text, err = s.shorten(ctx, post.Text, link)
		if errors.Is(err, errSkip) {
			return s.markSkipped(ctx, post, "llm skip")
		}
		if err != nil {
			return err
		}
		if text == "" {
			return errors.New("threads: empty text")
		}
		if IsTragedy(text) {
			return s.markSkipped(ctx, post, "tragedy")
		}
		claimed, err := s.claim(ctx, post, text)
		if err != nil {
			return err
		}
		if !claimed {
			return nil
		}
	} else if IsTragedy(text) {
		return s.markSkipped(ctx, post, "tragedy")
	}
	if s.DryRun {
		return s.markDryRun(ctx, postID, text)
	}
	if s.Client == nil || s.UserID == "" {
		return errors.New("threads client is not configured")
	}
	token, err := s.token(ctx)
	if err != nil {
		return err
	}
	if creationID == "" {
		creationID, err = s.create(ctx, token, text, post.ImageURL)
		if err != nil {
			return err
		}
		if err := s.saveCreation(ctx, postID, creationID); err != nil {
			return err
		}
	}
	mediaID, err := s.Client.Publish(ctx, s.UserID, token, creationID)
	if err != nil {
		return err
	}
	permalink, perr := s.Client.Permalink(ctx, token, mediaID)
	if perr != nil {
		s.log().Warn("threads permalink", "post_id", postID, "err", Redact(perr.Error(), token))
	}
	if err := s.markPublished(ctx, postID, mediaID, permalink); err != nil {
		return err
	}
	s.log().Info("threads published", "post_id", postID, "media_id", mediaID)
	return nil
}

func (s *Service) create(ctx context.Context, token, text, imageURL string) (string, error) {
	if imageURL != "" {
		id, err := s.Client.CreateContainer(ctx, s.UserID, token, Container{MediaType: "IMAGE", Text: text, ImageURL: imageURL})
		if err == nil {
			return id, nil
		}
		var api *APIError
		if errors.As(err, &api) && !api.Temporary() {
			s.log().Warn("threads image rejected, posting text", "err", Redact(err.Error(), token))
		} else {
			return "", err
		}
	}
	return s.Client.CreateContainer(ctx, s.UserID, token, Container{MediaType: "TEXT", Text: text})
}
