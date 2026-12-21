// Command newsroom runs the autonomous news desk for the eDiag Telegram
// channels: ingest API, pipeline workers, publisher, admin bot, watchdog and
// the optional X collector, all in one process.
//
//	newsroom serve [-roles api,worker,publisher,bot,watchdog,x]
//	newsroom migrate up|status|down
//	newsroom check   (validates configuration and prints what is enabled)
//	newsroom dedup-audit [-since 24h] [-min 0.5] [-llm]   (retroactive repeat check, read-only for posts)
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // Europe/Moscow must resolve even on minimal images

	"github.com/timofey/newsroom/internal/alerts"
	"github.com/timofey/newsroom/internal/analytics"
	"github.com/timofey/newsroom/internal/api"
	"github.com/timofey/newsroom/internal/config"
	"github.com/timofey/newsroom/internal/db"
	"github.com/timofey/newsroom/internal/editorial"
	"github.com/timofey/newsroom/internal/ingest"
	"github.com/timofey/newsroom/internal/llm"
	"github.com/timofey/newsroom/internal/moderation"
	"github.com/timofey/newsroom/internal/ops"
	"github.com/timofey/newsroom/internal/pipeline"
	"github.com/timofey/newsroom/internal/publisher"
	"github.com/timofey/newsroom/internal/queue"
	"github.com/timofey/newsroom/internal/strayclash"
	"github.com/timofey/newsroom/internal/telegram"
	"github.com/timofey/newsroom/internal/threads"
	"github.com/timofey/newsroom/internal/xsource"
)

var version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "stray-plan", "stray-verify":
		err = strayCommand(os.Args[1], os.Args[2:])
	case "serve":
		err = serve(os.Args[2:])
	case "migrate":
		err = migrate(os.Args[2:])
	case "check":
		err = check()
	case "dedup-audit":
		err = dedupAudit(os.Args[2:])
	case "version":
		fmt.Println(version)
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: newsroom serve [-roles ...] | migrate up|status|down | check | dedup-audit [-since 24h] [-min 0.5] [-llm] | stray-verify | stray-plan [--date YYYY-MM-DD] | version")
}

func newLogger(level string) *slog.Logger {
	var l slog.Level
	_ = l.UnmarshalText([]byte(level))
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: l}))
}

func migrate(args []string) error {
	cmd := "up"
	if len(args) > 0 {
		cmd = args[0]
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("POSTGRES_DSN")
	}
	if dsn == "" {
		return errors.New("DATABASE_URL is required")
	}
	return db.Migrate(context.Background(), dsn, cmd)
}

func check() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	profiles, err := editorial.LoadProfiles(cfg.ChannelsFile, cfg.Timezone)
	if err != nil {
		return err
	}
	client, err := newLLM(cfg, nil, nil)
	if err != nil {
		return err
	}
	report := map[string]any{
		"channels":               channelIDs(profiles),
		"telegram_bot":           cfg.BotToken != "",
		"dry_run":                cfg.DryRun,
		"alerts_delivery":        cfg.BotToken != "" && cfg.AlertChatID != 0,
		"admins":                 len(cfg.AdminUserIDs),
		"api_enabled":            cfg.APIToken != "",
		"ingest_enabled":         cfg.IngestToken != "",
		"llm_classify":           client.Configured(llm.PurposeClassify),
		"llm_write":              client.Configured(llm.PurposeWrite),
		"llm_vision":             client.Configured(llm.PurposeVision),
		"embeddings":             client.EmbeddingsConfigured(),
		"image_generation":       cfg.ImageEnabled && client.ImagesConfigured(),
		"x_collector":            cfg.XEnabled,
		"threads_mirror":         cfg.ThreadsEnabled,
		"threads_append_link":    cfg.ThreadsAppendLink,
		"daily_budget_usd":       cfg.DailyBudgetUSD,
		"max_channels_per_story": cfg.MaxChannelsPerStory,
	}
	out, _ := json.MarshalIndent(report, "", "  ")
	fmt.Println(string(out))
	return nil
}

