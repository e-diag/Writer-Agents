package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/policy"
	"github.com/timofey/newsroom/internal/queue"
)

// CaptionLimit is Telegram's caption limit for media posts.
const CaptionLimit = 1024

const writeAttempts = 3

// WritePost writes the channel version of a story and schedules it.
func (p *Pipeline) WritePost(ctx context.Context, job queue.Job) error {
	var in writePayload
	if err := json.Unmarshal(job.Payload, &in); err != nil {
		return &queue.Permanent{Err: err}
	}
	prof, ok := p.profile(in.ChannelID)
	if !ok || prof.Disabled {
		return nil
	}
	var exists bool
	if err := p.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM posts WHERE story_id=$1 AND channel_id=$2)`, in.StoryID, in.ChannelID).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	sa, err := p.loadAnalysis(ctx, in.StoryID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// The daily cap is already spent. Urgent posts that bypass it are written
	// as before. Everyone else is dropped before the writer (and the repeat
	// check) so the model is not called.
	if _, bypass := editorial.Plan(prof, p.now(), sa.Analysis.Importance, sa.Urgent); !bypass {
		capped, err := p.atDailyCap(ctx, prof)
		if err != nil {
			return err
		}
		if capped {
			p.Log.Info("skipping draft: channel reached its daily cap", "story", in.StoryID, "channel", in.ChannelID, "cap", prof.MaxPostsPerDay)
			return nil
		}
	}
	sources, err := p.storySources(ctx, in.StoryID, 4)
	if err != nil {
		return err
	}
	media, err := p.UsableMedia(ctx, in.StoryID)
	if err != nil {
		return err
	}
	recent, err := p.textsQuery(ctx, `SELECT text FROM posts WHERE channel_id=$1 AND status IN ('published','scheduled','dry_run') ORDER BY created_at DESC LIMIT 12`, in.ChannelID)
	if err != nil {
		return err
	}
	hints := p.styleHints(ctx, in.ChannelID)

	// Repeat check before paying for the text: the same event may already be
	// published or queued under another story (another source, other words).
	pre, err := p.CheckRepeat(ctx, p.Pool, in.StoryID, in.ChannelID, sa.Analysis, "pre")
	if err != nil {
		return p.budgetAware(ctx, err)
	}
	if pre.Verdict == VerdictRepeat {
		p.Log.Info("dropping draft: event already published or queued", "story", in.StoryID, "channel", in.ChannelID, "reason", pre.Reason)
		return RecordRepeatCheck(ctx, p.Pool, in.StoryID, in.ChannelID, "pre", pre)
	}

	limit := prof.MaxChars
	if len(media) > 0 && limit > CaptionLimit {
		limit = CaptionLimit
	}
	input := editorial.WriterInput{
		Analysis: sa.Analysis, Angle: in.Angle, Sources: sources, HasMedia: len(media) > 0,
		RecentPosts: recent, StyleHints: hints,
	}
	if pre.Verdict == VerdictUpdate {
		input.UpdateOf, input.NewFact = pre.SamePost.Text, pre.NewFact
	}
	var text string
	var violations []policy.Violation
	for attempt := 1; attempt <= writeAttempts; attempt++ {
		res, err := p.LLM.ChatJSON(ctx, llm.ChatRequest{
			Purpose:     llm.PurposeWrite,
			System:      editorial.WriterSystemPrompt(prof),
			Messages:    []llm.Message{{Role: "user", Text: editorial.WriterUserPrompt(input)}},
			Temperature: 0.7,
			MaxTokens:   1200,
		})
		if err != nil {
			return p.budgetAware(ctx, err)
		}
		var out struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
			input.Feedback = []string{"ответ должен быть JSON вида {\"text\": \"...\"}"}
			continue
		}
		text = p.Finish(prof, out.Text)
		violations = policy.CheckStyle(text, limit)
		if !policy.HasBlocking(violations) {
			break
		}
		input.Feedback = nil
		for _, v := range violations {
			input.Feedback = append(input.Feedback, v.Detail)
		}
	}
	if policy.HasBlocking(violations) {
		p.Log.Warn("publishing draft with style violations", "story", in.StoryID, "channel", in.ChannelID, "violations", violations)
	}
	text = p.lastResort(prof, text, violations, limit)
	if strings.TrimSpace(policy.PlainText(text)) == "" {
		return errors.New("writer produced no usable text")
	}

	now := p.now()
	notBefore, bypass := editorial.Plan(prof, now, sa.Analysis.Importance, sa.Urgent)
	start := notBefore
	if start.Before(now) {
		start = now
	}
	expires := start.Add(time.Duration(editorial.TTLFor(prof, sa.Analysis.Urgency)) * time.Hour)
	if media == nil {
		media = []MediaItem{}
	}
	mediaJSON, _ := json.Marshal(media)
	var updateOf any
	err = pgx.BeginFunc(ctx, p.Pool, func(tx pgx.Tx) error {
		// Final check under a lock: two stories of one event can be written
		// at the same time and neither would see the other before this point.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, repeatLockKey); err != nil {
			return err
		}
		final, err := p.CheckRepeat(ctx, tx, in.StoryID, in.ChannelID, sa.Analysis, "final")
		if err != nil {
			return err
		}
		if final.Verdict == VerdictUpdate && pre.Verdict != VerdictUpdate {
			// The event reached this channel while we were writing a full retelling.
			final.Verdict = VerdictRepeat
			final.Reason = "written as new, but meanwhile " + final.Reason
		}
		if err := RecordRepeatCheck(ctx, tx, in.StoryID, in.ChannelID, "final", final); err != nil {
			return err
		}
		if final.Verdict == VerdictRepeat {
			p.Log.Info("dropping draft: event already published or queued", "story", in.StoryID, "channel", in.ChannelID, "reason", final.Reason)
			return nil
		}
		if final.Verdict == VerdictUpdate && final.SamePost != nil {
			updateOf = final.SamePost.ID
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO posts (story_id, channel_id, text, media, status, importance, urgent, not_before, expires_at, update_of)
			VALUES ($1,$2,$3,$4,'scheduled',$5,$6,$7,$8,$9)
			ON CONFLICT (story_id, channel_id) DO NOTHING`,
			in.StoryID, in.ChannelID, text, mediaJSON, sa.Analysis.Importance, bypass, notBefore, expires, updateOf)
		return err
	})
	return p.budgetAware(ctx, err)
}

