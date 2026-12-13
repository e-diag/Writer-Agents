package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/timofey/newsroom/internal/editorial"
)

// AuditPost is one post seen by the retroactive repeat audit.
type AuditPost struct {
	ID        int64
	StoryID   int64
	Channel   string
	Status    string
	CreatedAt time.Time
	MsgIDs    []int64
}

// AuditPair is a pair of stories the audit compared.
type AuditPair struct {
	Earlier, Later int64
	Sim            float64
	Pair           PairVerdict
	SameChannel    []string
	EarlierPosts   []AuditPost
	LaterPosts     []AuditPost
}

// AuditRepeats compares every story with posts created during since against
// the stories posted before it and writes pairs with cosine >= minSim.
// Gray-zone pairs go to the model only when useLLM is set. Nothing in the
// channels or posts is changed; event vectors and pair verdicts are stored.
func (p *Pipeline) AuditRepeats(ctx context.Context, since time.Duration, minSim float64, useLLM bool, w io.Writer) ([]AuditPair, error) {
	rows, err := p.Pool.Query(ctx, `
		SELECT po.id, po.story_id, po.channel_id, po.status, po.created_at, po.telegram_message_ids, st.analysis
		FROM posts po JOIN stories st ON st.id=po.story_id
		WHERE po.created_at > now()-$1::interval
		ORDER BY po.created_at`, since.String())
	if err != nil {
		return nil, err
	}
	var posts []AuditPost
	analyses := map[int64]editorial.Analysis{}
	for rows.Next() {
		var ap AuditPost
		var raw []byte
		if err := rows.Scan(&ap.ID, &ap.StoryID, &ap.Channel, &ap.Status, &ap.CreatedAt, &ap.MsgIDs, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		var sa StoryAnalysis
		_ = json.Unmarshal(raw, &sa)
		analyses[ap.StoryID] = sa.Analysis
		posts = append(posts, ap)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	type ev struct {
		summary string
		vec     []float32
		first   time.Time
		posts   []AuditPost
	}
	events := map[int64]*ev{}
	var order []int64
	for _, ap := range posts {
		e, ok := events[ap.StoryID]
		if !ok {
			s, v, err := p.eventVector(ctx, p.Pool, ap.StoryID, analyses[ap.StoryID])
			if err != nil {
				return nil, err
			}
			e = &ev{summary: s, vec: v, first: ap.CreatedAt}
			events[ap.StoryID] = e
			order = append(order, ap.StoryID)
		}
		e.posts = append(e.posts, ap)
	}
	var pairs []AuditPair
	for i, a := range order {
		for _, b := range order[i+1:] {
			ea, eb := events[a], events[b]
			sim := Cosine(ea.vec, eb.vec)
			if sim < minSim {
				continue
			}
			pr := AuditPair{Earlier: a, Later: b, Sim: sim, EarlierPosts: ea.posts, LaterPosts: eb.posts}
			switch {
			case sim >= p.Cfg.RepeatHigh:
				pr.Pair = PairVerdict{Same: true, Method: "cosine"}
			case sim >= p.Cfg.RepeatLow && useLLM:
				m := EventMatch{StoryID: a, Summary: ea.summary, Sim: sim}
				for _, po := range ea.posts {
					var text string
					_ = p.Pool.QueryRow(ctx, `SELECT text FROM posts WHERE id=$1`, po.ID).Scan(&text)
					m.Posts = append(m.Posts, EventPost{ID: po.ID, Channel: po.Channel, Status: po.Status, Text: text})
				}
				pv, err := p.pairVerdict(ctx, p.Pool, b, eb.summary, m, true)
				if err != nil {
					return nil, err
				}
				pr.Pair = pv
			case sim >= p.Cfg.RepeatLow:
				pr.Pair = PairVerdict{Method: "gray (model not asked)"}
			default:
				pr.Pair = PairVerdict{Method: "below gray zone"}
			}
			chans := map[string]bool{}
			for _, x := range ea.posts {
				chans[x.Channel] = true
			}
			for _, y := range eb.posts {
				if chans[y.Channel] {
					pr.SameChannel = append(pr.SameChannel, y.Channel)
					chans[y.Channel] = false
				}
			}
			pairs = append(pairs, pr)
		}
	}
	sort.SliceStable(pairs, func(i, j int) bool { return pairs[i].Sim > pairs[j].Sim })
	for _, pr := range pairs {
		verdict := "different"
		if pr.Pair.Same {
			verdict = "SAME EVENT"
			if pr.Pair.NewFact != "" {
				verdict += " (new fact: " + pr.Pair.NewFact + ")"
			}
		}
		if _, err := fmt.Fprintf(w, "%.3f  story %d -> %d  [%s] same_channel=%s  %s\n", pr.Sim, pr.Earlier, pr.Later, pr.Pair.Method, strings.Join(pr.SameChannel, ","), verdict); err != nil {
			return nil, err
		}
		if pr.Pair.Reason != "" {
			if _, err := fmt.Fprintf(w, "       reason: %s\n", pr.Pair.Reason); err != nil {
				return nil, err
			}
		}
		if _, err := fmt.Fprintf(w, "       A: %s\n          %s\n", truncateRunes(events[pr.Earlier].summary, 140), p.describePosts(pr.EarlierPosts)); err != nil {
			return nil, err
		}
		if _, err := fmt.Fprintf(w, "       B: %s\n          %s\n", truncateRunes(events[pr.Later].summary, 140), p.describePosts(pr.LaterPosts)); err != nil {
			return nil, err
		}
	}
	return pairs, nil
}

func (p *Pipeline) describePosts(ps []AuditPost) string {
	var parts []string
	for _, po := range ps {
		link := ""
		if prof, ok := p.profile(po.Channel); ok && len(po.MsgIDs) > 0 {
			link = " " + prof.PostLink(po.MsgIDs[0])
		}
		parts = append(parts, fmt.Sprintf("post #%d %s %s%s", po.ID, po.Channel, po.Status, link))
	}
	return strings.Join(parts, "; ")
}

// Cosine similarity of two vectors; 0 when either is missing.
func Cosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
