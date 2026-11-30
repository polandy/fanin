package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"text/template"
	"time"
	"unicode/utf8"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/safego"
)

// WebhookTimeout bounds one send.
const WebhookTimeout = 10 * time.Second

// Request header and media type of a webhook post.
const (
	headerContentType = "Content-Type"
	mediaJSON         = "application/json"
)

// maxDrain bounds how much of an answer is read before the connection is reused.
const maxDrain = 1 << 16

// DefaultWebhookBody is the body template when the config sets none.
const DefaultWebhookBody = `{"text":"{{.Message}}"}`

// Errors of the webhook adapter, all at start; none repeats the URL or the header value.
var (
	// ErrWebhookURL is a webhook_url that is not an http or https URL with a host.
	ErrWebhookURL = errors.New("notify: invalid webhook_url")
	// ErrWebhookBody is a webhook_body that does not parse, names an unknown field or renders no JSON.
	ErrWebhookBody = errors.New("notify: invalid webhook_body")
	// ErrWebhookEnv is a webhook_header_env that names an empty or unset variable.
	ErrWebhookEnv = errors.New("notify: webhook header variable is empty")
)

// WebhookConfig configures the webhook adapter.
type WebhookConfig struct {
	// URL receives every note as a POST; it may hold credentials.
	URL string
	// Body is the JSON body template; empty means DefaultWebhookBody.
	Body string
	// Header and HeaderEnv name an extra request header and the variable that holds its value; both or neither.
	Header, HeaderEnv string
	// Prefix starts every message.
	Prefix string
	// UIURL is the base URL of the web UI.
	UIURL string
}

// Webhook POSTs each note to a configured URL.
type Webhook struct {
	cfg         WebhookConfig
	body        *template.Template
	headerValue string
	client      *http.Client
	clock       clock.Clock
	log         *slog.Logger
}

// NewWebhook validates cfg and returns a Webhook; log may be nil. A missing header variable, a bad URL or a bad
// template is refused here, so a daemon does not start with a channel that cannot send.
func NewWebhook(cfg WebhookConfig, log *slog.Logger, opts ...Option) (*Webhook, error) {
	if log == nil {
		log = slog.Default()
	}
	o := newOptions(opts)
	if u, err := url.Parse(cfg.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%w: notify.webhook_url must be an http:// or https:// URL with a host (the value is not repeated)", ErrWebhookURL)
	}
	w := &Webhook{cfg: cfg, clock: o.clock, log: log, client: &http.Client{
		// A redirect is a non-2xx answer: the header and credentials go to the configured URL only.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	if cfg.HeaderEnv != "" {
		if cfg.Header == "" {
			return nil, fmt.Errorf("%w: notify.webhook_header_env is set without notify.webhook_header; name the header", ErrWebhookEnv)
		}
		if w.headerValue = o.getenv(cfg.HeaderEnv); w.headerValue == "" {
			return nil, fmt.Errorf("%w: $%s is empty; export the %s value there (notify.webhook_header_env)", ErrWebhookEnv, cfg.HeaderEnv, cfg.Header)
		}
	}
	body := cfg.Body
	if body == "" {
		body = DefaultWebhookBody
	}
	t, err := template.New("webhook_body").Parse(body)
	if err != nil {
		return nil, fmt.Errorf("%w: %w; fix notify.webhook_body", ErrWebhookBody, err)
	}
	w.body = t
	if _, err := w.render(Note{Project: "p", TaskID: "t", Text: "x"}); err != nil {
		return nil, err
	}
	return w, nil
}

// Notify POSTs n; the URL, its credentials and the header value never reach an error or the log.
func (w *Webhook) Notify(ctx context.Context, n Note) error {
	if n.To != "" {
		return fmt.Errorf("%w: webhook notes go only to the configured URL; leave Note.To empty", ErrForeignRecipient)
	}
	body, err := w.render(n)
	if err != nil {
		return err
	}
	if err := w.post(ctx, body); err != nil {
		return fmt.Errorf("%w: project %q task %q: %s; check notify.webhook_url and the service behind it", ErrSend, n.Project, n.TaskID, err)
	}
	w.log.InfoContext(ctx, "notify: webhook sent", "project", n.Project, "task_id", n.TaskID,
		"chars", utf8.RuneCountInString(compose(w.cfg.Prefix, w.cfg.UIURL, n).Message))
	return nil
}

// render fills the body template with the JSON-escaped fields of n and checks the result is JSON.
func (w *Webhook) render(n Note) ([]byte, error) {
	m := compose(w.cfg.Prefix, w.cfg.UIURL, n)
	data := map[string]string{"Message": m.Message, "Text": m.Text, "Link": m.Link, "Prefix": m.Prefix,
		"Project": n.Project, "TaskID": string(n.TaskID)}
	for k, v := range data {
		data[k] = jsonEscape(v)
	}
	var buf bytes.Buffer
	if err := w.body.Option("missingkey=error").Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("%w: %w; the fields are Message, Text, Link, Prefix, Project and TaskID", ErrWebhookBody, err)
	}
	if !json.Valid(buf.Bytes()) {
		return nil, fmt.Errorf("%w: the body does not render JSON; put each field inside a JSON string", ErrWebhookBody)
	}
	return buf.Bytes(), nil
}

// jsonEscape returns s as the inside of a JSON string.
func jsonEscape(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(buf.String(), `"`), "\"\n")
}

// post sends body once; the returned error names a status or a cause class, nothing from the URL.
func (w *Webhook) post(ctx context.Context, body []byte) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var timedOut atomic.Bool
	timer := w.clock.After(WebhookTimeout)
	safego.Go(ctx, w.log, func(ctx context.Context) {
		select {
		case <-timer:
			timedOut.Store(true)
			cancel()
		case <-ctx.Done():
		}
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return errors.New("the request could not be built")
	}
	req.Header.Set(headerContentType, mediaJSON)
	if w.cfg.Header != "" {
		req.Header.Set(w.cfg.Header, w.headerValue)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		switch {
		case timedOut.Load():
			return fmt.Errorf("timed out after %s", WebhookTimeout)
		case ctx.Err() != nil:
			return errors.New("stopped by shutdown")
		}
		return errors.New("the request failed before an answer")
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			w.log.DebugContext(ctx, "notify: webhook answer body close", "err", err)
		}
	}()
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrain)); err != nil {
		w.log.DebugContext(ctx, "notify: webhook answer body read", "err", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("answered status %d", resp.StatusCode)
	}
	return nil
}
