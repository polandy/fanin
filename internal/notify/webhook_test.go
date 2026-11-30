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
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/notify"
)

const (
	hookHeader    = "X-Api-Key"
	hookHeaderEnv = "HOOK_KEY"
	hookSecret    = "s3cret-header-value"
	hookUser      = "hookuser"
	hookPass      = "hookpass"
	hookToken     = "tok-in-query"
)

// hit is one request the test server saw.
type hit struct {
	method string
	header http.Header
	body   string
	user   string
	pass   string
}

// hookServer answers every POST with status and records it; a hit is sent on seen.
type hookServer struct {
	*httptest.Server
	mu   sync.Mutex
	hits []hit
	seen chan struct{}
}

func newHookServer(t *testing.T, status int, hold <-chan struct{}) *hookServer {
	t.Helper()
	h := &hookServer{seen: make(chan struct{}, 8)}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		u, p, _ := r.BasicAuth()
		h.mu.Lock()
		h.hits = append(h.hits, hit{method: r.Method, header: r.Header.Clone(), body: string(b), user: u, pass: p})
		h.mu.Unlock()
		h.seen <- struct{}{}
		if hold != nil {
			select {
			case <-hold:
			case <-r.Context().Done():
			}
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(h.Close)
	return h
}

func (h *hookServer) only(t *testing.T) hit {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.hits) != 1 {
		t.Fatalf("server saw %d requests, want 1", len(h.hits))
	}
	return h.hits[0]
}

// secretURL is the server URL with credentials and a token in it.
func (h *hookServer) secretURL(t *testing.T) string {
	t.Helper()
	u, err := url.Parse(h.URL + "/hook?token=" + hookToken)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(hookUser, hookPass)
	return u.String()
}

func hookCfg(hookURL string) config.Notify {
	return config.Notify{Kind: config.NotifyWebhook, WebhookURL: hookURL, UIURL: uiURL, Prefix: prefix,
		WebhookHeader: hookHeader, WebhookHeaderEnv: hookHeaderEnv}
}