func threadsRequested() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("THREADS_ENABLED"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func channelIDs(ps []editorial.Profile) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.ID+"="+p.Chat)
	}
	return out
}

func newLLM(cfg *config.Config, rec llm.Recorder, onStreak func(string, int, error)) (*llm.Client, error) {
	prices := llm.DefaultPrices
	if cfg.ModelPricesJSON != "" {
		custom := map[string]llm.Price{}
		if err := json.Unmarshal([]byte(cfg.ModelPricesJSON), &custom); err != nil {
			return nil, fmt.Errorf("LLM_MODEL_PRICES: %w", err)
		}
		merged := map[string]llm.Price{}
		for k, v := range prices {
			merged[k] = v
		}
		for k, v := range custom {
			merged[k] = v
		}
		prices = merged
	}
	return llm.New(llm.Options{
		Providers: []llm.Provider{
			{Name: "openai", BaseURL: cfg.OpenAIBaseURL, APIKey: cfg.OpenAIKey},
			{Name: "xai", BaseURL: cfg.XAIBaseURL, APIKey: cfg.XAIKey},
			{Name: "openrouter", BaseURL: cfg.OpenRouterBaseURL, APIKey: cfg.OpenRouterKey},
		},
		Routes: map[string][]string{
			llm.PurposeClassify: cfg.ClassifierModels,
			llm.PurposeWrite:    cfg.WriterModels,
			llm.PurposeVision:   cfg.VisionModels,
			llm.PurposeInsights: cfg.InsightModels,
			// Short Threads texts use the classifier list: it is the cheapest
			// chat model already configured (gpt-6-luna, then the fallback).
			llm.PurposeThreads: cfg.ClassifierModels,
			"stray":            {config.StrayAstra},
		},
		EmbeddingRoute:  cfg.EmbeddingModel,
		EmbeddingDims:   cfg.EmbeddingDims,
		ImageRoute:      cfg.ImageModel,
		ReasoningEffort: cfg.ReasoningEffort,
		Timeout:         cfg.LLMTimeout,
		DailyBudgetUSD:  cfg.DailyBudgetUSD,
		Prices:          prices,
		Recorder:        rec,
		OnFailureStreak: onStreak,
	})
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	rolesFlag := fs.String("roles", "api,worker,publisher,bot,watchdog,x", "comma separated roles to run")
	if err := fs.Parse(args); err != nil {
		return err
	}
	roles := map[string]bool{}
	for _, r := range strings.Split(*rolesFlag, ",") {
		roles[strings.TrimSpace(r)] = true
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg.LogLevel)
	profiles, err := editorial.LoadProfiles(cfg.ChannelsFile, cfg.Timezone)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if os.Getenv("AUTO_MIGRATE") != "false" {
		if err := waitAndMigrate(ctx, cfg.DatabaseURL); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	pool, err := db.OpenWithRetry(ctx, cfg.DatabaseURL, time.Minute)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := publisher.SyncChannels(ctx, pool, profiles); err != nil {
		return fmt.Errorf("sync channels: %w", err)
	}
	if err := os.MkdirAll(cfg.MediaDir, 0o755); err != nil {
		log.Warn("media dir not writable", "dir", cfg.MediaDir, "err", err)
	}

	var bot *telegram.Bot
	if cfg.BotToken != "" {
		bot = telegram.New(cfg.BotToken, cfg.BotAPIBase)
	}
	alerter := alerts.New(pool, bot, cfg.AlertChatID, log)
	rec := &ops.UsageRecorder{Pool: pool, Log: log}
	client, err := newLLM(cfg, rec, func(provider string, streak int, err error) {
		alerter.Raise(context.Background(), "llm-provider-"+provider, alerts.Warning, fmt.Sprintf("Провайдер %s ответил ошибкой %d раз подряд: %v. Работает резервная модель, если она настроена.", provider, streak, err))
	})
	if err != nil {
		return err
	}
	ownChats := make([]string, 0, len(profiles))
	for _, p := range profiles {
		ownChats = append(ownChats, p.Username())
	}
	ingestSvc := &ingest.Service{Pool: pool, MediaDir: cfg.MediaDir, OwnChats: ownChats}
	analyticsSvc := &analytics.Service{Pool: pool, LLM: client, Profiles: profiles, Log: log}
	modSvc := &moderation.Service{Pool: pool, Bot: bot, Cfg: cfg, Profiles: profiles, Log: log}
	opsSvc := &ops.Ops{Pool: pool, Cfg: cfg, Profiles: profiles, Alerts: alerter, Analytics: analyticsSvc, Log: log}
	threadsSvc := &threads.Service{
		Pool: pool, LLM: client, Alerts: alerter, Log: log,
		Client:     &threads.Client{BaseURL: cfg.ThreadsAPIBase, HTTP: &http.Client{Timeout: 30 * time.Second}},
		UserID:     cfg.ThreadsUserID,
		EnvToken:   cfg.ThreadsAccessToken,
		Enabled:    cfg.ThreadsEnabled,
		AppendLink: cfg.ThreadsAppendLink,
		DryRun:     cfg.DryRun,
		Clock:      threads.DefaultClock(),
	}
	if !cfg.ThreadsEnabled && threadsRequested() {
		log.Warn("threads mirror stays off: set THREADS_ACCESS_TOKEN and THREADS_USER_ID")
	}
	components := map[string]string{}

	var wg sync.WaitGroup
	start := func(name string, fn func()) {
		components[name] = "running"
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn()
			log.Info("stopped", "component", name)
		}()
	}

	if roles["worker"] {
		if !client.Configured(llm.PurposeClassify) || !client.Configured(llm.PurposeWrite) {
			log.Warn("no LLM key configured: signals are collected but stories wait in the queue")
		}
		pl := &pipeline.Pipeline{Pool: pool, LLM: client, Profiles: profiles, Cfg: cfg, Alerts: alerter, Log: log}
		host, _ := os.Hostname()
		w := queue.NewWorker(pool, host, log)
		pl.Register(w)
		w.Handle(analytics.KindWeekly, analyticsSvc.Weekly)
		threadsSvc.Register(w)
		w.OnDead = func(ctx context.Context, job queue.Job, err error) {
			alerter.Raise(ctx, "job-dead-"+job.Kind, alerts.Critical, fmt.Sprintf("Задача %s #%d не выполнилась после %d попыток: %v. Повторить: POST /api/jobs/%d/retry", job.Kind, job.ID, job.Attempts, err, job.ID))
		}
		workerOn := (client.Configured(llm.PurposeClassify) && client.Configured(llm.PurposeWrite)) || cfg.ThreadsEnabled
		if workerOn {
			start("worker", func() { w.Run(ctx, cfg.Workers) })
		} else {
			components["worker"] = "waiting for LLM keys"
		}
		if cfg.ThreadsEnabled {
			if err := threadsSvc.Ensure(ctx); err != nil {
				return fmt.Errorf("threads: %w", err)
			}
			opsSvc.EnsureHooks = append(opsSvc.EnsureHooks, func(ctx context.Context) {
				if err := threadsSvc.Ensure(ctx); err != nil {
					log.Error("threads ensure", "err", err)
				}
			})
			components["threads"] = "enabled"
		}
	}
	if roles["publisher"] {
		switch {
		case !cfg.PublishEnabled:
			components["publisher"] = "disabled (PUBLISH_ENABLED=false)"
		case bot == nil && !cfg.DryRun:
			components["publisher"] = "disabled (no TELEGRAM_BOT_TOKEN)"
			log.Warn("publisher disabled: no TELEGRAM_BOT_TOKEN; posts stay scheduled and expire")
		default:
			pub := &publisher.Publisher{Pool: pool, Bot: bot, Profiles: profiles, Alerts: alerter, Log: log, DryRun: cfg.DryRun, MediaDir: cfg.MediaDir}
			if err := pub.Recover(ctx); err != nil {
				return err
			}
			if bot != nil && !cfg.DryRun {
				go verifyBotRights(ctx, bot, profiles, alerter, log)
			}
			opsSvc.Publisher = pub
			start("publisher", func() { pub.Run(ctx) })
		}
	}
	var stray *strayclash.Service
	if cfg.StrayEnabled && (roles["bot"] || roles["publisher"]) {
		stray, err = strayclash.New(cfg, pool, bot, client)
		if err != nil {
			return err
		}
		if roles["bot"] {
			start("stray-planner", func() { stray.RunPlanner(ctx) })
		}
		if roles["publisher"] && cfg.PublishEnabled && !cfg.DryRun {
			start("stray-publisher", func() { stray.RunPublisher(ctx) })
		}
	}
	if roles["bot"] && bot != nil {
		ab := &moderation.AdminBot{
			Svc:   modSvc,
			Stray: stray,
			Status: func(ctx context.Context) string {
				st, err := opsSvc.Status(ctx)
				if err != nil {
					return "Ошибка: " + err.Error()
				}
				return st.Text()
			},
			Pause: func(ctx context.Context, id string, paused bool) error {
				return api.SetChannelPause(ctx, pool, id, paused, "paused from admin bot")
			},
		}
		start("admin-bot", func() { ab.Run(ctx) })
	}
	if roles["watchdog"] {
		start("watchdog", func() { opsSvc.RunWatchdog(ctx) })
	}
	if roles["x"] && cfg.XEnabled {
		xc := &xsource.Collector{Pool: pool, Ingest: ingestSvc, Token: cfg.XBearerToken, Base: cfg.XAPIBase,
			Usernames: cfg.XUsernames, ListID: cfg.XListID, Interval: cfg.XPollInterval, MediaDir: cfg.MediaDir, Log: log}
		start("x-collector", func() { xc.Run(ctx) })
	}

	var srv *http.Server
	if roles["api"] {
		s := &api.Server{Pool: pool, Ingest: ingestSvc, Analytics: analyticsSvc, Moderation: modSvc, Ops: opsSvc,
			Profiles: profiles, APIToken: cfg.APIToken, IngestToken: cfg.IngestToken, Log: log, Components: components}
		srv = &http.Server{Addr: cfg.HTTPAddr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
		components["api"] = "running"
		go func() {
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("http server", "err", err)
				stop()
			}
		}()
	}
	log.Info("newsroom started", "version", version, "components", components, "dry_run", cfg.DryRun)

	<-ctx.Done()
	log.Info("shutting down")
	if srv != nil {
		shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		_ = srv.Shutdown(shutCtx)
		cancel()
	}
	wg.Wait()
	return nil
}

