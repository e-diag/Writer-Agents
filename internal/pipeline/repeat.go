package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pgvector/pgvector-go"

	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/policy"
)

// Repeat check: before a draft is scheduled, the story's event (headline,
// summary, key facts) is compared by meaning with every story that already
// has a live post (published or queued) in any channel during RepeatWindow.
//
//   - cosine >= RepeatHigh: same event without a model call;
//   - RepeatLow <= cosine < RepeatHigh: a cheap model decides (cached per pair);
//   - below RepeatLow: different events.
//
// For a same-event match the channel decides the outcome: a live post of the
// event in this channel means the draft is a repeat (dropped) unless the model
// found a genuinely new fact, then it goes out as an explicit update. A post
// of the event only in other channels is allowed (one event may run in two
// channels in different words) as long as the event stays within
// MaxChannelsPerStory channels.

// MaxUpdatesPerEvent is how many "Обновление" posts one event may get in one
// channel within the repeat window. Weekly review 2026-12-13: story 143 went
// out as a second update of the Khosla forecast (t.me/ediagAI/799) 80 minutes
// after the first update (t.me/ediagAI/797) with the same new fact, because
// the new fact was judged only against the original post.
const MaxUpdatesPerEvent = 1

// Verdicts of a repeat check.
const (
	VerdictNew     = "new"
	VerdictRepeat  = "repeat"
	VerdictUpdate  = "update"
	VerdictCrossOK = "cross_ok"
)

// livePostStatuses are posts that went out or will go out. Deleted posts
// count too: the owner removed it, the event must not come back by itself.
var livePostStatuses = []string{"published", "scheduled", "sending", "dry_run", "unknown", "deleted"}

// Querier is satisfied by a pool and a transaction.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// EventPost is a live post of a known event.
type EventPost struct {
	ID      int64
	Channel string
	Status  string
	Text    string
}

// EventMatch is a known story close to the candidate.
type EventMatch struct {
	StoryID int64
	Summary string
	Sim     float64
	Posts   []EventPost
	Pair    PairVerdict
}

// PairVerdict says whether two stories describe one event.
type PairVerdict struct {
	Same    bool
	NewFact string
	Reason  string
	Method  string // cosine, llm, cache, lexical
}

// RepeatDecision is the outcome of a check for one (story, channel).
type RepeatDecision struct {
	Verdict  string
	Reason   string
	NewFact  string
	Best     *EventMatch // closest same-event match, or closest candidate
	SamePost *EventPost  // live post of the event in this channel
	Others   []EventPost // live posts of the event in other channels
}

// DecideRepeat applies the channel rules to the same-event matches. It is
// pure so the rules are easy to test.
func DecideRepeat(channel string, ownChannels []string, matches []EventMatch, maxChannels int) RepeatDecision {
	var same []EventMatch
	for _, m := range matches {
		if m.Pair.Same {
			same = append(same, m)
		}
	}
	if len(same) == 0 {
		d := RepeatDecision{Verdict: VerdictNew}
		if len(matches) > 0 {
			best := matches[0]
			d.Best = &best
			d.Reason = "closest story is a different event"
		}
		return d
	}
	sort.SliceStable(same, func(i, j int) bool { return same[i].Sim > same[j].Sim })
	d := RepeatDecision{Best: &same[0]}
	channels := map[string]bool{channel: true}
	for _, c := range ownChannels {
		channels[c] = true
	}
	var updateFact string
	inChannel := map[int64]bool{}
	for i := range same {
		for _, p := range same[i].Posts {
			channels[p.Channel] = true
			if p.Channel == channel {
				inChannel[p.ID] = true
				if d.SamePost == nil {
					pp := p
					d.SamePost = &pp
					d.Best = &same[i]
					updateFact = same[i].Pair.NewFact
				}
				continue
			}
			d.Others = append(d.Others, p)
		}
	}
	switch {
	case d.SamePost != nil && len(inChannel) > MaxUpdatesPerEvent:
		// The channel already carries the event and an update (or two
		// versions of it): one more "Обновление" is noise for the reader.
		d.Verdict = VerdictRepeat
		d.Reason = fmt.Sprintf("event already has %d posts in this channel (original and update), latest match post #%d (story %d)", len(inChannel), d.SamePost.ID, d.Best.StoryID)
	case d.SamePost != nil && strings.TrimSpace(updateFact) != "":
		d.Verdict = VerdictUpdate
		d.NewFact = strings.TrimSpace(updateFact)
		d.Reason = fmt.Sprintf("update of post #%d (story %d): %s", d.SamePost.ID, d.Best.StoryID, d.NewFact)
	case d.SamePost != nil:
		d.Verdict = VerdictRepeat
		d.Reason = fmt.Sprintf("repeat of post #%d (%s, story %d), cosine %.2f via %s", d.SamePost.ID, d.SamePost.Status, d.Best.StoryID, d.Best.Sim, d.Best.Pair.Method)
	case maxChannels > 0 && len(channels) > maxChannels:
		d.Verdict = VerdictRepeat
		d.Reason = fmt.Sprintf("event of story %d already runs in %d channels", d.Best.StoryID, len(channels)-1)
	default:
		d.Verdict = VerdictCrossOK
		d.Reason = fmt.Sprintf("same event as story %d, which is only in other channels", d.Best.StoryID)
	}
	return d
}

