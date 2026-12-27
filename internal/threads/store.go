package threads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/pipeline"
	"github.com/timofey/newsroom/internal/policy"
	"github.com/timofey/newsroom/internal/queue"
)

var errSkip = errors.New("threads: skip")

const shortenSystem = `Сожми новость в 1 или 2 очень короткие строки для Threads, примерно 80-140 символов.
Если исходник про смерть, гибель, некролог, убийство, самоубийство, похороны или трагедию, ответь только {"text":"SKIP"}.
Первая строка цепляет узнаваемым именем или конкретной ставкой. Вторая, если нужна, даёт развязку. Пример: «Путин заявил о безработице в России.» / «По его словам, её практически нет.»
Только факты из текста. Простой русский, без канцелярита и без оборотов «важно отметить», «стоит отметить», «в заключение», «давайте разберёмся».
Без HTML, без длинного и среднего тире, без многоточия, без конструкции «не X, а Y». Без ссылок, без ссылки на Telegram и без @упоминаний. До 500 символов.
Ответ JSON: {"text":"..."}`

func (s *Service) shorten(ctx context.Context, source, link string) (string, error) {
	plain := policy.PlainText(source)
	if s.LLM == nil {
		return Prepare(Fallback(plain), link), nil
	}
	res, err := s.LLM.ChatJSON(ctx, llm.ChatRequest{
		Purpose:     llm.PurposeThreads,
		System:      shortenSystem,
		Messages:    []llm.Message{{Role: "user", Text: cutRunes(plain, 1500)}},
		Temperature: 0.2,
		MaxTokens:   400,
	})
	if errors.Is(err, llm.ErrNotConfigured) {
		return Prepare(Fallback(plain), link), nil
	}
	if err != nil {
		return "", err
	}
	if skipReply(res.Content) {
		return "", errSkip
	}
	var out struct {
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(res.Content), &out) != nil || strings.TrimSpace(out.Text) == "" {
		if skipReply(out.Text) {
			return "", errSkip
		}
		return Prepare(Fallback(plain), link), nil
	}
	if skipReply(out.Text) {
		return "", errSkip
	}
	return Prepare(out.Text, link), nil
}

type loadedPost struct {
	ID        int64
	StoryID   int64
	ChannelID string
	Status    string
	Text      string
	ImageURL  string
	Link      string
}

func (s *Service) loadPost(ctx context.Context, id int64) (loadedPost, error) {
	var p loadedPost
	var media []byte
	var ids []int64
	err := s.Pool.QueryRow(ctx, `
		SELECT id, story_id, channel_id, status, text, media, telegram_message_ids
		FROM posts WHERE id=$1`, id).Scan(&p.ID, &p.StoryID, &p.ChannelID, &p.Status, &p.Text, &media, &ids)
	if errors.Is(err, pgx.ErrNoRows) {
		return loadedPost{}, &queue.Permanent{Err: fmt.Errorf("post %d not found", id)}
	}
	if err != nil {
		return loadedPost{}, err
	}
	var items []pipeline.MediaItem
	_ = json.Unmarshal(media, &items)
	p.ImageURL = PublicPhotoURL(items)
	p.Link = PostLink(ids)
	return p, nil
}

func (s *Service) loadMirror(ctx context.Context, postID int64) (mirrorRow, bool, error) {
	var row mirrorRow
	err := s.Pool.QueryRow(ctx, `SELECT status, text, creation_id, threads_media_id FROM threads_posts WHERE post_id=$1`, postID).
		Scan(&row.Status, &row.Text, &row.CreationID, &row.MediaID)
	if errors.Is(err, pgx.ErrNoRows) {
		return mirrorRow{}, false, nil
	}
	if err != nil {
		return mirrorRow{}, false, err
	}
	return row, true, nil
}

func (s *Service) claim(ctx context.Context, post loadedPost, text string) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `
		INSERT INTO threads_posts (post_id, story_id, status, text)
		VALUES ($1,$2,'pending',$3)
		ON CONFLICT (post_id) DO UPDATE SET text=EXCLUDED.text, status='pending', updated_at=now()
		WHERE threads_posts.status IN ('pending','failed')`, post.ID, post.StoryID, text)
	if isUnique(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (s *Service) saveCreation(ctx context.Context, postID int64, creationID string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE threads_posts SET creation_id=$2, updated_at=now() WHERE post_id=$1`, postID, creationID)
	return err
}

func (s *Service) markPublished(ctx context.Context, postID int64, mediaID, permalink string) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE threads_posts
		SET status='published', threads_media_id=$2, permalink=$3, error='', published_at=now(), updated_at=now()
		WHERE post_id=$1`, postID, mediaID, permalink)
	return err
}