func getenv(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func newHook(t *testing.T, c config.Notify, clk clock.Clock) (notify.Notifier, *bytes.Buffer, error) {
	t.Helper()
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	n, err := notify.New(c, &fakeRunner{}, "nuc", log,
		notify.WithGetenv(getenv(map[string]string{hookHeaderEnv: hookSecret})), notify.WithClock(clk))
	return n, &buf, err
}

func noLeak(t *testing.T, where string, s string) {
	t.Helper()
	for _, secret := range []string{hookSecret, hookUser, hookPass, hookToken} {
		if strings.Contains(s, secret) {
			t.Errorf("secret %q leaked into %s: %q", secret, where, s)
		}
	}
}

func TestWebhook(t *testing.T) {
	ctx := context.Background()
	note := notify.Note{Project: project, TaskID: taskID, Text: "needs you"}
	t.Run("OA-19_delivered_with_prefix_link_and_header", func(t *testing.T) {
		srv := newHookServer(t, http.StatusNoContent, nil)
		n, buf, err := newHook(t, hookCfg(srv.secretURL(t)), clock.NewManual(time.Unix(0, 0)))
		if err != nil {
			t.Fatal(err)
		}
		if err := n.Notify(ctx, note); err != nil {
			t.Fatal(err)
		}
		got := srv.only(t)
		if got.method != http.MethodPost || got.header.Get("Content-Type") != "application/json" {
			t.Errorf("method %s, content type %q", got.method, got.header.Get("Content-Type"))
		}
		if got.header.Get(hookHeader) != hookSecret {
			t.Errorf("header %s = %q, want the env value", hookHeader, got.header.Get(hookHeader))
		}
		if got.user != hookUser || got.pass != hookPass {
			t.Errorf("basic auth = %q:%q, want the URL credentials", got.user, got.pass)
		}
		var body struct{ Text string }
		if err := json.Unmarshal([]byte(got.body), &body); err != nil {
			t.Fatalf("body %q is not JSON: %v", got.body, err)
		}
		if want := "[nuc/fanin] needs you " + uiURL + "/#/task/t-42"; body.Text != want {
			t.Errorf("text = %q, want %q", body.Text, want)
		}
		noLeak(t, "the log", buf.String())
		if !strings.Contains(buf.String(), "notify: webhook sent") {
			t.Errorf("log lacks the sent line: %s", buf.String())
		}
	})
	t.Run("OA-19_template_fields_are_json_escaped", func(t *testing.T) {
		srv := newHookServer(t, http.StatusOK, nil)
		c := hookCfg(srv.URL)
		c.WebhookBody = `{"title":"{{.Project}}","task":"{{.TaskID}}","body":"{{.Text}}","link":"{{.Link}}","all":"{{.Message}}"}`
		n, _, err := newHook(t, c, clock.NewManual(time.Unix(0, 0)))
		if err != nil {
			t.Fatal(err)
		}
		if err := n.Notify(ctx, notify.Note{Project: project, TaskID: taskID, Text: "say \"hi\"\nnow \\ done"}); err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		if err := json.Unmarshal([]byte(srv.only(t).body), &got); err != nil {
			t.Fatalf("body is not JSON: %v", err)
		}
		want := map[string]string{"title": project, "task": taskID, "body": "say \"hi\"\nnow \\ done",
			"link": uiURL + "/#/task/t-42", "all": "[nuc/fanin] say \"hi\"\nnow \\ done " + uiURL + "/#/task/t-42"}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("body fields (-want +got):\n%s", diff)
		}
	})
	t.Run("OA-19_message_is_cut_to_the_limit", func(t *testing.T) {
		srv := newHookServer(t, http.StatusOK, nil)
		n, _, err := newHook(t, hookCfg(srv.URL), clock.NewManual(time.Unix(0, 0)))
		if err != nil {
			t.Fatal(err)
		}
		if err := n.Notify(ctx, notify.Note{TaskID: taskID, Text: strings.Repeat("ä", 2*notify.MaxChars)}); err != nil {
			t.Fatal(err)
		}
		var body struct{ Text string }
		if err := json.Unmarshal([]byte(srv.only(t).body), &body); err != nil {
			t.Fatal(err)
		}
		if n := utf8.RuneCountInString(body.Text); n != notify.MaxChars {
			t.Errorf("message is %d chars, want %d", n, notify.MaxChars)
		}
		if !strings.HasSuffix(body.Text, "/#/task/t-42") || !strings.Contains(body.Text, "…") {
			t.Errorf("message %q lost its link or its ellipsis", body.Text)
		}
	})
	t.Run("OA-19_no_header_when_none_configured", func(t *testing.T) {
		srv := newHookServer(t, http.StatusOK, nil)
		c := hookCfg(srv.URL)
		c.WebhookHeader, c.WebhookHeaderEnv = "", ""
		n, _, err := newHook(t, c, clock.NewManual(time.Unix(0, 0)))
		if err != nil {
			t.Fatal(err)
		}
		if err := n.Notify(ctx, note); err != nil {
			t.Fatal(err)
		}
		if v := srv.only(t).header.Get(hookHeader); v != "" {
			t.Errorf("header %s = %q, want none", hookHeader, v)
		}
	})
	t.Run("OA-19_non_2xx_is_ErrSend_naming_the_status_only", func(t *testing.T) {
		srv := newHookServer(t, http.StatusInternalServerError, nil)
		n, buf, err := newHook(t, hookCfg(srv.secretURL(t)), clock.NewManual(time.Unix(0, 0)))
		if err != nil {
			t.Fatal(err)
		}
		err = n.Notify(ctx, note)
		if !errors.Is(err, notify.ErrSend) || !strings.Contains(err.Error(), "500") {
			t.Fatalf("err = %v, want ErrSend naming 500", err)
		}
		noLeak(t, "the error", err.Error())
		noLeak(t, "the log", buf.String())
	})
	t.Run("OA-19_unreachable_server_is_ErrSend_without_the_url", func(t *testing.T) {
		srv := newHookServer(t, http.StatusOK, nil)
		hookURL := srv.secretURL(t)
		srv.Close()
		n, buf, err := newHook(t, hookCfg(hookURL), clock.NewManual(time.Unix(0, 0)))
		if err != nil {
			t.Fatal(err)
		}
		err = n.Notify(ctx, note)
		if !errors.Is(err, notify.ErrSend) {
			t.Fatalf("err = %v, want ErrSend", err)
		}
		noLeak(t, "the error", err.Error())
		noLeak(t, "the log", buf.String())
		if strings.Contains(err.Error(), "127.0.0.1") {
			t.Errorf("error %q names the host", err)
		}
	})
	t.Run("OA-19_timeout_is_ErrSend", func(t *testing.T) {
		hold := make(chan struct{})
		defer close(hold)
		srv := newHookServer(t, http.StatusOK, hold)
		clk := clock.NewManual(time.Unix(0, 0))
		n, buf, err := newHook(t, hookCfg(srv.secretURL(t)), clk)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- n.Notify(ctx, note) }()
		<-srv.seen
		clk.Advance(notify.WebhookTimeout)
		err = <-done
		if !errors.Is(err, notify.ErrSend) || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("err = %v, want ErrSend timed out", err)
		}
		noLeak(t, "the error", err.Error())
		noLeak(t, "the log", buf.String())
	})
	t.Run("OA-19_canceled_context_is_ErrSend", func(t *testing.T) {
		hold := make(chan struct{})
		defer close(hold)
		srv := newHookServer(t, http.StatusOK, hold)
		n, _, err := newHook(t, hookCfg(srv.URL), clock.NewManual(time.Unix(0, 0)))
		if err != nil {
			t.Fatal(err)
		}
		cctx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- n.Notify(cctx, note) }()
		<-srv.seen
		cancel()
		if err := <-done; !errors.Is(err, notify.ErrSend) {
			t.Fatalf("err = %v, want ErrSend", err)
		}
	})
	t.Run("OA-19_foreign_recipient_sends_nothing", func(t *testing.T) {
		srv := newHookServer(t, http.StatusOK, nil)
		n, _, err := newHook(t, hookCfg(srv.URL), clock.NewManual(time.Unix(0, 0)))
		if err != nil {
			t.Fatal(err)
		}
		if err := n.Notify(ctx, notify.Note{TaskID: taskID, Text: "x", To: foreign}); !errors.Is(err, notify.ErrForeignRecipient) {
			t.Fatalf("err = %v, want ErrForeignRecipient", err)
		}
		if len(srv.hits) != 0 {
			t.Errorf("server saw %d requests, want 0", len(srv.hits))
		}
	})
}

