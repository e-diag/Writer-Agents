package e2e

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/config"
	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/ingest"
	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/moderation"
	"github.com/timofey/newsroom/internal/pipeline"
	"github.com/timofey/newsroom/internal/publisher"
	"github.com/timofey/newsroom/internal/queue"
	"github.com/timofey/newsroom/internal/telegram"
	"github.com/timofey/newsroom/internal/telegram/telegramtest"
	"github.com/timofey/newsroom/internal/testdb"
)

// fakeLLM answers like a model would, based on the prompt.
type fakeLLM struct {
	mu    sync.Mutex
	calls map[string]int
}

func (f *fakeLLM) count(k string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[k]++
}

func (f *fakeLLM) ChatJSON(_ context.Context, req llm.ChatRequest) (llm.ChatResult, error) {
	f.count(req.Purpose)
	user := ""
	for _, m := range req.Messages {
		user += m.Text
	}
	out := func(v any) (llm.ChatResult, error) {
		b, _ := json.Marshal(v)
		return llm.ChatResult{Content: string(b), Route: llm.Route{Provider: "fake", Model: "fake-1"}}, nil
	}
	switch {
	case req.System == editorial.DuplicateSystemPrompt:
		newPart := user
		if i := strings.Index(user, "Кандидаты:"); i >= 0 {
			newPart = user[:i]
		}
		return out(map[string]any{"same_event": strings.Contains(newPart, "iPhone"), "match_index": 1})
	case req.Purpose == llm.PurposeVision:
		return out(map[string]any{"has_watermark": true, "is_ad_banner": false, "description": "смартфон на столе"})
	case req.Purpose == llm.PurposeClassify:
		a := editorial.Analysis{IsNews: true, Urgency: "normal", Facts: []string{"факт"}, Channels: map[string]editorial.ChannelFit{}}
		switch {
		case strings.Contains(user, "прекращении огня"):
			a.IsWar = true
			a.Headline = "Переговоры"
		case strings.Contains(user, "Госдума"):
			a.Headline, a.Category, a.Importance = "Штрафы маркетплейсам за накрутку отзывов", "politics", 0.7
			a.Topic, a.TopicConfidence = editorial.TopicNews, 0.9
			a.Channels["ednews"] = editorial.ChannelFit{Fit: 0.9, Angle: "что изменится для покупателей"}
			a.Channels["edtech"] = editorial.ChannelFit{Fit: 0.2}
		case strings.Contains(user, "iPhone"):
			a.Headline, a.Category, a.Importance = "Apple представила iPhone 18 Pro", "tech", 0.8
			a.Topic, a.TopicConfidence = editorial.TopicTech, 0.95
			a.Channels["edtech"] = editorial.ChannelFit{Fit: 0.95, Angle: "камера и цена"}
			a.Channels["ednews"] = editorial.ChannelFit{Fit: 0.7, Angle: "коротко и с юмором"}
			a.Channels["edai"] = editorial.ChannelFit{Fit: 0.2}
		case strings.Contains(user, "Казань"):
			a.IsNews = true
			a.Headline, a.Importance = "Блогер переезжает в Казань", 0.5
			a.Topic, a.TopicConfidence = editorial.TopicNews, 0.9
			a.Facts = []string{"переезд"}
			a.Channels["ednews"] = editorial.ChannelFit{Fit: 0.8, Angle: "коротко"}
		default:
			a.IsNews = false
		}
		return out(a)
	case req.Purpose == llm.PurposeWrite:
		var text string
		switch {
		case strings.Contains(req.System, "eDNews") && strings.Contains(user, "iPhone"):
			text = "📱 Apple показала iPhone 18 Pro — цена от 999 долларов. Кошельки уже нервничают…"
		case strings.Contains(req.System, "eDNews"):
			text = "⚖️ Маркетплейсы будут штрафовать за накрутку отзывов. Закон заработает в марте, подробнее у @othernews"
		default:
			text = "📱 <b>iPhone 18 Pro</b>: новая камера с перископом, старт продаж 20 сентября, ценник 999$ за базовую версию & это без скидок."
		}
		return out(map[string]string{"text": text})
	}
	return out(map[string]string{})
}

