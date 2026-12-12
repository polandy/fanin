// Package tui is the terminal client of fanin: Bubble Tea model, sheets, frames and palette.
package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/polandy/fanin/internal/clock"
)

// View is one of the screens reachable from the views sheet.
type View int

// The views in the order of the views sheet; Inbox is the zero value and the start view.
const (
	ViewInbox View = iota
	ViewBoard
	ViewPipeline
	ViewHosts
	ViewErrors
	ViewHelp
)

var viewNames = [...]string{"inbox", "board", "pipeline", "hosts", "errors", "help"}

// String returns the lowercase name that --view takes.
func (v View) String() string { return viewNames[v] }

// ViewNames lists the names --view accepts.
func ViewNames() []string { return viewNames[:] }

// ParseView maps a --view value to its view; an empty value is the Inbox.
func ParseView(s string) (View, error) {
	if s == "" {
		return ViewInbox, nil
	}
	for i, n := range viewNames {
		if n == s {
			return View(i), nil
		}
	}
	return ViewInbox, fmt.Errorf("tui: unknown view %q; use one of %s", s, strings.Join(viewNames[:], ", "))
}

// LinkState is the connection shown on the right of the header.
type LinkState int

// The header's connection states; Loading is the state before any feed answered.
const (
	LinkLoading LinkState = iota
	LinkLive
	LinkReconnecting
	LinkOffline
)

// LinkMsg reports the connection to the model.
type LinkMsg struct {
	State    LinkState
	Attempt  int
	Backoff  time.Duration
	Since    time.Time
	LastData time.Time
}

// Message is the line second to last; it stays until the next message or `b`.
type Message struct {
	Level Meaning
	Icon  string
	Text  string
}

// MessageMsg replaces the message line.
type MessageMsg Message

// Options configure a Model; the zero value is the Inbox at 80x24 with Unicode glyphs and no colour.
type Options struct {
	View    View
	Project string
	Width   int
	Height  int
	Glyphs  Glyphs
	Palette Palette
	Clock   clock.Clock
}

// Defaults of a terminal that has not reported its size.
const (
	defaultWidth  = 80
	defaultHeight = 24
)

type sheet int

const (
	sheetNone sheet = iota
	sheetViews
)

// Model is the Bubble Tea model.
type Model struct {
	opts   Options
	view   View
	back   View
	sheet  sheet
	width  int
	height int
	link   LinkMsg
	msg    Message
	quit   bool
}

// New returns a model on the view and sizes of o.
func New(o Options) Model {
	if o.Glyphs == (Glyphs{}) {
		o.Glyphs = UnicodeGlyphs()
	}
	if o.Palette == (Palette{}) {
		o.Palette = ASCIIPalette()
	}
	if o.Clock == nil {
		o.Clock = clock.Real{}
	}
	m := Model{opts: o, view: o.View, back: o.View, width: o.Width, height: o.Height}
	if m.width == 0 {
		m.width = defaultWidth
	}
	if m.height == 0 {
		m.height = defaultHeight
	}
	return m
}

// Init starts nothing; the feed arrives with a later slice.
func (m Model) Init() tea.Cmd { return nil }

// Quit reports whether the owner pressed q.
func (m Model) Quit() bool { return m.quit }

// Update applies one message.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case LinkMsg:
		if msg.State == LinkLive && msg.LastData.IsZero() {
			msg.LastData = m.opts.Clock.Now()
		}
		m.link = msg
	case MessageMsg:
		m.msg = Message(msg)
	case tea.KeyMsg:
		return m.key(keyName(msg))
	}
	return m, nil
}

// Keys the model reacts to, after keyName folded the aliases.
const (
	keyBack  = "b"
	keyDown  = "j"
	keyUp    = "k"
	keyEnter = "enter"
	keyQuit  = "q"
	keyViews = "v"
	keyHelp  = "?"
)

// keyName reduces a key to its one lowercase letter, digit or name; Esc and the arrows are silent aliases.
func keyName(k tea.KeyMsg) string {
	switch k.Type {
	case tea.KeyEsc:
		return keyBack
	case tea.KeyUp:
		return keyUp
	case tea.KeyDown:
		return keyDown
	case tea.KeyEnter:
		return keyEnter
	case tea.KeyCtrlC:
		return keyQuit
	case tea.KeyRunes:
		if len(k.Runes) == 1 {
			return string(k.Runes)
		}
	}
	return ""
}

func (m Model) key(k string) (tea.Model, tea.Cmd) {
	if k == keyQuit {
		m.quit = true
		return m, tea.Quit
	}
	if m.sheet == sheetViews {
		return m.viewsSheetKey(k), nil
	}
	switch k {
	case keyViews:
		m.sheet = sheetViews
	case keyHelp:
		m.openView(ViewHelp)
	case keyBack:
		if m.view == ViewHelp {
			m.view = m.back
		}
		m.msg = Message{}
	}
	return m, nil
}

func (m Model) viewsSheetKey(k string) Model {
	switch {
	case k == keyBack:
		m.sheet = sheetNone
		m.msg = Message{}
	case k == keyHelp:
		m.sheet = sheetNone
		m.openView(ViewHelp)
	case len(k) == 1 && k[0] >= '1' && k[0] <= byte('0'+len(viewNames)):
		m.sheet = sheetNone
		m.openView(View(k[0] - '1'))
	default:
		m.msg = Message{Level: Attention, Icon: m.opts.Glyphs.Warn, Text: "not in this sheet " + m.opts.Glyphs.Sep + " b closes"}
	}
	return m
}

// openView switches to v and remembers where Help returns to.
func (m *Model) openView(v View) {
	if v == ViewHelp && m.view != ViewHelp {
		m.back = m.view
	}
	m.view = v
}
