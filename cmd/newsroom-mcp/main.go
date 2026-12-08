package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/timofey/newsroom/internal/infrastructure/openrouter"
	"github.com/timofey/newsroom/internal/infrastructure/postgres"
	"github.com/timofey/newsroom/internal/platform"
	"github.com/timofey/newsroom/pkg/config"
)

func main() {
	const name = "newsroom-mcp"
	platform.Run(name, func(ctx context.Context, rt *platform.Runtime) error {
		events := postgres.NewEventRepository(rt.Pool)
		channels := postgres.NewChannelRepository(rt.Pool)
		memory := postgres.NewChannelMemoryRepository(rt.Pool)
		drafts := postgres.NewDraftRepository(rt.Pool)
		ai := openrouter.NewClient(rt.Config)

		mux := http.NewServeMux()
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

		mux.HandleFunc("/tools/get_event", func(w http.ResponseWriter, r *http.Request) {
			id, _ := uuid.Parse(r.URL.Query().Get("id"))
			e, err := events.GetByID(r.Context(), id)
			writeJSON(w, err, e)
		})
		mux.HandleFunc("/tools/search_similar_events", func(w http.ResponseWriter, r *http.Request) {
			handleSearch(w, r, ai, events, rt.Config)
		})
		mux.HandleFunc("/tools/get_channel_config", func(w http.ResponseWriter, r *http.Request) {
			id, _ := uuid.Parse(r.URL.Query().Get("id"))
			ch, err := channels.GetByID(r.Context(), id)
			writeJSON(w, err, ch)
		})
		mux.HandleFunc("/tools/get_channel_memory", func(w http.ResponseWriter, r *http.Request) {
			id, _ := uuid.Parse(r.URL.Query().Get("id"))
			mem, err := memory.GetByChannelID(r.Context(), id)
			writeJSON(w, err, mem)
		})
		mux.HandleFunc("/tools/list_pending_drafts", func(w http.ResponseWriter, r *http.Request) {
			id, _ := uuid.Parse(r.URL.Query().Get("channel_id"))
			list, err := drafts.ListPending(r.Context(), id, 20)
			writeJSON(w, err, list)
		})

		rt.HTTPServer.Handler = mux
		<-ctx.Done()
		return ctx.Err()
	})
}

func handleSearch(w http.ResponseWriter, r *http.Request, ai *openrouter.Client, events *postgres.EventRepository, cfg *config.Config) {
	text := r.URL.Query().Get("text")
	if text == "" {
		http.Error(w, "text required", http.StatusBadRequest)
		return
	}
	threshold, _ := strconv.ParseFloat(r.URL.Query().Get("threshold"), 64)
	if threshold == 0 {
		threshold = cfg.DedupCosineThreshold
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit == 0 {
		limit = 5
	}
	embedding, err := ai.Embed(r.Context(), text)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	results, err := events.SearchSimilar(r.Context(), embedding, limit, threshold)
	writeJSON(w, err, results)
}

func writeJSON(w http.ResponseWriter, err error, data any) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(data)
}