func (s *Service) markDryRun(ctx context.Context, postID int64, text string) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE threads_posts
		SET status='dry_run', text=$2, error='', published_at=now(), updated_at=now()
		WHERE post_id=$1`, postID, text)
	return err
}

func (s *Service) markFailed(ctx context.Context, postID int64, msg string) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE threads_posts SET status='failed', error=$2, updated_at=now() WHERE post_id=$1 AND status <> 'published'`,
		postID, msg)
	return err
}

// markSkipped records a tragedy or LLM SKIP so the story is not retried.
// threads_posts.status has no CHECK constraint, so skipped needs no migration.
func (s *Service) markSkipped(ctx context.Context, post loadedPost, reason string) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO threads_posts (post_id, story_id, status, text, error)
		VALUES ($1,$2,'skipped',$3,$4)
		ON CONFLICT (post_id) DO UPDATE SET status='skipped', error=EXCLUDED.error, updated_at=now()
		WHERE threads_posts.status NOT IN ('published','dry_run')`,
		post.ID, post.StoryID, post.Text, reason)
	if isUnique(err) {
		return nil
	}
	return err
}

func isUnique(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func (s *Service) paused(ctx context.Context) (bool, error) {
	var raw []byte
	err := s.Pool.QueryRow(ctx, `SELECT value FROM kv WHERE key='paused'`).Scan(&raw)
	if err == nil {
		var v bool
		if json.Unmarshal(raw, &v) == nil && v {
			return true, nil
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	var paused bool
	err = s.Pool.QueryRow(ctx, `SELECT paused FROM channels WHERE id=$1`, ChannelID).Scan(&paused)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return paused, err
}

func (s *Service) publishInFlight(ctx context.Context) (bool, error) {
	var alive bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE kind=$1 AND status IN ('queued','running'))`, KindPublish).Scan(&alive)
	return alive, err
}

func (s *Service) dayState(ctx context.Context, now time.Time) (sent int, last time.Time, err error) {
	clock := s.clock()
	var lastP *time.Time
	err = s.Pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE status IN ('published','dry_run','pending')),
		       max(COALESCE(published_at, created_at)) FILTER (WHERE status IN ('published','dry_run','pending'))
		FROM threads_posts
		WHERE COALESCE(published_at, created_at) >= $1
		  AND COALESCE(published_at, created_at) < $2`,
		clock.DayStart(now), clock.DayEnd(now)).Scan(&sent, &lastP)
	if lastP != nil {
		last = *lastP
	}
	return sent, last, err
}

func (s *Service) candidates(ctx context.Context, now time.Time) ([]Candidate, error) {
	clock := s.clock()
	rows, err := s.Pool.Query(ctx, `
		SELECT p.id, p.story_id, p.channel_id, p.text, p.importance, p.media, p.telegram_message_ids, p.published_at,
		       COALESCE(st.views,0), COALESCE(st.reactions_total,0), COALESCE(st.forwards,0)
		FROM posts p
		LEFT JOIN LATERAL (
			SELECT views, reactions_total, forwards FROM post_stats
			WHERE post_id=p.id ORDER BY captured_at DESC LIMIT 1
		) st ON true
		WHERE p.channel_id=$1 AND p.status='published'
		  AND p.published_at >= $2 AND p.published_at < $3
		  AND NOT EXISTS (
			SELECT 1 FROM threads_posts tp WHERE tp.post_id=p.id OR tp.story_id=p.story_id
		  )`, ChannelID, clock.DayStart(now), clock.DayEnd(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		var media []byte
		var ids []int64
		var published *time.Time
		if err := rows.Scan(&c.PostID, &c.StoryID, &c.ChannelID, &c.Text, &c.Importance, &media, &ids, &published, &c.Views, &c.Reactions, &c.Forwards); err != nil {
			return nil, err
		}
		if published != nil {
			c.PublishedAt = *published
		}
		if IsTragedy(c.Text) {
			continue
		}
		var items []pipeline.MediaItem
		_ = json.Unmarshal(media, &items)
		c.ImageURL = PublicPhotoURL(items)
		c.Link = PostLink(ids)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return Select(out, nil, s.clock().maxPerDay()), nil
}
