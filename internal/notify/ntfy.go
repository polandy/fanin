package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
)

// NtfyTimeout bounds one publish.
const NtfyTimeout = 10 * time.Second

// ntfy priorities: 5 is max, 3 default, 2 low.
const (
	ntfyHigh    = 5
	ntfyDefault = 3
	ntfyLow     = 2
)

const headerAuthorization = "Authorization"

// Errors of the ntfy adapter, all at start; none repeats the URL or the token.
var (
	// ErrNtfyURL is an ntfy_url that is not an http or https URL with a host, or an ntfy_topic that is empty.
	ErrNtfyURL = errors.New("notify: invalid ntfy_url or ntfy_topic")
	// ErrNtfyEnv is an ntfy_token_env that names an empty or unset variable.
	ErrNtfyEnv = errors.New("notify: ntfy token variable is empty")
)

// NtfyConfig configures the ntfy adapter.
type NtfyConfig struct {
	// URL is the ntfy server; it may hold credentials.
	URL string
	// Topic receives every message.
	Topic string
	// TokenEnv names the variable that holds the access token; empty means an open topic.
	TokenEnv string
	// Prefix leads the title.
	Prefix string
	// UIURL is the base URL of the web UI; the click URL is its task page.
	UIURL string
}

// Ntfy publishes each note to an ntfy topic as one message that opens the task page when tapped.
type Ntfy struct {
	cfg    NtfyConfig
	token  string
	client *http.Client
	clock  clock.Clock
	log    *slog.Logger
}

// NewNtfy validates cfg and returns an Ntfy; log may be nil. A bad URL or an empty token variable is refused here.
func NewNtfy(cfg NtfyConfig, log *slog.Logger, opts ...Option) (*Ntfy, error) {
	if log == nil {
		log = slog.Default()
	}
	o := newOptions(opts)
	if u, err := url.Parse(cfg.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || cfg.Topic == "" {
		return nil, fmt.Errorf("%w: notify.ntfy_url must be an http:// or https:// URL with a host and notify.ntfy_topic must be set (the URL is not repeated)", ErrNtfyURL)
	}
	n := &Ntfy{cfg: cfg, clock: o.clock, log: log, client: &http.Client{CheckRedirect: noRedirect}}
	if cfg.TokenEnv != "" {
		if n.token = o.getenv(cfg.TokenEnv); n.token == "" {
			return nil, fmt.Errorf("%w: $%s is empty; export the ntfy access token there (notify.ntfy_token_env)", ErrNtfyEnv, cfg.TokenEnv)
		}
	}
	return n, nil
}

// ntfyMessage is the JSON publish body; it has no actions, so no button can carry a token.
type ntfyMessage struct {
	Topic    string `json:"topic"`
	Title    string `json:"title"`
	Message  string `json:"message"`
	Priority int    `json:"priority"`
	Click    string `json:"click"`
}

// Notify publishes n once; the URL and the token never reach an error or the log.
func (n *Ntfy) Notify(ctx context.Context, note Note) error {
	if note.To != "" {
		return fmt.Errorf("%w: ntfy notes go only to the configured topic; leave Note.To empty", ErrForeignRecipient)
	}
	body, err := json.Marshal(n.message(note))
	if err != nil {
		return fmt.Errorf("%w: project %q task %q: encode: %w", ErrSend, note.Project, note.TaskID, err)
	}
	var h map[string]string
	if n.token != "" {
		h = map[string]string{headerAuthorization: "Bearer " + n.token}
	}
	if err := postJSON(ctx, n.client, n.clock, n.log, n.cfg.URL, body, NtfyTimeout, h); err != nil {
		return fmt.Errorf("%w: project %q task %q: %w; check notify.ntfy_url and the ntfy server", ErrSend, note.Project, note.TaskID, err)
	}
	n.log.InfoContext(ctx, "notify: ntfy sent", "project", note.Project, "task_id", note.TaskID, "priority", note.Priority)
	return nil
}

func (n *Ntfy) message(note Note) ntfyMessage {
	text := forge.Redact(forge.DefaultScrubber().Scrub(note.Text))
	head := note.Project
	if note.TaskID != "" {
		head += " " + string(note.TaskID)
	}
	msg := head + ": " + text
	if utf8.RuneCountInString(msg) > MaxChars {
		msg = string([]rune(msg)[:MaxChars-1]) + ellipsis
	}
	click := strings.TrimRight(n.cfg.UIURL, "/") + "/"
	if note.TaskID != "" {
		click = strings.TrimRight(n.cfg.UIURL, "/") + TaskPath + url.PathEscape(string(note.TaskID))
	}
	return ntfyMessage{Topic: n.cfg.Topic, Title: n.cfg.Prefix + " " + note.Project, Message: msg,
		Priority: ntfyPriority(note.Priority), Click: click}
}

func ntfyPriority(p Priority) int {
	switch p {
	case PriorityHigh:
		return ntfyHigh
	case PriorityLow:
		return ntfyLow
	}
	return ntfyDefault
}
