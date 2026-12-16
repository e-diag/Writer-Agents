package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/queue"
)

type storyPayload struct {
	StoryID int64 `json:"story_id"`
}

// StoryAnalysis is stored in stories.analysis.
type StoryAnalysis struct {
	Analysis editorial.Analysis `json:"analysis"`
	Choices  []editorial.Choice `json:"choices"`
	Urgent   bool               `json:"urgent"`
	Model    string             `json:"model"`
}

// AnalyzeStory classifies a story and routes it to channels.
func (p *Pipeline) AnalyzeStory(ctx context.Context, job queue.Job) error {
	var in storyPayload
	if err := json.Unmarshal(job.Payload, &in); err != nil {
		return &queue.Permanent{Err: err}
	}
	var status string
	var sourceCount int
	err := p.Pool.QueryRow(ctx, `SELECT status, source_count FROM stories WHERE id=$1`, in.StoryID).Scan(&status, &sourceCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if status != "collecting" {
		return nil
	}
	items, err := p.storySources(ctx, in.StoryID, 6)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		_, err := p.Pool.Exec(ctx, `UPDATE stories SET status='rejected', reject_reason='no sources' WHERE id=$1`, in.StoryID)
		return err
	}
	res, err := p.LLM.ChatJSON(ctx, llm.ChatRequest{
		Purpose:     llm.PurposeClassify,
		System:      editorial.ClassifierSystemPrompt(p.Profiles),
		Messages:    []llm.Message{{Role: "user", Text: editorial.ClassifierUserPrompt(items)}},
		Temperature: 0.1,
		MaxTokens:   1500,
	})
	if err != nil {
		return p.budgetAware(ctx, err)
	}
	var a editorial.Analysis
	if err := json.Unmarshal([]byte(res.Content), &a); err != nil {
		return fmt.Errorf("decode analysis: %w", err)
	}
	a.Clamp()
	// Several independent sources make a story more important.
	a.Importance = math.Min(1, a.Importance+0.05*float64(min(sourceCount-1, 3)))

	dec := editorial.Route(a, p.Profiles, p.Cfg.MaxChannelsPerStory)
	if dec.Reject == "" {
		kept, err := p.keepWritable(ctx, in.StoryID, dec.Choices, dec.Urgent, a.Importance)
		if err != nil {
			return err
		}
		if len(dec.Choices) > 0 && len(kept) == 0 {
			dec.Reject = "daily cap"
			p.Log.Info("dropping story: only fitting channel is at its daily cap", "story", in.StoryID)
		}
		dec.Choices = kept
	}
	sa := StoryAnalysis{Analysis: a, Choices: dec.Choices, Urgent: dec.Urgent, Model: res.Route.Provider + ":" + res.Route.Model}
	raw, _ := json.Marshal(sa)
	title := a.Headline
	if title == "" {
		title = firstLine(items[0].Text, 200)
	}

	return pgx.BeginFunc(ctx, p.Pool, func(tx pgx.Tx) error {
		newStatus := "routed"
		if dec.Reject != "" {
			newStatus = "rejected"
		}
		tag, err := tx.Exec(ctx, `UPDATE stories SET status=$2, reject_reason=$3, analysis=$4, importance=$5, urgent=$6, title=$7, analyzed_at=now(), updated_at=now() WHERE id=$1 AND status='collecting'`,
			in.StoryID, newStatus, dec.Reject, raw, a.Importance, dec.Urgent, truncateRunes(title, 300))
		if err != nil || tag.RowsAffected() == 0 || dec.Reject != "" {
			return err
		}
		// The media step also creates an illustration when the story has no usable media.
		if _, err := queue.Enqueue(ctx, tx, KindStoryMedia, storyPayload{StoryID: in.StoryID}, queue.Options{DedupKey: fmt.Sprintf("media:%d", in.StoryID)}); err != nil {
			return err
		}
		return nil
	})
}

type writePayload struct {
	StoryID   int64  `json:"story_id"`
	ChannelID string `json:"channel_id"`
	Angle     string `json:"angle"`
}

// enqueueWrites schedules the writer job for the one channel the router picked.
func enqueueWrites(ctx context.Context, tx pgx.Tx, storyID int64, choices []editorial.Choice, now time.Time) error {
	for _, c := range choices {
		_, err := queue.Enqueue(ctx, tx, KindWritePost, writePayload{StoryID: storyID, ChannelID: c.ChannelID, Angle: c.Angle}, queue.Options{
			DedupKey: fmt.Sprintf("write:%d:%s", storyID, c.ChannelID),
			RunAt:    now,
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (p *Pipeline) storySources(ctx context.Context, storyID int64, limit int) ([]editorial.SourceItem, error) {
	rows, err := p.Pool.Query(ctx, `
		SELECT COALESCE(NULLIF(src.title,''), src.username), s.text, s.url
		FROM signals s JOIN sources src ON src.id=s.source_id
		WHERE s.story_id=$1 ORDER BY s.posted_at LIMIT $2`, storyID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []editorial.SourceItem
	for rows.Next() {
		var it editorial.SourceItem
		if err := rows.Scan(&it.Source, &it.Text, &it.URL); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (p *Pipeline) loadAnalysis(ctx context.Context, storyID int64) (StoryAnalysis, error) {
	var raw []byte
	if err := p.Pool.QueryRow(ctx, `SELECT analysis FROM stories WHERE id=$1`, storyID).Scan(&raw); err != nil {
		return StoryAnalysis{}, err
	}
	var sa StoryAnalysis
	err := json.Unmarshal(raw, &sa)
	return sa, err
}