func waitAndMigrate(ctx context.Context, dsn string) error {
	deadline := time.Now().Add(time.Minute)
	for {
		err := db.Migrate(ctx, dsn, "up")
		if err == nil || time.Now().After(deadline) || ctx.Err() != nil {
			return err
		}
		time.Sleep(2 * time.Second)
	}
}

// verifyBotRights checks once at startup that the bot can post in every
// channel and raises an alert otherwise.
func verifyBotRights(ctx context.Context, bot *telegram.Bot, profiles []editorial.Profile, a alerts.Raiser, log *slog.Logger) {
	me, err := bot.GetMe(ctx)
	if err != nil {
		a.Raise(ctx, "bot-token", alerts.Critical, "TELEGRAM_BOT_TOKEN не работает: "+err.Error())
		return
	}
	for _, p := range profiles {
		if p.Disabled {
			continue
		}
		m, err := bot.GetChatMember(ctx, p.Chat, me.ID)
		switch {
		case err != nil:
			a.Raise(ctx, "bot-rights-"+p.ID, alerts.Critical, fmt.Sprintf("Не удалось проверить права бота в %s: %v", p.Chat, err))
		case m.Status != "administrator" && m.Status != "creator":
			a.Raise(ctx, "bot-rights-"+p.ID, alerts.Critical, fmt.Sprintf("Бот @%s не администратор в %s, публикации туда не пройдут.", me.Username, p.Chat))
		case m.Status == "administrator" && !m.CanPostMessages:
			a.Raise(ctx, "bot-rights-"+p.ID, alerts.Critical, fmt.Sprintf("У бота @%s нет права публиковать сообщения в %s.", me.Username, p.Chat))
		default:
			log.Info("bot rights ok", "chat", p.Chat, "can_delete", m.CanDelete)
		}
	}
}

