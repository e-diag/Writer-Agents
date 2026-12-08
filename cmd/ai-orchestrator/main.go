package main

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/timofey/newsroom/internal/application/ports"
	"github.com/timofey/newsroom/internal/infrastructure/openrouter"
	"github.com/timofey/newsroom/internal/platform"
)

func main() {
	const name = "ai-orchestrator"
	platform.Run(name, func(ctx context.Context, rt *platform.Runtime) error {
		ai := openrouter.NewClient(rt.Config)

		mux := http.NewServeMux()
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
		mux.HandleFunc("/v1/embed", func(w http.ResponseWriter, r *http.Request) {
			var req struct{ Text string `json:"text"` }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			vec, err := ai.Embed(r.Context(), req.Text)
			write(w, err, map[string]any{"embedding": vec})
		})
		mux.HandleFunc("/v1/complete", func(w http.ResponseWriter, r *http.Request) {
			var req ports.AIRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			out, err := ai.CompleteJSON(r.Context(), req)
			write(w, err, map[string]string{"content": out})
		})

		rt.HTTPServer.Handler = mux
		<-ctx.Done()
		return ctx.Err()
	})
}

func write(w http.ResponseWriter, err error, data any) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(data)
}
