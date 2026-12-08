package health

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
)

type Checker func(ctx context.Context) error

type Server struct {
	mu       sync.RWMutex
	live     bool
	checkers map[string]Checker
}

func NewServer() *Server {
	return &Server{
		live:     true,
		checkers: make(map[string]Checker),
	}
}

func (s *Server) Register(name string, checker Checker) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkers[name] = checker
}

func (s *Server) SetLive(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live = v
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleLive)
	mux.HandleFunc("/readyz", s.handleReady)
	return mux
}

func (s *Server) handleLive(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	live := s.live
	s.mu.RUnlock()

	if !live {
		http.Error(w, "not live", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	checkers := make(map[string]Checker, len(s.checkers))
	for k, v := range s.checkers {
		checkers[k] = v
	}
	s.mu.RUnlock()

	status := http.StatusOK
	results := make(map[string]string, len(checkers))
	for name, checker := range checkers {
		if err := checker(r.Context()); err != nil {
			results[name] = err.Error()
			status = http.StatusServiceUnavailable
		} else {
			results[name] = "ok"
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(results)
}

func ListenAndServe(addr string, srv *Server) error {
	return http.ListenAndServe(addr, srv.Handler())
}
