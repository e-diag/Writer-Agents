package httpapi

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/domain/admin"
	"github.com/timofey/newsroom/internal/domain/channel"
	"github.com/timofey/newsroom/internal/domain/draft"
	"github.com/timofey/newsroom/internal/domain/event"
)

type Server struct {
	channels ports.ChannelRepository
	sources  ports.SourceRepository
	drafts   ports.DraftRepository
	admins   ports.AdminRepository
	events   ports.EventRepository
}

func NewServer(
	channels ports.ChannelRepository,
	sources ports.SourceRepository,
	drafts ports.DraftRepository,
	admins ports.AdminRepository,
	events ports.EventRepository,
) *Server {
	return &Server{
		channels: channels,
		sources:  sources,
		drafts:   drafts,
		admins:   admins,
		events:   events,
	}
}

func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID, middleware.RealIP, middleware.Logger, middleware.Recoverer)

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/channels", s.listChannels)
		r.Post("/channels", s.createChannel)
		r.Get("/channels/{id}", s.getChannel)
		r.Patch("/channels/{id}", s.updateChannel)
		r.Post("/channels/{id}/sources/{sourceID}", s.assignSource)
		r.Delete("/channels/{id}/sources/{sourceID}", s.unassignSource)

		r.Get("/sources", s.listSources)
		r.Get("/sources/{id}", s.getSource)

		r.Get("/drafts", s.listDrafts)
		r.Get("/drafts/{id}", s.getDraft)
		r.Post("/drafts/{id}/approve", s.approveDraft)
		r.Post("/drafts/{id}/reject", s.rejectDraft)

		r.Get("/events", s.listEvents)
		r.Get("/events/{id}", s.getEvent)

		r.Get("/admins", s.listAdmins)
		r.Post("/admins", s.createAdmin)
	})
	return r
}

func (s *Server) listChannels(w http.ResponseWriter, r *http.Request) {
	items, err := s.channels.ListActive(r.Context())
	writeJSON(w, err, items)
}

func (s *Server) getChannel(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}
	item, err := s.channels.GetByID(r.Context(), id)
	writeJSON(w, err, item)
}

func (s *Server) createChannel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TelegramChannelID int64  `json:"telegram_channel_id"`
		Title             string `json:"title"`
		AutoPublish       bool   `json:"auto_publish"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ch := &channel.Channel{
		ID:                 uuid.New(),
		TelegramChannelID:  req.TelegramChannelID,
		Title:              req.Title,
		AutoPublish:        req.AutoPublish,
		MaxPostsPerDay:     10,
		MinPublishInterval: 30 * time.Minute,
		Style:              channel.StyleNews,
		TargetLength:       channel.LengthMedium,
		MinImportance:      0.3,
		Features:           channel.DefaultFeatures(),
		IsActive:           true,
		CreatedAt:          time.Now().UTC(),
	}
	writeJSON(w, s.channels.Create(r.Context(), ch), ch)
}

func (s *Server) updateChannel(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}
	ch, err := s.channels.GetByID(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	var req map[string]any
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if v, ok := req["title"].(string); ok {
		ch.Title = v
	}
	if v, ok := req["auto_publish"].(bool); ok {
		ch.AutoPublish = v
	}
	if v, ok := req["min_importance"].(float64); ok {
		ch.MinImportance = v
	}
	writeJSON(w, s.channels.Update(r.Context(), ch), ch)
}

func (s *Server) assignSource(w http.ResponseWriter, r *http.Request) {
	channelID, _ := uuid.Parse(chi.URLParam(r, "id"))
	sourceID, _ := uuid.Parse(chi.URLParam(r, "sourceID"))
	writeJSON(w, s.channels.AssignSource(r.Context(), channelID, sourceID), map[string]string{"status": "ok"})
}

func (s *Server) unassignSource(w http.ResponseWriter, r *http.Request) {
	channelID, _ := uuid.Parse(chi.URLParam(r, "id"))
	sourceID, _ := uuid.Parse(chi.URLParam(r, "sourceID"))
	writeJSON(w, s.channels.UnassignSource(r.Context(), channelID, sourceID), map[string]string{"status": "ok"})
}

func (s *Server) listSources(w http.ResponseWriter, r *http.Request) {
	items, err := s.sources.ListActive(r.Context())
	writeJSON(w, err, items)
}

func (s *Server) getSource(w http.ResponseWriter, r *http.Request) {
	id, _ := uuid.Parse(chi.URLParam(r, "id"))
	item, err := s.sources.GetByID(r.Context(), id)
	writeJSON(w, err, item)
}

func (s *Server) listDrafts(w http.ResponseWriter, r *http.Request) {
	channelIDStr := r.URL.Query().Get("channel_id")
	if channelIDStr == "" {
		writeJSON(w, nil, []draft.Draft{})
		return
	}
	channelID, _ := uuid.Parse(channelIDStr)
	items, err := s.drafts.ListPending(r.Context(), channelID, 50)
	writeJSON(w, err, items)
}

func (s *Server) getDraft(w http.ResponseWriter, r *http.Request) {
	id, _ := uuid.Parse(chi.URLParam(r, "id"))
	item, err := s.drafts.GetByID(r.Context(), id)
	writeJSON(w, err, item)
}

func (s *Server) approveDraft(w http.ResponseWriter, r *http.Request) {
	id, _ := uuid.Parse(chi.URLParam(r, "id"))
	d, err := s.drafts.GetByID(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	d.Status = draft.StatusApproved
	writeJSON(w, s.drafts.Update(r.Context(), d), d)
}

func (s *Server) rejectDraft(w http.ResponseWriter, r *http.Request) {
	id, _ := uuid.Parse(chi.URLParam(r, "id"))
	d, err := s.drafts.GetByID(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	d.Status = draft.StatusRejected
	writeJSON(w, s.drafts.Update(r.Context(), d), d)
}

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	if state == "" {
		state = string(event.EditorialCollecting)
	}
	items, err := s.events.ListByEditorialState(r.Context(), event.EditorialState(state), 50)
	writeJSON(w, err, items)
}

func (s *Server) getEvent(w http.ResponseWriter, r *http.Request) {
	id, _ := uuid.Parse(chi.URLParam(r, "id"))
	item, err := s.events.GetByID(r.Context(), id)
	writeJSON(w, err, item)
}

func (s *Server) listAdmins(w http.ResponseWriter, r *http.Request) {
	items, err := s.admins.List(r.Context())
	writeJSON(w, err, items)
}

func (s *Server) createAdmin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TelegramUserID int64  `json:"telegram_user_id"`
		Username       string `json:"username"`
		Role           string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a := &admin.Admin{
		ID:             uuid.New(),
		TelegramUserID: req.TelegramUserID,
		Username:       req.Username,
		Role:           admin.Role(req.Role),
		IsActive:       true,
		CreatedAt:      time.Now().UTC(),
	}
	writeJSON(w, s.admins.Create(r.Context(), a), a)
}

func writeJSON(w http.ResponseWriter, err error, data any) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(data)
}
