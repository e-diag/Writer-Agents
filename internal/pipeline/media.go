package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/queue"
)

// Media check statuses.
const (
	MediaClean       = "clean"
	MediaGenerated   = "generated"
	MediaUnchecked   = "unchecked"
	MediaWatermarked = "watermarked"
	MediaRejected    = "rejected"
	MediaMissing     = "missing"
)

const maxVisionBytes = 8 << 20

type watermarkResult struct {
	HasWatermark  bool   `json:"has_watermark"`
	WatermarkText string `json:"watermark_text"`
	IsAdBanner    bool   `json:"is_ad_banner"`
	Description   string `json:"description"`
}

// PrepareMedia checks photos for watermarks and replaces watermarked photos
// with generated illustrations when image generation is enabled. Videos and
// animations are reused as they are.
func (p *Pipeline) PrepareMedia(ctx context.Context, job queue.Job) error {
	var in storyPayload
	if err := json.Unmarshal(job.Payload, &in); err != nil {
		return &queue.Permanent{Err: err}
	}
	sa, err := p.loadAnalysis(ctx, in.StoryID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	rows, err := p.Pool.Query(ctx, `SELECT id, kind, path FROM story_media WHERE story_id=$1 AND check_status='pending' ORDER BY sort_order, id`, in.StoryID)
	if err != nil {
		return err
	}
	type item struct {
		id         int64
		kind, path string
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.kind, &it.path); err != nil {
			rows.Close()
			return err
		}
		items = append(items, it)
	}
	rows.Close()

	generated := 0
	for _, it := range items {
		status, note := p.checkMedia(ctx, it.kind, it.path)
		if status == "" {
			return p.budgetAware(ctx, llm.ErrBudgetExceeded)
		}
		if _, err := p.Pool.Exec(ctx, `UPDATE story_media SET check_status=$2, check_note=$3 WHERE id=$1`, it.id, status, truncateRunes(note, 300)); err != nil {
			return err
		}
		if status == MediaWatermarked && generated == 0 {
			if path, ok := p.generateReplacement(ctx, in.StoryID, it.id, sa.Analysis.Headline, note); ok {
				generated++
				if _, err := p.Pool.Exec(ctx, `INSERT INTO story_media (story_id, kind, path, sort_order, check_status, check_note, replaces_id) VALUES ($1,'photo',$2,-1,$3,'generated replacement',$4)`,
					in.StoryID, path, MediaGenerated, it.id); err != nil {
					return err
				}
			}
		}
	}
	// No usable photo or video left (none in the source, or all watermarked,
	// rejected or missing): create our own illustration.
	usable, err := p.UsableMedia(ctx, in.StoryID)
	if err != nil {
		return err
	}
	if len(usable) == 0 && generated == 0 {
		desc := sa.Analysis.Summary
		if path, ok := p.generateReplacement(ctx, in.StoryID, 0, sa.Analysis.Headline, desc); ok {
			if _, err := p.Pool.Exec(ctx, "INSERT INTO story_media (story_id, kind, path, sort_order, check_status, check_note) VALUES ($1,'photo',$2,-1,$3,'generated illustration')",
				in.StoryID, path, MediaGenerated); err != nil {
				return err
			}
		}
	}
	return pgx.BeginFunc(ctx, p.Pool, func(tx pgx.Tx) error {
		return enqueueWrites(ctx, tx, in.StoryID, sa.Choices, p.now())
	})
}

// checkMedia returns the check status and a note (description of the image
// for watermarked photos). An empty status means the LLM budget is spent.
func (p *Pipeline) checkMedia(ctx context.Context, kind, path string) (string, string) {
	if !p.safePath(path) {
		return MediaRejected, "path outside media dir"
	}
	info, err := os.Stat(path)
	if err != nil {
		return MediaMissing, err.Error()
	}
	if kind != "photo" {
		return MediaClean, "video reused"
	}
	if !p.Cfg.WatermarkCheck || !p.LLM.Configured(llm.PurposeVision) {
		return MediaUnchecked, "watermark check disabled"
	}
	if info.Size() > maxVisionBytes {
		return MediaUnchecked, "too large for vision check"
	}
	img, err := os.ReadFile(path)
	if err != nil {
		return MediaMissing, err.Error()
	}
	res, err := p.LLM.ChatJSON(ctx, llm.ChatRequest{
		Purpose:   llm.PurposeVision,
		Messages:  []llm.Message{{Role: "user", Text: editorial.WatermarkPrompt, Images: [][]byte{img}}},
		MaxTokens: 300,
	})
	if err != nil {
		if errors.Is(err, llm.ErrBudgetExceeded) {
			return "", ""
		}
		p.Log.Warn("watermark check failed", "path", path, "err", err)
		return MediaUnchecked, "vision error"
	}
	var wr watermarkResult
	if err := json.Unmarshal([]byte(res.Content), &wr); err != nil {
		return MediaUnchecked, "bad vision answer"
	}
	switch {
	case wr.IsAdBanner:
		return MediaRejected, "ad banner"
	case wr.HasWatermark:
		return MediaWatermarked, wr.Description
	}
	return MediaClean, ""
}

