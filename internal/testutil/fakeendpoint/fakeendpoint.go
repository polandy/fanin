// Package fakeendpoint is a scripted fake of an Anthropic-compatible /v1/messages server, for tests only.
package fakeendpoint

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
)

// Mode scripts how the server answers POST /v1/messages.
type Mode int

// The scripted modes.
const (
	ModeStream Mode = iota
	ModeUnauthorized
	ModeServerError
	// ModeStall answers nothing until the client gives up or the server closes.
	ModeStall
)

const (
	// PathMessages is the one path the server serves.
	PathMessages = "/v1/messages"
	// StreamText is the text of the fixed stream.
	StreamText = "hello from the fake endpoint"
	// Redacted replaces the value of a header that carries a key.
	Redacted = "REDACTED"

	receivedBuffer = 64
)

var secretHeaders = []string{"X-Api-Key", "Authorization", "Proxy-Authorization", "Cookie"}

var streamEvents = []struct{ name, data string }{
	{"message_start", `{"type":"message_start","message":{"id":"msg_fake","type":"message","role":"assistant",` +
		`"model":"fake-model","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}}}`},
	{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
	{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"` +
		StreamText + `"}}`},
	{"content_block_stop", `{"type":"content_block_stop","index":0}`},
	{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`},
	{"message_stop", `{"type":"message_stop"}`},
}

// Request is one request the server received.
type Request struct {
	Method, Path string
	// Header has the keys redacted.
	Header http.Header
	// Model is the model of the JSON body, "" without one.
	Model string
}

// Server is a running fake endpoint; URL is its base URL.
type Server struct {
	URL string

	received chan Request
	done     chan struct{}

	mu       sync.Mutex
	mode     Mode
	requests []Request
}

// New starts a fake in ModeStream that closes with the test.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{received: make(chan Request, receivedBuffer), done: make(chan struct{})}
	srv := httptest.NewServer(http.HandlerFunc(s.serve))
	s.URL = srv.URL
	t.Cleanup(func() {
		close(s.done)
		srv.Close()
	})
	return s
}

// SetMode scripts the answer of the requests that follow.
func (s *Server) SetMode(m Mode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mode = m
}

// Requests returns every request received so far, oldest first.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// Received delivers each request as it arrives; past its buffer a request shows only in Requests.
func (s *Server) Received() <-chan Request { return s.received }

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	var payload struct {
		Model string `json:"model"`
	}
	// A body that is no JSON leaves the model empty.
	if json.Unmarshal(body, &payload) != nil {
		payload.Model = ""
	}
	req := Request{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Model: payload.Model}
	for _, h := range secretHeaders {
		if req.Header.Get(h) != "" {
			req.Header.Set(h, Redacted)
		}
	}
	s.mu.Lock()
	s.requests = append(s.requests, req)
	mode := s.mode
	s.mu.Unlock()
	select {
	case s.received <- req:
	default:
	}
	s.answer(w, r, mode)
}

func (s *Server) answer(w http.ResponseWriter, r *http.Request, mode Mode) {
	if r.Method != http.MethodPost || r.URL.Path != PathMessages {
		writeError(w, http.StatusNotFound, "not_found_error")
		return
	}
	switch mode {
	case ModeUnauthorized:
		writeError(w, http.StatusUnauthorized, "authentication_error")
	case ModeServerError:
		writeError(w, http.StatusInternalServerError, "api_error")
	case ModeStall:
		select {
		case <-r.Context().Done():
		case <-s.done:
		}
	case ModeStream:
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range streamEvents {
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.name, e.data); err != nil {
				return
			}
		}
	}
}

func writeError(w http.ResponseWriter, status int, kind string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// The client reads a short body or none; either way the status stands.
	if _, err := fmt.Fprintf(w, `{"type":"error","error":{"type":%q,"message":"scripted"}}`, kind); err != nil {
		return
	}
}