// dedupAudit runs the repeat check over recent posts and prints close pairs.
// It does not change or delete posts; model calls are counted in llm_usage.
func dedupAudit(args []string) error {
	fs := flag.NewFlagSet("dedup-audit", flag.ExitOnError)
	since := fs.Duration("since", 24*time.Hour, "posts created during this period")
	minSim := fs.Float64("min", 0.5, "print pairs with cosine at or above this")
	useLLM := fs.Bool("llm", false, "ask the model about gray-zone pairs")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg.LogLevel)
	profiles, err := editorial.LoadProfiles(cfg.ChannelsFile, cfg.Timezone)
	if err != nil {
		return err
	}
	ctx := context.Background()
	pool, err := db.OpenWithRetry(ctx, cfg.DatabaseURL, time.Minute)
	if err != nil {
		return err
	}
	defer pool.Close()
	rec := &ops.UsageRecorder{Pool: pool, Log: log}
	client, err := newLLM(cfg, rec, nil)
	if err != nil {
		return err
	}
	pl := &pipeline.Pipeline{Pool: pool, LLM: client, Profiles: profiles, Cfg: cfg, Alerts: alerts.New(pool, nil, 0, log), Log: log}
	pairs, err := pl.AuditRepeats(ctx, *since, *minSim, *useLLM, os.Stdout)
	if err != nil {
		return err
	}
	fmt.Printf("pairs: %d (thresholds: low %.2f, high %.2f)\n", len(pairs), cfg.RepeatLow, cfg.RepeatHigh)
	return nil
}

