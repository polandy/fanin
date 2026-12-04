// Package notify is the push channel: a short note to the owner when something needs them (spec: docs/dev/spec/notify.md).
package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// MaxChars is the longest message an adapter sends, prefix and link included (see SCENARIOS OA-7).
const MaxChars = 600

// Kinds of adapter, as named in the config.
const (
	KindLog     = "log"
	KindSignal  = "signal"
	KindWebhook = "webhook"
	KindNtfy    = "ntfy"
)

// Errors of the push channel.
var (
	// ErrKind is an adapter kind the config names but fanin does not have.
	ErrKind = errors.New("notify: unknown kind")
	// ErrForeignRecipient is a note addressed to anyone but the owner's own number; nothing was sent.
	ErrForeignRecipient = errors.New("notify: foreign recipient")
	// ErrSend is a failed send; the message names the exit code or HTTP status, never the number, URL or header.
	ErrSend = errors.New("notify: send failed")
)

// Note is one message to the owner.
type Note struct {
	Project string
	TaskID  model.TaskID
	// Text stands on its own; the adapter adds prefix and link.
	Text string
	// To is the recipient; empty means the owner's own number. Anything else is ErrForeignRecipient.
	To string
	// Priority ranks the note; the zero value is the default one.
	Priority Priority
	// Key names the open item the note is about and State its state; a queue sends the same Key and State once.
	// An empty Key is never deduplicated.
	Key, State string
}

// Priority ranks a note for the channel.
type Priority int

// Priorities: the zero value is PriorityDefault.
const (
	PriorityDefault Priority = iota
	PriorityLow
	PriorityHigh
)

// Notifier delivers a note to the owner.
type Notifier interface {
	Notify(ctx context.Context, n Note) error
}

// Log is the default adapter: it only writes the note to the log.
type Log struct{ log *slog.Logger }

// NewLog returns a Log notifier; log may be nil.
func NewLog(log *slog.Logger) *Log {
	if log == nil {
		log = slog.Default()
	}
	return &Log{log: log}
}

// Notify logs n with its project and task.
func (l *Log) Notify(ctx context.Context, n Note) error {
	l.log.InfoContext(ctx, "notify: owner note", "project", n.Project, "task_id", n.TaskID, "text", n.Text)
	return nil
}

// DefaultPrefix is the prefix when the config sets none: "[<host>/fanin]".
func DefaultPrefix(host string) string { return "[" + host + "/fanin]" }

// New builds the adapter the config names; host is this machine's name for the default prefix.
func New(c config.Notify, r runtime.Runner, host string, log *slog.Logger, opts ...Option) (Notifier, error) {
	switch c.Kind {
	case KindLog, "":
		return NewLog(log), nil
	case KindSignal:
		return NewSignal(r, SignalConfig{CLI: c.SignalCLI, Number: c.SignalNumber, Prefix: prefixOr(c.Prefix, host), UIURL: c.UIURL}, log), nil
	case KindWebhook:
		return NewWebhook(WebhookConfig{URL: c.WebhookURL, Body: c.WebhookBody, Header: c.WebhookHeader,
			HeaderEnv: c.WebhookHeaderEnv, Prefix: prefixOr(c.Prefix, host), UIURL: c.UIURL}, log, opts...)
	case KindNtfy:
		n, err := NewNtfy(NtfyConfig{URL: c.NtfyURL, Topic: c.NtfyTopic, TokenEnv: c.NtfyTokenEnv,
			Prefix: prefixOr(c.Prefix, host), UIURL: c.UIURL}, log, opts...)
		if err != nil {
			return nil, err
		}
		return NewQueue(n, log, opts...), nil
	}
	return nil, fmt.Errorf("%w: notify.kind %q; use %q, %q, %q or %q", ErrKind, c.Kind, KindLog, KindSignal, KindWebhook, KindNtfy)
}

func prefixOr(prefix, host string) string {
	if prefix == "" {
		return DefaultPrefix(host)
	}
	return prefix
}

// Option sets a dependency of an adapter that needs one.
type Option func(*options)

type options struct {
	getenv func(string) string
	clock  clock.Clock
}

// WithGetenv reads environment variables through f instead of the process environment.
func WithGetenv(f func(string) string) Option { return func(o *options) { o.getenv = f } }

// WithClock times a send with c instead of the wall clock.
func WithClock(c clock.Clock) Option { return func(o *options) { o.clock = c } }

func newOptions(opts []Option) options {
	o := options{getenv: os.Getenv, clock: clock.Real{}}
	for _, f := range opts {
		f(&o)
	}
	return o
}

// message is one composed note: Message is what a plain-text adapter sends.
type message struct {
	Message, Text, Link, Prefix string
}

// compose builds "<prefix> <text> <link>", cutting the text so the whole is at most MaxChars.
func compose(prefix, uiURL string, n Note) message {
	link := strings.TrimRight(uiURL, "/") + taskPath + url.PathEscape(string(n.TaskID))
	head := prefix + " "
	tail := " " + link
	room := MaxChars - utf8.RuneCountInString(head) - utf8.RuneCountInString(tail)
	text := n.Text
	if utf8.RuneCountInString(text) > room {
		text = string([]rune(text)[:max(room-1, 0)]) + ellipsis
	}
	return message{Message: head + text + tail, Text: text, Link: link, Prefix: prefix}
}