func TestWebhookStart(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	t.Run("OA-19_missing_header_env_is_refused_at_start", func(t *testing.T) {
		_, err := notify.New(hookCfg("http://127.0.0.1:1/hook"), &fakeRunner{}, "nuc", log,
			notify.WithGetenv(getenv(nil)))
		if !errors.Is(err, notify.ErrWebhookEnv) || !strings.Contains(err.Error(), hookHeaderEnv) {
			t.Errorf("err = %v, want ErrWebhookEnv naming %s", err, hookHeaderEnv)
		}
	})
	t.Run("OA-19_bad_url_is_refused_without_echoing_it", func(t *testing.T) {
		for _, u := range []string{"ftp://u:" + hookPass + "@h/x", "://" + hookPass, ""} {
			_, err := notify.New(hookCfg(u), &fakeRunner{}, "nuc", log, notify.WithGetenv(getenv(map[string]string{hookHeaderEnv: "v"})))
			if !errors.Is(err, notify.ErrWebhookURL) {
				t.Errorf("url %q: err = %v, want ErrWebhookURL", u, err)
				continue
			}
			noLeak(t, "the error", err.Error())
		}
	})
	t.Run("OA-19_bad_body_template_is_refused", func(t *testing.T) {
		for name, body := range map[string]string{"syntax": `{"a":"{{.Text"}`, "unknown_field": `{"a":"{{.Nope}}"}`, "not_json": `text={{.Text}}`} {
			c := hookCfg("http://127.0.0.1:1/hook")
			c.WebhookBody = body
			_, err := notify.New(c, &fakeRunner{}, "nuc", log, notify.WithGetenv(getenv(map[string]string{hookHeaderEnv: "v"})))
			if !errors.Is(err, notify.ErrWebhookBody) {
				t.Errorf("%s: err = %v, want ErrWebhookBody", name, err)
			}
		}
	})
	t.Run("OA-19_kind_webhook_builds_a_webhook", func(t *testing.T) {
		n, err := notify.New(hookCfg("http://127.0.0.1:1/hook"), &fakeRunner{}, "nuc", log,
			notify.WithGetenv(getenv(map[string]string{hookHeaderEnv: "v"})))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := n.(*notify.Webhook); !ok {
			t.Errorf("New = %T, want *notify.Webhook", n)
		}
	})
}
