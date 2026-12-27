package fakeendpoint

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	testKey  = "sk-secret-value"
	testBody = `{"model":"vendor/big-1","stream":true}`
)

func post(ctx context.Context, t *testing.T, url string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(testBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("x-api-key", testKey)
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	return http.DefaultClient.Do(req)
}

// call posts a request and returns the status and body.
func call(t *testing.T, url string) (int, string) {
	t.Helper()
	res, err := post(t.Context(), t, url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := res.Body.Close(); err != nil {
			t.Error(err)
		}
	}()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(body)
}

// TestScriptedModesMC14: see SCENARIOS MC-14.
func TestScriptedModesMC14(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mode   Mode
		status int
		body   []string
	}{
		{"MC-14_stream", ModeStream, http.StatusOK, []string{"event: message_start", "event: content_block_delta",
			StreamText, "event: message_stop"}},
		{"MC-14_unauthorized", ModeUnauthorized, http.StatusUnauthorized, []string{"authentication_error"}},
		{"MC-14_server_error", ModeServerError, http.StatusInternalServerError, []string{"api_error"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New(t)
			s.SetMode(tc.mode)
			status, body := call(t, s.URL+PathMessages+"?beta=true")
			if status != tc.status {
				t.Errorf("status = %d, want %d", status, tc.status)
			}
			for _, want := range tc.body {
				if !strings.Contains(body, want) {
					t.Errorf("body lacks %q:\n%s", want, body)
				}
			}
		})
	}
}

// TestRecordsRequestsMC14: see SCENARIOS MC-14. Method, path and model are recorded; the key never is.
func TestRecordsRequestsMC14(t *testing.T) {
	s := New(t)
	call(t, s.URL+PathMessages)
	got := s.Requests()
	if len(got) != 1 {
		t.Fatalf("requests = %d, want 1", len(got))
	}
	r := got[0]
	if diff := cmp.Diff([]string{http.MethodPost, PathMessages, "vendor/big-1"},
		[]string{r.Method, r.Path, r.Model}); diff != "" {
		t.Error(diff)
	}
	for h, want := range map[string]string{"X-Api-Key": Redacted, "Authorization": Redacted,
		"Anthropic-Version": "2023-06-01"} {
		if got := r.Header.Get(h); got != want {
			t.Errorf("header %s = %q, want %q", h, got, want)
		}
	}
}

// TestUnknownPathMC14: see SCENARIOS MC-14. Another path is recorded and answered 404.
func TestUnknownPathMC14(t *testing.T) {
	s := New(t)
	status, _ := call(t, s.URL+"/v1/models")
	if status != http.StatusNotFound || len(s.Requests()) != 1 {
		t.Errorf("status = %d, requests = %d; want 404 and 1", status, len(s.Requests()))
	}
}

// TestStallMC14: see SCENARIOS MC-14. A stalled request is received and answered nothing until the client gives up.
func TestStallMC14(t *testing.T) {
	s := New(t)
	s.SetMode(ModeStall)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		res, err := post(ctx, t, s.URL+PathMessages)
		if err == nil {
			err = res.Body.Close()
		}
		done <- err
	}()
	<-s.Received()
	select {
	case err := <-done:
		t.Fatalf("stalled request ended: %v", err)
	default:
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("request = %v, want context.Canceled", err)
	}
}