func (p *Pipeline) generateReplacement(ctx context.Context, storyID, mediaID int64, headline, description string) (string, bool) {
	if !p.Cfg.ImageEnabled || !p.LLM.ImagesConfigured() {
		return "", false
	}
	img, err := p.LLM.GenerateImage(ctx, editorial.ImagePrompt(headline, description))
	if err != nil {
		p.Log.Warn("image generation failed, posting without photo", "story", storyID, "err", err)
		return "", false
	}
	dir := filepath.Join(p.Cfg.MediaDir, "generated")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		p.Log.Error("create generated dir", "err", err)
		return "", false
	}
	ext := ".png"
	if strings.Contains(http.DetectContentType(img), "jpeg") {
		ext = ".jpg"
	}
	path := filepath.Join(dir, fmt.Sprintf("story%d_media%d%s", storyID, mediaID, ext))
	if err := os.WriteFile(path, img, 0o644); err != nil {
		p.Log.Error("write generated image", "err", err)
		return "", false
	}
	return path, true
}

// safePath makes sure the collector cannot point us at arbitrary files.
func (p *Pipeline) safePath(path string) bool {
	return IsInside(p.Cfg.MediaDir, path)
}

// IsInside reports whether path is inside dir after cleaning.
func IsInside(dir, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}

// UsableMedia returns the media a post may use, best first.
func (p *Pipeline) UsableMedia(ctx context.Context, storyID int64) ([]MediaItem, error) {
	statuses := []string{MediaClean, MediaGenerated}
	if p.Cfg.UncheckedPhotoKeep {
		statuses = append(statuses, MediaUnchecked)
	}
	rows, err := p.Pool.Query(ctx, `SELECT kind, path, size_bytes, file_unique_id, source_url FROM story_media WHERE story_id=$1 AND check_status = ANY($2) ORDER BY sort_order, id LIMIT 10`, storyID, statuses)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MediaItem
	for rows.Next() {
		var m MediaItem
		if err := rows.Scan(&m.Kind, &m.Path, &m.SizeBytes, &m.FileUniqueID, &m.URL); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return NormalizeMedia(out), rows.Err()
}

// NormalizeMedia makes a set Telegram can send: duplicates are dropped, an
// animation goes alone, albums contain only photos and videos.
func NormalizeMedia(in []MediaItem) []MediaItem {
	in = DedupMedia(in)
	if len(in) == 0 {
		return nil
	}
	for _, m := range in {
		if m.Kind == "animation" {
			return []MediaItem{m}
		}
	}
	if len(in) > 10 {
		in = in[:10]
	}
	return in
}

// DedupMedia drops repeated photos and videos before an album is sent.
// Two items are the same when they share a Telegram file_unique_id, otherwise
// a sha256 of the downloaded bytes, otherwise a normalized URL.
func DedupMedia(in []MediaItem) []MediaItem {
	if len(in) < 2 {
		return in
	}
	seen := map[string]bool{}
	var out []MediaItem
	for _, m := range in {
		keys := mediaKeys(m)
		dup := false
		for _, k := range keys {
			if seen[k] {
				dup = true
				break
			}
		}
		for _, k := range keys {
			seen[k] = true
		}
		if dup {
			continue
		}
		out = append(out, m)
	}
	return out
}

func mediaKeys(m MediaItem) []string {
	var keys []string
	if id := strings.TrimSpace(m.FileUniqueID); id != "" {
		keys = append(keys, "id:"+id)
	}
	if sum, ok := fileSHA256(m.Path); ok {
		keys = append(keys, "sha:"+sum)
	}
	if u := normalizeMediaURL(m.URL); u != "" {
		keys = append(keys, "url:"+u)
	}
	return keys
}

func fileSHA256(path string) (string, bool) {
	if path == "" {
		return "", false
	}
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return "", false
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), true
}

func normalizeMediaURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return strings.TrimRight(raw, "/")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/")
}