// CheckRepeat runs the repeat check of a story's draft for one channel.
// stage only labels the log line ("pre" before writing, "final" right before
// scheduling). The caller stores the outcome with RecordRepeatCheck.
func (p *Pipeline) CheckRepeat(ctx context.Context, q Querier, storyID int64, channel string, a editorial.Analysis, stage string) (RepeatDecision, error) {
	if !p.Cfg.RepeatCheck {
		return RepeatDecision{Verdict: VerdictNew, Reason: "check disabled"}, nil
	}
	summary, vec, err := p.eventVector(ctx, q, storyID, a)
	if err != nil {
		return RepeatDecision{}, err
	}
	if err := p.backfillEvents(ctx, q, 10); err != nil {
		return RepeatDecision{}, err
	}
	matches, err := p.eventCandidates(ctx, q, storyID, summary, vec)
	if err != nil {
		return RepeatDecision{}, err
	}
	for i := range matches {
		pv, err := p.pairVerdict(ctx, q, storyID, summary, matches[i], vec != nil)
		if err != nil {
			return RepeatDecision{}, err
		}
		matches[i].Pair = pv
	}
	own, err := p.ownLiveChannels(ctx, q, storyID, channel)
	if err != nil {
		return RepeatDecision{}, err
	}
	d := DecideRepeat(channel, own, matches, p.Cfg.MaxChannelsPerStory)
	if d.Verdict != VerdictNew && d.Best != nil {
		if _, err := q.Exec(ctx, `UPDATE stories SET duplicate_of=$2 WHERE id=$1 AND duplicate_of IS NULL AND id<>$2`, storyID, d.Best.StoryID); err != nil {
			return d, err
		}
	}
	attrs := []any{"story", storyID, "channel", channel, "stage", stage, "verdict", d.Verdict, "candidates", len(matches)}
	if d.Best != nil {
		attrs = append(attrs, "match_story", d.Best.StoryID, "cosine", math.Round(d.Best.Sim*1000)/1000, "method", d.Best.Pair.Method)
	}
	if d.Reason != "" {
		attrs = append(attrs, "reason", d.Reason)
	}
	p.Log.Info("repeat check", attrs...)
	return d, nil
}