func strayCommand(command string, args []string) error {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	date := fs.String("date", "", "local plan date YYYY-MM-DD")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx := context.Background()
	if command == "stray-verify" {
		x, th := strayclash.Clients(cfg)
		var failed bool
		for _, client := range []struct {
			name   string
			verify func(context.Context) (strayclash.Account, error)
		}{{"X", x.VerifyMe}, {"Threads", th.VerifyMe}} {
			a, err := client.verify(ctx)
			if err != nil {
				failed = true
				fmt.Println(client.name, "verification failed")
				continue
			}
			fmt.Printf("%s @%s (%s) OK\n", client.name, a.Username, a.ID)
		}
		if failed {
			return fmt.Errorf("stray verification failed")
		}
		return nil
	}
	if cfg.BotToken == "" {
		return fmt.Errorf("missing Telegram bot")
	}
	pool, err := db.OpenWithRetry(ctx, cfg.DatabaseURL, time.Minute)
	if err != nil {
		return err
	}
	defer pool.Close()
	model, err := newLLM(cfg, &ops.UsageRecorder{Pool: pool, Log: newLogger(cfg.LogLevel)}, nil)
	if err != nil {
		return err
	}
	svc, err := strayclash.New(cfg, pool, telegram.New(cfg.BotToken, cfg.BotAPIBase), model)
	if err != nil {
		return err
	}
	if *date == "" {
		*date = svc.Tomorrow()
	}
	return svc.Plan(ctx, *date)
}
