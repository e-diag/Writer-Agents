// Package telegramtest is a fake Telegram Bot API server for tests.
package telegramtest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// holdGate blocks one API call until release, so a test can cancel the
// caller while the request is in flight.
type holdGate struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

// Call is one recorded API call.
type Call struct {
	Method string
	Params map[string]string // JSON params are flattened to strings; multipart fields as is
	Files  []string          // uploaded form file field names
}

// Failure makes the next calls of a method fail.
type Failure struct {
	Code        int
	Description string
	RetryAfter  int
	Times       int // 0 means forever
}

// Server is the fake.
type Server struct {
	*httptest.Server
	Token string

	mu       sync.Mutex
	calls    []Call
	nextID   int64
	failures map[string]*Failure
	holds    map[string]*holdGate
}

// New starts a fake server; it is closed when the test ends.
func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{Token: "123:TEST", nextID: 100, failures: map[string]*Failure{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.Close)
	return s
}

// Hold blocks the next call of method until release is called.
// started is closed when that call is waiting.
func (s *Server) Hold(method string) (started <-chan struct{}, release func()) {
	h := &holdGate{started: make(chan struct{}), release: make(chan struct{})}
	s.mu.Lock()
	if s.holds == nil {
		s.holds = map[string]*holdGate{}
	}
	s.holds[method] = h
	s.mu.Unlock()
	return h.started, func() { h.once.Do(func() { close(h.release) }) }
}

// Fail registers a failure for method.
func (s *Server) Fail(method string, f Failure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures[method] = &f
}

// Calls returns recorded calls of a method ("" for all).
func (s *Server) Calls(method string) []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Call
	for _, c := range s.calls {
		if method == "" || c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	prefix := "/bot" + s.Token + "/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		writeJSON(w, map[string]any{"ok": false, "error_code": 401, "description": "Unauthorized"})
		return
	}
	method := strings.TrimPrefix(r.URL.Path, prefix)
	call := Call{Method: method, Params: map[string]string{}}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		if err := r.ParseMultipartForm(64 << 20); err == nil {
			for k, v := range r.MultipartForm.Value {
				call.Params[k] = v[0]
			}
			for k := range r.MultipartForm.File {
				call.Files = append(call.Files, k)
			}
		}
	} else {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		for k, v := range m {
			if s, ok := v.(string); ok {
				call.Params[k] = s
			} else {
				b, _ := json.Marshal(v)
				call.Params[k] = string(b)
			}
		}
	}

	s.mu.Lock()
	s.calls = append(s.calls, call)
	h := s.holds[method]
	if h != nil {
		delete(s.holds, method)
	}
	id := s.nextID
	s.nextID += 10
	s.mu.Unlock()

	if h != nil {
		close(h.started)
		<-h.release
	}

	s.mu.Lock()
	f := s.failures[method]
	if f != nil {
		if f.Times > 0 {
			f.Times--
			if f.Times == 0 {
				delete(s.failures, method)
			}
		}
	}
	s.mu.Unlock()

	if f != nil {
		resp := map[string]any{"ok": false, "error_code": f.Code, "description": f.Description}
		if f.RetryAfter > 0 {
			resp["parameters"] = map[string]int{"retry_after": f.RetryAfter}
		}
		writeJSON(w, resp)
		return
	}
	switch method {
	case "sendMediaGroup":
		var items []any
		_ = json.Unmarshal([]byte(call.Params["media"]), &items)
		var msgs []map[string]int64
		for i := range items {
			msgs = append(msgs, map[string]int64{"message_id": id + int64(i)})
		}
		writeJSON(w, map[string]any{"ok": true, "result": msgs})
	case "deleteMessage", "answerCallbackQuery", "editMessageText":
		writeJSON(w, map[string]any{"ok": true, "result": true})
	case "getUpdates":
		writeJSON(w, map[string]any{"ok": true, "result": []any{}})
	case "getMe":
		writeJSON(w, map[string]any{"ok": true, "result": map[string]any{"id": 42, "username": "newsroom_bot"}})
	case "getChatMember":
		writeJSON(w, map[string]any{"ok": true, "result": map[string]any{"status": "administrator", "can_post_messages": true, "can_delete_messages": true}})
	default:
		writeJSON(w, map[string]any{"ok": true, "result": map[string]any{"message_id": id}})
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