// RecordRepeatCheck stores the outcome of a check in repeat_checks.
func RecordRepeatCheck(ctx context.Context, q Querier, storyID int64, channel, stage string, d RepeatDecision) error {
	var matchStory, matchPost any
	var matchChannel, method string
	var sim float64
	if d.Best != nil {
		matchStory, sim, method = d.Best.StoryID, d.Best.Sim, d.Best.Pair.Method
		if d.SamePost != nil {
			matchPost, matchChannel = d.SamePost.ID, d.SamePost.Channel
		} else if len(d.Best.Posts) > 0 {
			matchPost, matchChannel = d.Best.Posts[0].ID, d.Best.Posts[0].Channel
		}
	}
	_, err := q.Exec(ctx, `
		INSERT INTO repeat_checks (story_id, channel_id, stage, match_story_id, match_post_id, match_channel_id, cosine, method, verdict, reason, new_fact)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		storyID, channel, stage, matchStory, matchPost, matchChannel, sim, method, d.Verdict, truncateRunes(d.Reason, 500), d.NewFact)
	return err
}

// eventVector returns the event summary of a story and its embedding,
// computing and storing them on first use. vec is nil without embeddings.
func (p *Pipeline) eventVector(ctx context.Context, q Querier, storyID int64, a editorial.Analysis) (string, []float32, error) {
	var summary string
	var vec *pgvector.Vector
	err := q.QueryRow(ctx, `SELECT event_summary, event_embedding FROM stories WHERE id=$1`, storyID).Scan(&summary, &vec)
	if err != nil {
		return "", nil, err
	}
	if summary != "" && (vec != nil || !p.LLM.EmbeddingsConfigured()) {
		if vec != nil {
			return summary, vec.Slice(), nil
		}
		return summary, nil, nil
	}
	summary = editorial.EventSummary(a)
	if summary == "" {
		var title string
		_ = q.QueryRow(ctx, `SELECT title || '. ' || summary FROM stories WHERE id=$1`, storyID).Scan(&title)
		summary = editorial.NormalizeEventText(title)
	}
	emb := p.embedEvent(ctx, storyID, summary)
	if emb == nil && errors.Is(ctx.Err(), context.Canceled) {
		return "", nil, ctx.Err()
	}
	var v any
	if emb != nil {
		v = pgvector.NewVector(emb)
	}
	if _, err := q.Exec(ctx, `UPDATE stories SET event_summary=$2, event_embedding=COALESCE($3, event_embedding) WHERE id=$1`, storyID, summary, v); err != nil {
		return "", nil, err
	}
	return summary, emb, nil
}

// embedEvent returns nil when embeddings are off or failed; the check then
// falls back to lexical similarity. A spent budget is not an error here: the
// check must never stop publishing of drafts that were already paid for.
func (p *Pipeline) embedEvent(ctx context.Context, storyID int64, summary string) []float32 {
	if !p.LLM.EmbeddingsConfigured() || summary == "" {
		return nil
	}
	emb, err := p.LLM.Embed(ctx, summary)
	if err != nil {
		p.Log.Warn("event embedding failed, repeat check uses lexical similarity", "story", storyID, "err", err)
		return nil
	}
	if len(emb) != p.Cfg.EmbeddingDims {
		p.Log.Warn("event embedding has unexpected size, ignoring", "got", len(emb), "want", p.Cfg.EmbeddingDims)
		return nil
	}
	return emb
}

// backfillEvents fills event vectors of stories with live posts that were
// created before the repeat check existed (or when embeddings failed).
func (p *Pipeline) backfillEvents(ctx context.Context, q Querier, limit int) error {
	rows, err := q.Query(ctx, `
		SELECT DISTINCT st.id, st.analysis
		FROM stories st JOIN posts po ON po.story_id=st.id
		WHERE (st.event_summary='' OR (st.event_embedding IS NULL AND $3))
		  AND po.status = ANY($1) AND COALESCE(po.published_at, po.created_at) > now()-$2::interval
		LIMIT $4`, livePostStatuses, p.Cfg.RepeatWindow.String(), p.LLM.EmbeddingsConfigured(), limit)
	if err != nil {
		return err
	}
	type item struct {
		id int64
		a  editorial.Analysis
	}
	var items []item
	for rows.Next() {
		var it item
		var raw []byte
		if err := rows.Scan(&it.id, &raw); err != nil {
			rows.Close()
			return err
		}
		var sa StoryAnalysis
		_ = json.Unmarshal(raw, &sa)
		it.a = sa.Analysis
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, it := range items {
		if _, _, err := p.eventVector(ctx, q, it.id, it.a); err != nil {
			return err
		}
	}
	return nil
}

// eventCandidates returns the closest stories with live posts, best first,
// limited to those at or above the gray-zone threshold.
func (p *Pipeline) eventCandidates(ctx context.Context, q Querier, storyID int64, summary string, vec []float32) ([]EventMatch, error) {
	window := p.Cfg.RepeatWindow.String()
	var (
		rows pgx.Rows
		err  error
	)
	if vec != nil {
		rows, err = q.Query(ctx, `
			SELECT st.id, st.event_summary, 1 - (st.event_embedding <=> $1) AS sim, po.id, po.channel_id, po.status, po.text
			FROM stories st JOIN posts po ON po.story_id=st.id
			WHERE st.id<>$2 AND st.event_embedding IS NOT NULL
			  AND po.status = ANY($3) AND COALESCE(po.published_at, po.created_at) > now()-$4::interval
			ORDER BY sim DESC, po.id LIMIT 60`, pgvector.NewVector(vec), storyID, livePostStatuses, window)
	} else {
		rows, err = q.Query(ctx, `
			SELECT st.id, st.event_summary, 0::float8, po.id, po.channel_id, po.status, po.text
			FROM stories st JOIN posts po ON po.story_id=st.id
			WHERE st.id<>$1 AND st.event_summary<>''
			  AND po.status = ANY($2) AND COALESCE(po.published_at, po.created_at) > now()-$3::interval
			ORDER BY po.id DESC LIMIT 600`, storyID, livePostStatuses, window)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := map[int64]*EventMatch{}
	var order []int64
	fp := policy.Fingerprint(summary)
	for rows.Next() {
		var m EventMatch
		var po EventPost
		if err := rows.Scan(&m.StoryID, &m.Summary, &m.Sim, &po.ID, &po.Channel, &po.Status, &po.Text); err != nil {
			return nil, err
		}
		if vec == nil {
			m.Sim = policy.Similarity(fp, policy.Fingerprint(m.Summary))
		}
		if e, ok := byID[m.StoryID]; ok {
			e.Posts = append(e.Posts, po)
			continue
		}
		m.Posts = []EventPost{po}
		byID[m.StoryID] = &m
		order = append(order, m.StoryID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	low := p.Cfg.RepeatLow
	if vec == nil {
		low = lexicalRepeatLow
	}
	var out []EventMatch
	for _, id := range order {
		if m := byID[id]; m.Sim >= low {
			out = append(out, *m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sim > out[j].Sim })
	if len(out) > maxRepeatCandidates {
		out = out[:maxRepeatCandidates]
	}
	return out, nil
}

const (
	maxRepeatCandidates = 3
	// Lexical fallback thresholds (shingle overlap of event summaries).
	lexicalRepeatLow  = 0.25
	lexicalRepeatHigh = 0.55
)

// pairVerdict decides whether the candidate story and a match are one event.
func (p *Pipeline) pairVerdict(ctx context.Context, q Querier, storyID int64, summary string, m EventMatch, semantic bool) (PairVerdict, error) {
	high := p.Cfg.RepeatHigh
	if !semantic {
		high = lexicalRepeatHigh
	}
	if m.Sim >= high {
		method := "cosine"
		if !semantic {
			method = "lexical"
		}
		pv := PairVerdict{Same: true, Method: method, Reason: fmt.Sprintf("similarity %.2f >= %.2f", m.Sim, high)}
		// Near-identical events are repeats without a model call. A real
		// update (new numbers, confirmation) usually lands in the gray zone.
		return pv, nil
	}
	var pv PairVerdict
	err := q.QueryRow(ctx, `SELECT same_event, new_fact, reason FROM event_pairs WHERE story_id=$1 AND match_story_id=$2`, storyID, m.StoryID).Scan(&pv.Same, &pv.NewFact, &pv.Reason)
	if err == nil {
		pv.Method = "cache"
		return pv, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return pv, err
	}
	if !p.LLM.Configured(llm.PurposeClassify) {
		return PairVerdict{Method: "none", Reason: "no model for the gray zone"}, nil
	}
	postText := ""
	if len(m.Posts) > 0 {
		postText = policy.PlainText(m.Posts[0].Text)
	}
	res, err := p.LLM.ChatJSON(ctx, llm.ChatRequest{
		Purpose:     llm.PurposeClassify,
		System:      editorial.RepeatSystemPrompt,
		Messages:    []llm.Message{{Role: "user", Text: editorial.RepeatUserPrompt(summary, m.Summary, postText)}},
		Temperature: 0.1,
		MaxTokens:   300,
	})
	if err != nil {
		if errors.Is(err, llm.ErrBudgetExceeded) {
			// Out of budget: fall back to the cosine score alone.
			return PairVerdict{Same: m.Sim >= (p.Cfg.RepeatLow+p.Cfg.RepeatHigh)/2, Method: "budget-fallback"}, nil
		}
		p.Log.Warn("repeat check model failed, treating pair as different", "story", storyID, "match", m.StoryID, "err", err)
		return PairVerdict{Method: "llm-error"}, nil
	}
	var out struct {
		Same    bool   `json:"same_event"`
		NewFact string `json:"new_fact"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
		p.Log.Warn("repeat check model answered without JSON", "story", storyID, "match", m.StoryID)
		return PairVerdict{Method: "llm-error"}, nil
	}
	pv = PairVerdict{Same: out.Same, NewFact: strings.TrimSpace(out.NewFact), Reason: out.Reason, Method: "llm"}
	if !pv.Same {
		pv.NewFact = ""
	}
	_, err = q.Exec(ctx, `
		INSERT INTO event_pairs (story_id, match_story_id, cosine, method, same_event, new_fact, reason)
		VALUES ($1,$2,$3,'llm',$4,$5,$6) ON CONFLICT (story_id, match_story_id) DO NOTHING`,
		storyID, m.StoryID, m.Sim, pv.Same, truncateRunes(pv.NewFact, 500), truncateRunes(pv.Reason, 300))
	return pv, err
}

// ownLiveChannels are other channels where this story already has a live post.
func (p *Pipeline) ownLiveChannels(ctx context.Context, q Querier, storyID int64, channel string) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT channel_id FROM posts WHERE story_id=$1 AND channel_id<>$2 AND status = ANY($3)`, storyID, channel, livePostStatuses)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// EnsureUpdatePrefix makes an update post start with "Обновление:".
func EnsureUpdatePrefix(text string) string {
	plain := strings.TrimSpace(policy.PlainText(text))
	if strings.HasPrefix(strings.ToLower(plain), strings.ToLower(editorial.UpdatePrefix)) {
		return text
	}
	// Keep a leading emoji in front, as the channels usually start with one.
	trimmed := strings.TrimSpace(text)
	return editorial.UpdatePrefix + " " + trimmed
}
