package notify_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/notify"
)

const (
	ntfyTopic  = "fanin-owner"
	ntfyEnv    = "NTFY_TOKEN"
	ntfySecret = "tk_s3cret-ntfy-token"
)

// ntfyServer is a fake ntfy server: it records each publish and answers with status.
type ntfyServer struct {
	*httptest.Server
	mu     sync.Mutex
	posts  []ntfyPost
	status atomic.Int32
	seen   chan struct{}
}

type ntfyPost struct {
	auth string
	raw  string
	body map[string]any
}

func newNtfyServer(t *testing.T) *ntfyServer {
	t.Helper()
	s := &ntfyServer{seen: make(chan struct{}, 16)}
	s.status.Store(http.StatusOK)
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		p := ntfyPost{auth: r.Header.Get("Authorization"), raw: string(b)}
		if err := json.Unmarshal(b, &p.body); err != nil {
			t.Errorf("ntfy body is not JSON: %v: %s", err, b)
		}
		s.mu.Lock()
		s.posts = append(s.posts, p)
		s.mu.Unlock()
		w.WriteHeader(int(s.status.Load()))
		s.seen <- struct{}{}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *ntfyServer) all() []ntfyPost {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ntfyPost(nil), s.posts...)
}

func (s *ntfyServer) cfg() config.Notify {
	return config.Notify{Kind: config.NotifyNtfy, NtfyURL: s.URL, NtfyTopic: ntfyTopic, NtfyTokenEnv: ntfyEnv, UIURL: uiURL}
}

// afterClock reports each After duration, so a test waits for a backoff timer instead of sleeping.
type afterClock struct {
	*clock.Manual
	afters chan time.Duration
}

func newAfterClock() *afterClock {
	return &afterClock{Manual: clock.NewManual(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)), afters: make(chan time.Duration, 64)}
}

func (c *afterClock) After(d time.Duration) <-chan time.Time {
	ch := c.Manual.After(d)
	c.afters <- d
	return ch
}

// backoff returns the retry delay of a failed attempt: each attempt arms its send timeout first, then the delay.
func (c *afterClock) backoff(t *testing.T) time.Duration {
	t.Helper()
	if d := <-c.afters; d != notify.NtfyTimeout {
		t.Fatalf("first timer = %s, want the send timeout %s", d, notify.NtfyTimeout)
	}
	return <-c.afters
}

// syncBuf is a log sink the delivery goroutine and the test read and write at once.
type syncBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newNtfy(t *testing.T, s *ntfyServer, clk clock.Clock) (notify.Notifier, *syncBuf) {
	t.Helper()
	buf := &syncBuf{}
	log := slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	n, err := notify.New(s.cfg(), &fakeRunner{}, "nuc", log,
		notify.WithGetenv(getenv(map[string]string{ntfyEnv: ntfySecret})), notify.WithClock(clk))
	if err != nil {
		t.Fatalf("notify.New: %v", err)
	}
	return n, buf
}

