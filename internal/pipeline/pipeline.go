// Package pipeline turns raw source posts (signals) into scheduled posts:
//
//	signal.process -> dedup into a story (embeddings or lexical fallback)
//	story.analyze  -> classify, apply content policy, route to channels
//	story.media    -> watermark check, replacement images
//	post.write     -> per-channel text, style checks, schedule
//
// Every step is a queue job; state changes and follow-up jobs are committed in
// one transaction, and every handler is idempotent.
package pipeline

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/timofey/newsroom/internal/alerts"
	"github.com/timofey/newsroom/internal/config"
	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/queue"
)

// Job kinds.
const (
	KindProcessSignal = "signal.process"
	KindAnalyzeStory  = "story.analyze"
	KindStoryMedia    = "story.media"
	KindWritePost     = "post.write"
)

// LLM is the subset of the model client the pipeline uses.
type LLM interface {
	ChatJSON(ctx context.Context, req llm.ChatRequest) (llm.ChatResult, error)
	Embed(ctx context.Context, text string) ([]float32, error)
	GenerateImage(ctx context.Context, prompt string) ([]byte, error)
	Configured(purpose string) bool
	EmbeddingsConfigured() bool
	ImagesConfigured() bool
}

// Pipeline holds dependencies of all handlers.
type Pipeline struct {
	Pool     *pgxpool.Pool
	LLM      LLM
	Profiles []editorial.Profile
	Cfg      *config.Config
	Alerts   alerts.Raiser
	Log      *slog.Logger
	Now      func() time.Time
}

// Register wires handlers into a worker.
func (p *Pipeline) Register(w *queue.Worker) {
	w.Handle(KindProcessSignal, p.ProcessSignal)
	w.Handle(KindAnalyzeStory, p.AnalyzeStory)
	w.Handle(KindStoryMedia, p.PrepareMedia)
	w.Handle(KindWritePost, p.WritePost)
}

func (p *Pipeline) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Pipeline) profile(id string) (editorial.Profile, bool) {
	for _, pr := range p.Profiles {
		if pr.ID == id {
			return pr, true
		}
	}
	return editorial.Profile{}, false
}

// budgetAware converts a spent budget into a reschedule for the next day so
// jobs are not burned as failures, and raises one alert.
func (p *Pipeline) budgetAware(ctx context.Context, err error) error {
	if err == nil || !errors.Is(err, llm.ErrBudgetExceeded) {
		return err
	}
	p.Alerts.Raise(ctx, "llm-budget", alerts.Critical, "Дневной лимит расходов на модели исчерпан, обработка новостей отложена до следующих суток (UTC). "+err.Error())
	next := time.Now().UTC().Truncate(24 * time.Hour).Add(24*time.Hour + 5*time.Minute)
	return &queue.RetryAt{At: next, Reason: err.Error()}
}
