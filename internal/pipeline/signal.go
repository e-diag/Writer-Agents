package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"

	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/policy"
	"github.com/timofey/newsroom/internal/queue"
)

// MediaItem is a media file reference stored with signals and posts.
type MediaItem struct {
	Kind         string `json:"kind"`
	Path         string `json:"path"`
	SizeBytes    int64  `json:"size_bytes,omitempty"`
	FileUniqueID string `json:"file_unique_id,omitempty"`
	URL          string `json:"url,omitempty"`
}

// SignalMeta is collector metadata of a source post.
type SignalMeta struct {
	HasURLButtons bool   `json:"has_url_buttons"`
	ForwardedFrom string `json:"forwarded_from,omitempty"`
}

type signalPayload struct {
	SignalID int64 `json:"signal_id"`
}

type candidate struct {
	StoryID int64
	Text    string
	Sim     float64
}

// ProcessSignal filters a source post and attaches it to a story.
func (p *Pipeline) ProcessSignal(ctx context.Context, job queue.Job) error {
	var in signalPayload
	if err := json.Unmarshal(job.Payload, &in); err != nil {
		return &queue.Permanent{Err: err}
	}
	var (
		text, url, hash, status string
		mediaRaw, metaRaw       []byte
		active                  bool
		sourceID                int64
	)
	err := p.Pool.QueryRow(ctx, `
		SELECT s.text, s.url, s.content_hash, s.status, s.media, s.meta, src.active, src.id
		FROM signals s JOIN sources src ON src.id = s.source_id WHERE s.id=$1`, in.SignalID).
		Scan(&text, &url, &hash, &status, &mediaRaw, &metaRaw, &active, &sourceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if status != "new" {
		return nil // already processed (idempotent)
	}
	var media []MediaItem
	_ = json.Unmarshal(mediaRaw, &media)
	var meta SignalMeta
	_ = json.Unmarshal(metaRaw, &meta)

	if reason := prefilter(text, meta, active); reason != "" {
		_, err := p.Pool.Exec(ctx, `UPDATE signals SET status='filtered', filter_reason=$2 WHERE id=$1`, in.SignalID, reason)
		return err
	}

	// Exact repost of a text we already have.
	var dupStory int64
	err = p.Pool.QueryRow(ctx, `SELECT story_id FROM signals WHERE content_hash=$1 AND story_id IS NOT NULL AND id<>$2 AND received_at > now()-$3::interval ORDER BY id DESC LIMIT 1`,
		hash, in.SignalID, p.Cfg.DedupWindow.String()).Scan(&dupStory)
	if err == nil {
		return p.attach(ctx, in.SignalID, dupStory, media)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}

	fp := policy.Fingerprint(text)
	var emb []float32
	if p.LLM.EmbeddingsConfigured() {
		emb, err = p.LLM.Embed(ctx, text)
		if err != nil {
			if errors.Is(err, llm.ErrBudgetExceeded) {
				return p.budgetAware(ctx, err)
			}
			p.Log.Warn("embedding failed, using lexical dedup", "signal", in.SignalID, "err", err)
			emb = nil
		}
		if emb != nil && len(emb) != p.Cfg.EmbeddingDims {
			p.Log.Warn("embedding has unexpected size, ignoring", "got", len(emb), "want", p.Cfg.EmbeddingDims)
			emb = nil
		}
	}

	storyID, err := p.findDuplicate(ctx, text, fp, emb)
	if err != nil {
		return p.budgetAware(ctx, err)
	}
	if storyID > 0 {
		return p.attach(ctx, in.SignalID, storyID, media)
	}
	return p.createStory(ctx, in.SignalID, text, fp, emb, media)
}

// prefilter returns a reason to drop the post without spending model calls.
func prefilter(text string, meta SignalMeta, sourceActive bool) string {
	trimmed := strings.TrimSpace(text)
	switch {
	case !sourceActive:
		return "source inactive"
	case len([]rune(trimmed)) < 25:
		return "too little text"
	}
	if ad := policy.DetectAd(text, meta.HasURLButtons); ad.IsAd() {
		return "ad: " + strings.Join(ad.Reasons, ", ")
	}
	if policy.LooksLikeWar(text) {
		return "war topic"
	}
	return ""
}

func (p *Pipeline) findDuplicate(ctx context.Context, text, fp string, emb []float32) (int64, error) {
	var cands []candidate
	window := p.Cfg.DedupWindow.String()
	if emb != nil {
		rows, err := p.Pool.Query(ctx, `
			SELECT id, title || '. ' || summary, 1 - (embedding <=> $1) AS sim
			FROM stories
			WHERE embedding IS NOT NULL AND first_seen_at > now()-$2::interval
			ORDER BY embedding <=> $1 LIMIT 5`, pgvector.NewVector(emb), window)
		if err != nil {
			return 0, err
		}
		for rows.Next() {
			var c candidate
			if err := rows.Scan(&c.StoryID, &c.Text, &c.Sim); err != nil {
				rows.Close()
				return 0, err
			}
			cands = append(cands, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		if len(cands) > 0 && cands[0].Sim >= p.Cfg.DedupHigh {
			return cands[0].StoryID, nil
		}
		filtered := cands[:0]
		for _, c := range cands {
			if c.Sim >= p.Cfg.DedupLow {
				filtered = append(filtered, c)
			}
		}
		cands = filtered
	} else {
		rows, err := p.Pool.Query(ctx, `SELECT id, title || '. ' || summary, fingerprint FROM stories WHERE first_seen_at > now()-$1::interval ORDER BY id DESC LIMIT 500`, window)
		if err != nil {
			return 0, err
		}
		for rows.Next() {
			var c candidate
			var sfp string
			if err := rows.Scan(&c.StoryID, &c.Text, &sfp); err != nil {
				rows.Close()
				return 0, err
			}
			c.Sim = policy.Similarity(fp, sfp)
			if c.Sim >= 0.2 {
				cands = append(cands, c)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		sort.Slice(cands, func(i, j int) bool { return cands[i].Sim > cands[j].Sim })
		if len(cands) > 5 {
			cands = cands[:5]
		}
		if len(cands) > 0 && cands[0].Sim >= p.Cfg.LexicalDedupHigh {
			return cands[0].StoryID, nil
		}
	}
	if len(cands) == 0 || !p.LLM.Configured(llm.PurposeClassify) {
		return 0, nil
	}
	texts := make([]string, len(cands))
	for i, c := range cands {
		texts[i] = c.Text
	}
	res, err := p.LLM.ChatJSON(ctx, llm.ChatRequest{
		Purpose:     llm.PurposeClassify,
		System:      editorial.DuplicateSystemPrompt,
		Messages:    []llm.Message{{Role: "user", Text: editorial.DuplicateUserPrompt(text, texts)}},
		Temperature: 0.1,
		MaxTokens:   300,
	})
	if err != nil {
		if errors.Is(err, llm.ErrBudgetExceeded) {
			return 0, err
		}
		p.Log.Warn("duplicate check failed, treating as new story", "err", err)
		return 0, nil
	}
	var out struct {
		Same  bool    `json:"same_event"`
		Index float64 `json:"match_index"`
	}
	if err := json.Unmarshal([]byte(res.Content), &out); err != nil || !out.Same {
		return 0, nil
	}
	idx := int(out.Index) - 1
	if idx < 0 || idx >= len(cands) {
		idx = 0
	}
	return cands[idx].StoryID, nil
}

func (p *Pipeline) attach(ctx context.Context, signalID, storyID int64, media []MediaItem) error {
	return pgx.BeginFunc(ctx, p.Pool, func(tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(ctx, `UPDATE stories SET source_count=source_count+1, updated_at=now() WHERE id=$1 RETURNING status`, storyID).Scan(&status); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE signals SET status='attached', story_id=$2 WHERE id=$1`, signalID, storyID); err != nil {
			return err
		}
		// Extra media is only useful while the story is still being collected.
		if status == "collecting" {
			return insertMedia(ctx, tx, storyID, signalID, media)
		}
		return nil
	})
}

func (p *Pipeline) createStory(ctx context.Context, signalID int64, text, fp string, emb []float32, media []MediaItem) error {
	title := firstLine(text, 200)
	summary := truncateRunes(text, 600)
	return pgx.BeginFunc(ctx, p.Pool, func(tx pgx.Tx) error {
		var vec any
		if emb != nil {
			vec = pgvector.NewVector(emb)
		}
		var storyID int64
		if err := tx.QueryRow(ctx, `INSERT INTO stories (title, summary, fingerprint, embedding) VALUES ($1,$2,$3,$4) RETURNING id`,
			title, summary, fp, vec).Scan(&storyID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE signals SET status='story', story_id=$2 WHERE id=$1`, signalID, storyID); err != nil {
			return err
		}
		if err := insertMedia(ctx, tx, storyID, signalID, media); err != nil {
			return err
		}
		_, err := queue.Enqueue(ctx, tx, KindAnalyzeStory, storyPayload{StoryID: storyID}, queue.Options{
			DedupKey: fmt.Sprintf("analyze:%d", storyID),
			RunAt:    p.now().Add(p.Cfg.CollectWindow),
		})
		return err
	})
}

func insertMedia(ctx context.Context, tx pgx.Tx, storyID, signalID int64, media []MediaItem) error {
	for i, m := range media {
		switch m.Kind {
		case "photo", "video", "animation":
		default:
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO story_media (story_id, signal_id, kind, path, size_bytes, sort_order, file_unique_id, source_url) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			storyID, signalID, m.Kind, m.Path, m.SizeBytes, i, m.FileUniqueID, m.URL); err != nil {
			return err
		}
	}
	return nil
}

func firstLine(s string, n int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i > 0 {
		s = s[:i]
	}
	return truncateRunes(s, n)
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