func runQueue(t *testing.T, n notify.Notifier) {
	t.Helper()
	r, ok := n.(interface{ Run(context.Context) })
	if !ok {
		t.Fatalf("ntfy notifier %T has no Run; it must deliver in the background", n)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

// TestNtfyMessage see SCENARIOS OA-33, OA-34: one message per note with project, task, reason, priority and click URL.
func TestNtfyMessage(t *testing.T) {
	for _, tc := range []struct {
		name string
		prio notify.Priority
		want float64
	}{
		{"OA-33_high_is_5", notify.PriorityHigh, 5},
		{"OA-33_default_is_3", notify.PriorityDefault, 3},
		{"OA-33_low_is_2", notify.PriorityLow, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newNtfyServer(t)
			n, _ := newNtfy(t, s, clock.Real{})
			runQueue(t, n)
			if err := n.Notify(context.Background(), notify.Note{Project: project, TaskID: taskID, Text: "CI red on main", Priority: tc.prio}); err != nil {
				t.Fatalf("Notify: %v", err)
			}
			<-s.seen
			p := s.all()[0]
			if got := p.body["priority"]; got != tc.want {
				t.Errorf("priority = %v, want %v", got, tc.want)
			}
			if got := p.body["topic"]; got != ntfyTopic {
				t.Errorf("topic = %v, want %q", got, ntfyTopic)
			}
			msg, _ := p.body["message"].(string)
			for _, part := range []string{project, taskID, "CI red on main"} {
				if !strings.Contains(msg, part) {
					t.Errorf("message %q lacks %q", msg, part)
				}
			}
		})
	}

	t.Run("OA-34_click_is_the_task_page_and_nothing_carries_a_secret", func(t *testing.T) {
		s := newNtfyServer(t)
		n, logs := newNtfy(t, s, clock.Real{})
		runQueue(t, n)
		if err := n.Notify(context.Background(), notify.Note{Project: project, TaskID: taskID, Text: "needs you"}); err != nil {
			t.Fatalf("Notify: %v", err)
		}
		<-s.seen
		p := s.all()[0]
		if got, want := p.body["click"], uiURL+"/#/task/"+taskID; got != want {
			t.Errorf("click = %v, want %q", got, want)
		}
		if _, ok := p.body["actions"]; ok {
			t.Error("message has actions; an action button must not carry a token")
		}
		if p.auth != "Bearer "+ntfySecret {
			t.Errorf("Authorization = %q, want the bearer token", p.auth)
		}
		if strings.Contains(p.raw, ntfySecret) || strings.Contains(logs.String(), ntfySecret) {
			t.Error("the token leaked into the body or the log")
		}
	})

	t.Run("OA-34_a_secret_in_the_reason_is_redacted", func(t *testing.T) {
		s := newNtfyServer(t)
		n, _ := newNtfy(t, s, clock.Real{})
		runQueue(t, n)
		if err := n.Notify(context.Background(), notify.Note{Project: project, TaskID: taskID, Text: "log in /srv/keys/id_rsa"}); err != nil {
			t.Fatalf("Notify: %v", err)
		}
		<-s.seen
		if msg, _ := s.all()[0].body["message"].(string); strings.Contains(msg, "/srv/keys") {
			t.Errorf("message %q holds an absolute path", msg)
		}
	})
}

// TestNtfyDedup see SCENARIOS OA-35: a repeat of an open item is sent once until its state changes.
func TestNtfyDedup(t *testing.T) {
	s := newNtfyServer(t)
	n, _ := newNtfy(t, s, clock.Real{})
	runQueue(t, n)
	ctx := context.Background()
	send := func(key, state string) {
		t.Helper()
		if err := n.Notify(ctx, notify.Note{Project: project, TaskID: taskID, Text: "x", Key: key, State: state}); err != nil {
			t.Fatalf("Notify: %v", err)
		}
	}
	send("task/t-42", "open")
	send("task/t-42", "open")
	send("task/t-43", "open")
	send("task/t-42", "closed")
	for range 3 {
		<-s.seen
	}
	if got := len(s.all()); got != 3 {
		t.Errorf("sent %d messages, want 3 (the repeat dropped)", got)
	}
	send("task/t-42", "open")
	<-s.seen
	if got := len(s.all()); got != 4 {
		t.Errorf("sent %d messages after the state came back, want 4", got)
	}
}

// TestNtfyDown see SCENARIOS OA-36: a failed send is retried with backoff, never blocks and never drops the note.
func TestNtfyDown(t *testing.T) {
	s := newNtfyServer(t)
	s.status.Store(http.StatusServiceUnavailable)
	clk := newAfterClock()
	n, logs := newNtfy(t, s, clk)
	runQueue(t, n)
	if err := n.Notify(context.Background(), notify.Note{Project: project, TaskID: taskID, Text: "down"}); err != nil {
		t.Fatalf("Notify with ntfy down = %v, want nil: the caller is never blocked or failed", err)
	}
	<-s.seen
	first := clk.backoff(t)
	if first != notify.QueueBackoffMin {
		t.Errorf("first backoff = %s, want %s", first, notify.QueueBackoffMin)
	}
	clk.Advance(first)
	<-s.seen
	if second := clk.backoff(t); second != 2*first {
		t.Errorf("second backoff = %s, want %s", second, 2*first)
	} else {
		s.status.Store(http.StatusOK)
		clk.Advance(second)
	}
	<-s.seen
	posts := s.all()
	if len(posts) != 3 {
		t.Fatalf("server saw %d posts, want 3 attempts of the same note", len(posts))
	}
	if diff := cmp.Diff(posts[0].raw, posts[2].raw); diff != "" {
		t.Errorf("the retried note changed (-first +last):\n%s", diff)
	}
	if !strings.Contains(logs.String(), "level=ERROR") && !strings.Contains(logs.String(), "level=WARN") {
		t.Errorf("a failed send is not logged: %s", logs.String())
	}
	if strings.Contains(logs.String(), ntfySecret) {
		t.Error("the token leaked into the log")
	}
}

// TestNtfyOff see SCENARIOS OA-37: without ntfy config nothing is sent; a token variable that is empty is refused.
func TestNtfyOff(t *testing.T) {
	t.Run("OA-37_log_kind_sends_nothing_over_http", func(t *testing.T) {
		s := newNtfyServer(t)
		n, err := notify.New(config.Notify{Kind: config.NotifyLog}, &fakeRunner{}, "nuc", nil)
		if err != nil {
			t.Fatalf("notify.New: %v", err)
		}
		if _, ok := n.(interface{ Run(context.Context) }); ok {
			t.Errorf("%T runs in the background; the unconfigured notifier must be the plain log", n)
		}
		if err := n.Notify(context.Background(), notify.Note{Project: project, TaskID: taskID, Text: "x"}); err != nil {
			t.Fatalf("Notify: %v", err)
		}
		if got := len(s.all()); got != 0 {
			t.Errorf("server saw %d posts, want 0", got)
		}
	})
	t.Run("OA-37_empty_token_variable_is_refused", func(t *testing.T) {
		s := newNtfyServer(t)
		_, err := notify.New(s.cfg(), &fakeRunner{}, "nuc", nil, notify.WithGetenv(getenv(nil)))
		if !errors.Is(err, notify.ErrNtfyEnv) {
			t.Errorf("err = %v, want ErrNtfyEnv", err)
		}
	})
	t.Run("OA-37_token_is_optional", func(t *testing.T) {
		s := newNtfyServer(t)
		c := s.cfg()
		c.NtfyTokenEnv = ""
		n, err := notify.New(c, &fakeRunner{}, "nuc", nil)
		if err != nil {
			t.Fatalf("notify.New: %v", err)
		}
		runQueue(t, n)
		if err := n.Notify(context.Background(), notify.Note{Project: project, TaskID: taskID, Text: "x"}); err != nil {
			t.Fatal(err)
		}
		<-s.seen
		if got := s.all()[0].auth; got != "" {
			t.Errorf("Authorization = %q, want none without a token", got)
		}
	})
}