func (f *fakeLLM) Embed(context.Context, string) ([]float32, error) { return nil, llm.ErrNotConfigured }
func (f *fakeLLM) GenerateImage(context.Context, string) ([]byte, error) {
	f.count("image")
	return []byte("\x89PNG\r\n\x1a\nfake"), nil
}
func (f *fakeLLM) Configured(string) bool     { return true }
func (f *fakeLLM) EmbeddingsConfigured() bool { return false }
func (f *fakeLLM) ImagesConfigured() bool     { return true }

type alertSink struct {
	mu   sync.Mutex
	keys []string
}

func (a *alertSink) Raise(_ context.Context, key, _, _ string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.keys = append(a.keys, key)
}

func (a *alertSink) has(prefix string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, k := range a.keys {
		if strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

type env struct {
	pool     *pgxpool.Pool
	cfg      *config.Config
	profiles []editorial.Profile
	ingest   *ingest.Service
	worker   *queue.Worker
	llm      *fakeLLM
	alerts   *alertSink
	tg       *telegramtest.Server
	bot      *telegram.Bot
	now      time.Time
	log      *slog.Logger
}

func setup(t *testing.T) *env {
	t.Helper()
	pool := testdb.Open(t)
	profiles, err := editorial.LoadProfiles("", "Europe/Moscow")
	require.NoError(t, err)
	require.NoError(t, publisher.SyncChannels(context.Background(), pool, profiles))
	media := t.TempDir()
	cfg := &config.Config{
		MediaDir: media, CollectWindow: 3 * time.Minute, DedupWindow: 48 * time.Hour,
		DedupHigh: 0.9, DedupLow: 0.8, LexicalDedupHigh: 0.55, MaxChannelsPerStory: 2,
		RepeatCheck: true, RepeatWindow: 48 * time.Hour, RepeatHigh: 0.85, RepeatLow: 0.55,
		EmbeddingDims: 1536, WatermarkCheck: true, ImageEnabled: true,
		AdminUserIDs: []int64{7}, AlertChatID: 7,
	}
	loc, _ := time.LoadLocation("Europe/Moscow")
	tomorrow := time.Now().In(loc).AddDate(0, 0, 1)
	e := &env{
		pool: pool, cfg: cfg, profiles: profiles,
		llm: &fakeLLM{}, alerts: &alertSink{}, tg: telegramtest.New(t),
		now: time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 12, 0, 0, 0, loc),
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	e.bot = telegram.New(e.tg.Token, e.tg.URL)
	var own []string
	for _, p := range profiles {
		own = append(own, p.Chat)
	}
	e.ingest = &ingest.Service{Pool: pool, MediaDir: media, OwnChats: own}
	p := &pipeline.Pipeline{Pool: pool, LLM: e.llm, Profiles: profiles, Cfg: cfg, Alerts: e.alerts, Log: e.log, Now: func() time.Time { return e.now }}
	e.worker = queue.NewWorker(pool, "e2e", e.log)
	p.Register(e.worker)
	return e
}

// drain runs every job, fast-forwarding delayed ones while keeping order.
func (e *env) drain(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	for range 200 {
		ran, err := e.worker.RunOnce(ctx)
		require.NoError(t, err)
		if ran {
			continue
		}
		tag, err := e.pool.Exec(ctx, `UPDATE jobs SET run_at = run_at - interval '1 day' WHERE status='queued'`)
		require.NoError(t, err)
		if tag.RowsAffected() == 0 {
			return
		}
	}
	t.Fatal("queue did not drain")
}

func (e *env) publisher() *publisher.Publisher {
	return &publisher.Publisher{Pool: e.pool, Bot: e.bot, Profiles: e.profiles, Alerts: e.alerts, Log: e.log, MediaDir: e.cfg.MediaDir, Now: func() time.Time { return e.now }}
}

func src(id, username string) ingest.SourceRef {
	return ingest.SourceRef{Kind: "telegram", ExternalID: id, Username: username, Title: username}
}

func TestEndToEnd(t *testing.T) {
	e := setup(t)
	ctx := context.Background()

	// The News folder: two sources plus one of our own channels, which is skipped.
	sr, err := e.ingest.Sync(ctx, "telegram", "folder:News", []ingest.SourceRef{src("-1001", "technews"), src("-1002", "worldnews"), src("-1003", "ediagNews")})
	require.NoError(t, err)
	assert.Equal(t, ingest.SyncResult{Active: 2, Added: 2, Skipped: 1}, sr)

	photo := filepath.Join(e.cfg.MediaDir, "1001_5.jpg")
	require.NoError(t, os.WriteFile(photo, []byte("\xff\xd8\xff\xe0fakejpeg"), 0o644))

	posts := []ingest.Signal{
		{Source: src("-1001", "technews"), MessageID: "5", Text: "Apple представила iPhone 18 Pro с новой камерой и ценой от 999 долларов. Продажи стартуют 20 сентября.",
			Media: []pipeline.MediaItem{{Kind: "photo", Path: photo}, {Kind: "photo", Path: "/etc/passwd"}}},
		{Source: src("-1002", "worldnews"), MessageID: "9", Text: "Apple представила iPhone 18 Pro: новая камера, цена от 999 долларов, продажи начнутся 20 сентября."},
		{Source: src("-1001", "technews"), MessageID: "6", Text: "ПОЛУЧАЙ БОНУСЫ ЗА РЕГИСТРАЦИЮ, предложение исчезает через несколько часов! 🌟\n\n📢 Даже небольшой Telegram-канал может зарабатывать на рекламе в Inside!", Meta: pipeline.SignalMeta{HasURLButtons: true}},
		{Source: src("-1002", "worldnews"), MessageID: "10", Text: "ВСУ атаковали приграничный район, есть разрушения, сообщили местные власти."},
		{Source: src("-1002", "worldnews"), MessageID: "11", Text: "Госдума приняла закон о штрафах для маркетплейсов за накрутку отзывов, он вступит в силу в марте."},
		{Source: src("-1002", "worldnews"), MessageID: "12", Text: "Блогер Иван Петров объявил, что переезжает из Москвы в Казань и продаёт квартиру на Арбате."},
		{Source: src("-1001", "technews"), MessageID: "7", Text: "Стороны начали переговоры о прекращении огня при посредничестве Турции, сообщают дипломаты."},
	}
	for _, s := range posts {
		res, err := e.ingest.Ingest(ctx, s)
		require.NoError(t, err)
		require.True(t, res.Accepted, res.Reason)
	}
	res, err := e.ingest.Ingest(ctx, posts[0])
	require.NoError(t, err)
	assert.Equal(t, "duplicate delivery", res.Reason)
	res, err = e.ingest.Ingest(ctx, ingest.Signal{Source: src("-1009", "random"), MessageID: "1", Text: "не из папки"})
	require.NoError(t, err)
	assert.False(t, res.Accepted)

	var mediaPaths []byte
	require.NoError(t, e.pool.QueryRow(ctx, `SELECT media FROM signals WHERE external_message_id='5'`).Scan(&mediaPaths))
	assert.NotContains(t, string(mediaPaths), "/etc/passwd", "paths outside MEDIA_DIR are dropped")

	e.drain(t)

	// Signals: ad and war are filtered before any model call.
	reasons := map[string]string{}
	rows, err := e.pool.Query(ctx, `SELECT external_message_id, status || ':' || filter_reason FROM signals`)
	require.NoError(t, err)
	for rows.Next() {
		var id, r string
		require.NoError(t, rows.Scan(&id, &r))
		reasons[id] = r
	}
	rows.Close()
	assert.True(t, strings.HasPrefix(reasons["6"], "filtered:ad"), reasons["6"])
	assert.Equal(t, "filtered:war topic", reasons["10"])
	assert.True(t, strings.HasPrefix(reasons["9"], "attached"), "second iPhone post joins the first story: %s", reasons["9"])

	// Stories: iPhone (2 sources) and Duma routed, ceasefire rejected by the classifier.
	type story struct {
		status, reason string
		sources        int
	}
	stories := map[string]story{}
	rows, err = e.pool.Query(ctx, `SELECT title, status, reject_reason, source_count FROM stories`)
	require.NoError(t, err)
	for rows.Next() {
		var title string
		var s story
		require.NoError(t, rows.Scan(&title, &s.status, &s.reason, &s.sources))
		stories[title] = s
	}
	rows.Close()
	require.Len(t, stories, 4)
	assert.Equal(t, story{"routed", "", 2}, stories["Apple представила iPhone 18 Pro"])
	assert.Equal(t, "routed", stories["Штрафы маркетплейсам за накрутку отзывов"].status, "politics is allowed in eDNews")
	assert.Equal(t, "routed", stories["Блогер переезжает в Казань"].status)
	assert.Equal(t, story{"rejected", "war topic", 1}, stories["Переговоры"])

	// Posts: iPhone only in edtech, two general stories in ednews.
	type post struct {
		text   string
		media  string
		status string
	}
	got := map[string]post{}
	rows, err = e.pool.Query(ctx, `SELECT s.title || '/' || p.channel_id, p.text, p.media::text, p.status FROM posts p JOIN stories s ON s.id=p.story_id`)
	require.NoError(t, err)
	for rows.Next() {
		var k string
		var p post
		require.NoError(t, rows.Scan(&k, &p.text, &p.media, &p.status))
		got[k] = p
	}
	rows.Close()
	require.Len(t, got, 3, "%v", got)
	_, iphoneInNews := got["Apple представила iPhone 18 Pro/ednews"]
	assert.False(t, iphoneInNews, "a tech story does not go to eDNews")
	techPhone := got["Apple представила iPhone 18 Pro/edtech"]
	duma := got["Штрафы маркетплейсам за накрутку отзывов/ednews"]
	blogger := got["Блогер переезжает в Казань/ednews"]
	for k, p := range got {
		assert.NotContains(t, p.text, "—", k)
		assert.NotContains(t, p.text, "…", k)
		assert.Equal(t, "scheduled", p.status)
		assert.True(t, strings.Contains(p.text, "<b>") && strings.Contains(p.text, "</b>"), "title is bold: %s", k)
	}
	assert.True(t, strings.HasSuffix(blogger.text, `<a href="https://t.me/ediagNews">eDNews</a>`))
	assert.True(t, strings.HasSuffix(techPhone.text, `<a href="https://t.me/eD_Tech_News">eDTech</a>`))
	assert.NotContains(t, techPhone.text, "eDNews")
	assert.Contains(t, techPhone.text, "&amp; это без скидок")
	assert.NotContains(t, duma.text, "@othernews", "promotion of source channels is stripped")
	assert.Contains(t, techPhone.media, "generated", "watermarked photo replaced by a generated image")
	assert.NotContains(t, techPhone.media, "1001_5.jpg")
	assert.Contains(t, duma.media, "generated", "story without usable media gets a generated illustration")

	// Publishing at 12:00 MSK: one post per channel per tick.
	// A regular eDNews post waits out the 60 minute minimum interval.
	// The Duma post has no source photo, so it goes out with the generated illustration.
	pub := e.publisher()
	require.NoError(t, pub.Tick(ctx))
	assert.Len(t, e.tg.Calls("sendPhoto"), 2, "both iPhone versions go out with the generated photo")
	require.NoError(t, pub.Tick(ctx))
	assert.Len(t, e.tg.Calls("sendPhoto"), 2, "eDNews waits for its min interval")
	e.now = e.now.Add(59 * time.Minute)
	require.NoError(t, pub.Tick(ctx))
	assert.Len(t, e.tg.Calls("sendPhoto"), 2, "59 minutes is still inside the 60 minute eDNews interval")
	e.now = e.now.Add(time.Minute)
	require.NoError(t, pub.Tick(ctx))
	photos := e.tg.Calls("sendPhoto")
	require.Len(t, photos, 3)
	assert.Equal(t, "@ediagNews", photos[2].Params["chat_id"])
	assert.Empty(t, e.tg.Calls("sendMessage"))

	var published int
	require.NoError(t, e.pool.QueryRow(ctx, `SELECT count(*) FROM posts WHERE status='published' AND cardinality(telegram_message_ids)=1`).Scan(&published))
	assert.Equal(t, 3, published)

	// Deletion only with the owner's approval and only for our own messages.
	var postID, msgID int64
	require.NoError(t, e.pool.QueryRow(ctx, `SELECT id, telegram_message_ids[1] FROM posts WHERE channel_id='ednews' ORDER BY id LIMIT 1`).Scan(&postID, &msgID))
	mod := &moderation.Service{Pool: e.pool, Bot: e.bot, Cfg: e.cfg, Profiles: e.profiles, Log: e.log}
	req, err := mod.RequestDeletion(ctx, postID, "ошибка в цене", "test")
	require.NoError(t, err)
	assert.True(t, req.Delivered)
	require.Len(t, req.Links, 1)
	assert.True(t, strings.HasPrefix(req.Links[0], "https://t.me/ediagNews/"))
	ask := e.tg.Calls("sendMessage")[0]
	assert.Equal(t, "7", ask.Params["chat_id"])
	assert.Contains(t, ask.Params["text"], "ошибка в цене")
	assert.Contains(t, ask.Params["reply_markup"], "del:yes:")
	assert.Empty(t, e.tg.Calls("deleteMessage"), "nothing is deleted before approval")

	_, err = mod.Decide(ctx, req.ID, true, 8)
	assert.ErrorIs(t, err, moderation.ErrNotAdmin)
	msg, err := mod.Decide(ctx, req.ID, true, 7)
	require.NoError(t, err)
	assert.Equal(t, "Пост удалён", msg)
	dels := e.tg.Calls("deleteMessage")
	require.Len(t, dels, 1)
	assert.Equal(t, "@ediagNews", dels[0].Params["chat_id"])
	assert.Equal(t, msgID, mustInt(t, dels[0].Params["message_id"]))
	_, err = mod.Decide(ctx, req.ID, true, 7)
	assert.ErrorIs(t, err, moderation.ErrNotPending)
	_, err = mod.RequestDeletion(ctx, postID, "ещё раз", "test")
	assert.ErrorIs(t, err, moderation.ErrNotPublished, "a deleted post cannot be deleted again")
}

func TestUpdateRepliesToOriginal(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	orig := insertPost(t, e, "ednews", false, 0.4)
	_, err := e.pool.Exec(ctx, `UPDATE posts SET status='published', telegram_message_ids='{42}', published_at=$2 WHERE id=$1`, orig, e.now.Add(-2*time.Hour))
	require.NoError(t, err)
	upd := insertPost(t, e, "ednews", false, 0.9)
	_, err = e.pool.Exec(ctx, `UPDATE posts SET update_of=$2, text='<b>Суд перенёс заседание на июнь.</b>' WHERE id=$1`, upd, orig)
	require.NoError(t, err)

	require.NoError(t, e.publisher().Tick(ctx))
	sent := e.tg.Calls("sendMessage")
	require.NotEmpty(t, sent)
	assert.Contains(t, sent[len(sent)-1].Params["reply_parameters"], `"message_id":42`)
	assert.Contains(t, sent[len(sent)-1].Params["reply_parameters"], `"allow_sending_without_reply":true`)
	assert.NotContains(t, sent[len(sent)-1].Params["text"], "Обновление")

	e.now = e.now.Add(time.Hour)
	_, err = e.pool.Exec(ctx, `UPDATE posts SET status='deleted' WHERE id=$1`, orig)
	require.NoError(t, err)
	again := insertPost(t, e, "edtech", false, 0.9)
	_, err = e.pool.Exec(ctx, `UPDATE posts SET update_of=$2 WHERE id=$1`, again, orig)
	require.NoError(t, err)
	before := len(e.tg.Calls("sendMessage"))
	require.NoError(t, e.publisher().Tick(ctx))
	msgs := e.tg.Calls("sendMessage")
	require.Greater(t, len(msgs), before)
	assert.NotContains(t, msgs[len(msgs)-1].Params["reply_parameters"], "message_id", "a deleted original is a normal post")
}

func mustInt(t *testing.T, s string) int64 {
	var v int64
	require.NoError(t, json.Unmarshal([]byte(s), &v))
	return v
}

func insertPost(t *testing.T, e *env, channel string, urgent bool, importance float64) int64 {
	t.Helper()
	ctx := context.Background()
	var storyID, id int64
	require.NoError(t, e.pool.QueryRow(ctx, `INSERT INTO stories (title, summary, fingerprint, status) VALUES ('t','s','f','routed') RETURNING id`).Scan(&storyID))
	require.NoError(t, e.pool.QueryRow(ctx, `INSERT INTO posts (story_id, channel_id, text, media, status, importance, urgent, not_before, expires_at)
		VALUES ($1,$2,'Текст новости','[]','scheduled',$3,$4,$5,$6) RETURNING id`, storyID, channel, importance, urgent, e.now.Add(-time.Minute), e.now.Add(6*time.Hour)).Scan(&id))
	return id
}

func postStatus(t *testing.T, e *env, id int64) string {
	var s string
	require.NoError(t, e.pool.QueryRow(context.Background(), `SELECT status FROM posts WHERE id=$1`, id).Scan(&s))
	return s
}

func TestPublisherWindowAndUrgent(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.now = time.Date(e.now.Year(), e.now.Month(), e.now.Day(), 3, 0, 0, 0, e.now.Location())
	normal := insertPost(t, e, "ednews", false, 0.6)
	urgent := insertPost(t, e, "ednews", true, 0.9)
	pub := e.publisher()
	require.NoError(t, pub.Tick(ctx))
	assert.Equal(t, "published", postStatus(t, e, urgent), "urgent news goes out at night")
	assert.Equal(t, "scheduled", postStatus(t, e, normal))
	e.now = e.now.Add(time.Hour)
	require.NoError(t, pub.Tick(ctx))
	assert.Equal(t, "scheduled", postStatus(t, e, normal), "normal news waits for 10:00 MSK")
}

func TestPublisherErrors(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	pub := e.publisher()

	// HTML parse error falls back to plain text.
	id := insertPost(t, e, "ednews", false, 0.5)
	e.tg.Fail("sendMessage", telegramtest.Failure{Code: 400, Description: "Bad Request: can't parse entities", Times: 1})
	require.NoError(t, pub.Tick(ctx))
	assert.Equal(t, "published", postStatus(t, e, id))

	// Flood wait: rescheduled, not failed.
	id = insertPost(t, e, "edtech", false, 0.5)
	e.tg.Fail("sendMessage", telegramtest.Failure{Code: 429, Description: "Too Many Requests: retry after 30", RetryAfter: 30, Times: 1})
	require.NoError(t, pub.Tick(ctx))
	assert.Equal(t, "scheduled", postStatus(t, e, id))

	// Missing rights: the channel is paused and the owner is alerted.
	id = insertPost(t, e, "edai", false, 0.5)
	e.tg.Fail("sendMessage", telegramtest.Failure{Code: 403, Description: "Forbidden: bot is not a member of the channel chat"})
	require.NoError(t, pub.Tick(ctx))
	assert.Equal(t, "scheduled", postStatus(t, e, id))
	var paused bool
	require.NoError(t, e.pool.QueryRow(ctx, `SELECT paused FROM channels WHERE id='edai'`).Scan(&paused))
	assert.True(t, paused)
	assert.True(t, e.alerts.has("bot-rights-edai"))

	// A crash while sending leaves the post 'unknown', never resent.
	id = insertPost(t, e, "edtech", false, 0.5)
	_, err := e.pool.Exec(ctx, `UPDATE posts SET status='sending' WHERE id=$1`, id)
	require.NoError(t, err)
	require.NoError(t, pub.Recover(ctx))
	assert.Equal(t, "unknown", postStatus(t, e, id))
	assert.True(t, e.alerts.has("post-unknown-"))

	// Global pause stops everything; dry run never calls Telegram.
	require.NoError(t, publisher.SetGlobalPause(ctx, e.pool, true))
	before := len(e.tg.Calls(""))
	id = insertPost(t, e, "ednews", true, 0.95)
	require.NoError(t, pub.Tick(ctx))
	assert.Equal(t, "scheduled", postStatus(t, e, id))
	require.NoError(t, publisher.SetGlobalPause(ctx, e.pool, false))
	pub.DryRun = true
	e.now = e.now.Add(time.Hour)
	require.NoError(t, pub.Tick(ctx))
	assert.Equal(t, "dry_run", postStatus(t, e, id))
	assert.Len(t, e.tg.Calls(""), before)

	// Dry-run posts cannot be "deleted".
	mod := &moderation.Service{Pool: e.pool, Bot: e.bot, Cfg: e.cfg, Profiles: e.profiles, Log: e.log}
	_, err = mod.RequestDeletion(ctx, id, "test", "test")
	assert.ErrorIs(t, err, moderation.ErrNotPublished)
}

func TestSyncFollowsFolder(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	_, err := e.ingest.Sync(ctx, "telegram", "folder:News", []ingest.SourceRef{src("-1", "a"), src("-2", "b")})
	require.NoError(t, err)
	sr, err := e.ingest.Sync(ctx, "telegram", "folder:News", []ingest.SourceRef{src("-2", "b"), src("-3", "c")})
	require.NoError(t, err)
	assert.Equal(t, ingest.SyncResult{Active: 2, Added: 1, Deactivated: 1}, sr)
	res, err := e.ingest.Ingest(ctx, ingest.Signal{Source: src("-1", "a"), MessageID: "1", Text: "канал убран из папки"})
	require.NoError(t, err)
	assert.False(t, res.Accepted, "removed source is ignored")
	sr, err = e.ingest.Sync(ctx, "telegram", "folder:News", []ingest.SourceRef{src("-1", "a")})
	require.NoError(t, err)
	assert.Equal(t, 1, sr.Active)
	res, err = e.ingest.Ingest(ctx, ingest.Signal{Source: src("-1", "a"), MessageID: "2", Text: "канал вернули в папку и он снова источник"})
	require.NoError(t, err)
	assert.True(t, res.Accepted)
}

func TestPublisherBreakingCooldown(t *testing.T) {
	e := setup(t)
	pub := e.publisher()
	ctx := t.Context()
	for _, p := range e.profiles {
		first := insertPost(t, e, p.ID, false, 1)
		require.NoError(t, pub.Tick(ctx))
		require.Equal(t, "published", postStatus(t, e, first))
		low := insertPost(t, e, p.ID, true, p.UrgentMinImportance-.01)
		breaking := insertPost(t, e, p.ID, true, p.UrgentMinImportance)
		e.now = e.now.Add(editorial.MinUrgentGap - time.Second)
		require.NoError(t, pub.Tick(ctx))
		require.Equal(t, "scheduled", postStatus(t, e, breaking))
		e.now = e.now.Add(time.Second)
		require.NoError(t, pub.Tick(ctx))
		require.Equal(t, "published", postStatus(t, e, breaking))
		e.now = e.now.Add(time.Hour - time.Second)
		require.NoError(t, pub.Tick(ctx))
		require.Equal(t, "scheduled", postStatus(t, e, low))
		e.now = e.now.Add(time.Second)
		require.NoError(t, pub.Tick(ctx))
		require.Equal(t, "published", postStatus(t, e, low))
	}
}