// keepWritable removes channels that already published MaxPostsPerDay posts
// since local midnight (Moscow for these profiles). Urgent posts that bypass
// the cap stay, so a breaking story is still routed. When nothing is left the
// caller drops the story and does not enqueue media or post.write.
func (p *Pipeline) keepWritable(ctx context.Context, storyID int64, choices []editorial.Choice, urgent bool, importance float64) ([]editorial.Choice, error) {
	if len(choices) == 0 {
		return choices, nil
	}
	kept := make([]editorial.Choice, 0, len(choices))
	for _, c := range choices {
		prof, ok := p.profile(c.ChannelID)
		if !ok || prof.Disabled {
			continue
		}
		if _, bypass := editorial.Plan(prof, p.now(), importance, urgent); bypass {
			kept = append(kept, c)
			continue
		}
		capped, err := p.atDailyCap(ctx, prof)
		if err != nil {
			return nil, err
		}
		if capped {
			p.Log.Info("skipping channel at daily cap", "story", storyID, "channel", c.ChannelID, "cap", prof.MaxPostsPerDay)
			continue
		}
		kept = append(kept, c)
	}
	return kept, nil
}

// atDailyCap reports whether the channel already published its daily limit.
// The count matches the publisher: published and dry-run posts since local midnight.
func (p *Pipeline) atDailyCap(ctx context.Context, prof editorial.Profile) (bool, error) {
	if prof.MaxPostsPerDay <= 0 {
		return false, nil
	}
	var n int
	err := p.Pool.QueryRow(ctx, `
		SELECT count(*) FROM posts
		WHERE channel_id = $1 AND status IN ('published', 'dry_run') AND published_at >= $2`,
		prof.ID, editorial.ClockFor(prof).DayStart(p.now())).Scan(&n)
	if err != nil {
		return false, err
	}
	return n >= prof.MaxPostsPerDay, nil
}

// repeatLockKey serializes the final repeat check and scheduling of drafts.
const repeatLockKey int64 = 0x7265706561 // "repea"

// Finish applies deterministic post-processing to a model draft.
func (p *Pipeline) Finish(prof editorial.Profile, draft string) string {
	own := make([]string, 0, len(p.Profiles))
	for _, pr := range p.Profiles {
		if u := pr.Username(); u != "" {
			own = append(own, u)
		}
	}
	t := policy.StripSourcePromotion(draft, own)
	t = policy.FixAmpersands(t)
	t = policy.Sanitize(t)
	t = policy.BoldFirstLine(t)
	return editorial.WithSignatureLink(t, prof)
}

// lastResort fixes what the model could not: overlong text is trimmed at a
// sentence boundary and broken HTML is replaced by escaped plain text.
func (p *Pipeline) lastResort(prof editorial.Profile, text string, vs []policy.Violation, limit int) string {
	if hasRule(vs, "html") {
		text = policy.EscapeHTML(policy.PlainText(text))
	}
	if hasRule(vs, "length") || len([]rune(policy.PlainText(text))) > limit {
		body := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(policy.PlainText(text)), prof.Signature))
		room := limit
		if prof.Signature != "" {
			room -= len([]rune(prof.Signature)) + 2
		}
		text = policy.TrimToLimit(policy.EscapeHTML(body), room)
	}
	text = policy.BoldFirstLine(text)
	return editorial.WithSignatureLink(text, prof)
}

func hasRule(vs []policy.Violation, rule string) bool {
	for _, v := range vs {
		if v.Rule == rule {
			return true
		}
	}
	return false
}

func (p *Pipeline) textsQuery(ctx context.Context, sql string, args ...any) ([]string, error) {
	rows, err := p.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// styleHints are written by the weekly insights job.
func (p *Pipeline) styleHints(ctx context.Context, channelID string) []string {
	var raw []byte
	if err := p.Pool.QueryRow(ctx, `SELECT value FROM kv WHERE key=$1`, "style_hints:"+channelID).Scan(&raw); err != nil {
		return nil
	}
	var hints []string
	_ = json.Unmarshal(raw, &hints)
	return hints
}
