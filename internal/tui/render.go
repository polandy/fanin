package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Terminal geometry: below minWidth the TUI only asks for more room; from boxedWidth areas get frames.
const (
	minWidth   = 44
	boxedWidth = 80
	// chromeRows are the header, the area's two edge lines, the message line and the key line.
	chromeRows = 5
)

const (
	clockShort = "15:04"
	clockLong  = "15:04:05"
)

// View renders the screen: exactly height rows, none wider than width.
func (m Model) View() string {
	return strings.Join(m.Lines(), "\n")
}

// Lines is the screen as rows.
func (m Model) Lines() []string {
	var rows []string
	if m.width < minWidth {
		rows = m.tooNarrow()
	} else {
		rows = m.screen()
	}
	for len(rows) < m.height {
		rows = append(rows, "")
	}
	return rows[:max(m.height, 0)]
}

func (m Model) tooNarrow() []string {
	g := m.opts.Glyphs
	return []string{
		ansi.Truncate(fmt.Sprintf("terminal too narrow (min %d)", minWidth), m.width, g.Ellipsis),
		ansi.Truncate(" q quits "+g.Sep+" widen the terminal", m.width, g.Ellipsis),
	}
}

func (m Model) boxed() bool { return m.width >= boxedWidth }

func (m Model) screen() []string {
	g, p := m.opts.Glyphs, m.opts.Palette
	title, body, keys := m.content()
	rows := max(m.height-chromeRows, 0)
	for len(body) < rows {
		body = append(body, "")
	}
	f := Frame{Title: title, Focused: true, Width: m.width, Boxed: m.boxed(), Glyphs: g,
		Accent: func(s string) string { return p.Paint(Accent, s) }}
	out := []string{m.header()}
	out = append(out, f.Render(body[:rows])...)
	if !f.Boxed {
		out = append(out, strings.Repeat(g.Light.H, m.width))
	}
	return append(out, m.messageLine(), m.keyLine(keys))
}

// content returns the area title, its body and the key hints of the current view or sheet.
func (m Model) content() (title string, body, keys []string) {
	if m.sheet == sheetViews {
		return "Views", m.viewsSheet(), []string{"1-6 choose", "b back", "? help"}
	}
	g := m.opts.Glyphs
	switch m.view {
	case ViewHelp:
		return "Keys", helpBody(), []string{"v views", "b back", "q quit"}
	case ViewErrors:
		return "Errors", []string{" No errors in this session."}, listKeys
	case ViewBoard:
		return m.filtered("Tasks by stage"), []string{noData}, listKeys
	case ViewPipeline:
		return m.filtered("Pipeline"), []string{noData}, listKeys
	case ViewHosts:
		return "Hosts", []string{noData}, listKeys
	default:
		return m.filtered("Inbox"), []string{" Nothing needs you " + g.Sep + " no data yet."}, listKeys
	}
}

const noData = " No data yet."

var listKeys = []string{"v views", "? help", "q quit"}

func (m Model) filtered(title string) string {
	if m.opts.Project == "" {
		return title
	}
	return title + " " + m.opts.Glyphs.Sep + " " + m.opts.Project
}

func viewTitle(v View) string {
	return [...]string{"Inbox", "Board", "Pipeline", "Hosts", "Errors", "Help"}[v]
}

func (m Model) viewsSheet() []string {
	p := m.opts.Palette
	desc := [...]string{"what needs you", "by stage", "by project", "workers and slots", "this session", "keys"}
	var out []string
	for i, d := range desc {
		out = append(out, fmt.Sprintf("  %s  %-9s %s", p.Paint(Accent, fmt.Sprint(i+1)), viewTitle(View(i)), d))
	}
	out = append(out, "  "+p.Paint(Accent, keyBack)+"  Back", "", " Current: "+viewTitle(m.view))
	return out
}

func helpBody() []string {
	return []string{
		" j k      move",
		" Enter    open · expand · collapse",
		" b        back · close",
		" v        views, then 1-6",
		" ?        this help",
		" q        quit",
		"",
		" One lowercase key, a digit or Enter.",
		" Nothing needs Shift, Ctrl, Alt or F-keys.",
	}
}

// header is line 1: the view on the left, the connection on the right, both Waiting grey.
func (m Model) header() string {
	p := m.opts.Palette
	name := viewTitle(m.view)
	if m.sheet == sheetViews {
		name = "Views"
	}
	left := " " + name
	if m.boxed() {
		left = " fanin " + m.opts.Glyphs.Sep + " " + name
	}
	icon, text, level := m.linkText()
	right := icon + " " + text + " "
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		left = ansi.Truncate(left, max(m.width-lipgloss.Width(right)-1, 0), m.opts.Glyphs.Ellipsis)
		gap = max(m.width-lipgloss.Width(left)-lipgloss.Width(right), 1)
	}
	return p.Paint(Waiting, left) + strings.Repeat(" ", gap) + p.Paint(level, icon+" "+text) + " "
}

func (m Model) clockText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	if m.boxed() {
		return t.Format(clockLong)
	}
	return t.Format(clockShort)
}

// linkText returns the connection's icon, text and meaning for the current width.
func (m Model) linkText() (icon, text string, level Meaning) {
	g, l := m.opts.Glyphs, m.link
	sep := " " + g.Sep + " "
	join := func(parts ...string) string {
		var keep []string
		for _, s := range parts {
			if s != "" {
				keep = append(keep, s)
			}
		}
		return strings.Join(keep, sep)
	}
	last := m.clockText(l.LastData)
	switch l.State {
	case LinkLive:
		return g.Live, strings.TrimSpace("live " + last), Done
	case LinkReconnecting:
		wait := ""
		if l.Backoff > 0 {
			wait = fmt.Sprintf("%d s", int(l.Backoff.Seconds()))
		}
		if !m.boxed() {
			return g.Reconnecting, strings.TrimSpace("reconnecting " + wait), Attention
		}
		try := ""
		if l.Attempt > 0 {
			try = fmt.Sprintf("try %d", l.Attempt)
			if wait != "" {
				try += " in " + wait
			}
		}
		return g.Reconnecting, join("reconnecting", try, labelled("last data", last)), Attention
	case LinkOffline:
		if !m.boxed() {
			return g.Offline, strings.TrimSpace("offline " + m.clockText(l.Since)), Error
		}
		return g.Offline, join(strings.TrimSpace("offline since "+m.clockText(l.Since)), labelled("last data", last)), Error
	default:
		return g.Queued, "loading", Waiting
	}
}

func labelled(label, v string) string {
	if v == "" {
		return ""
	}
	return label + " " + v
}

// messageLine is the second to last row: the icon and first word in the message's colour.
func (m Model) messageLine() string {
	msg := m.msg
	if msg.Text == "" {
		return ""
	}
	first, rest, _ := strings.Cut(msg.Text, " ")
	if rest != "" {
		rest = " " + rest
	}
	line := " " + m.opts.Palette.Paint(msg.Level, msg.Icon+" "+first) + rest
	return ansi.Truncate(line, m.width, m.opts.Glyphs.Ellipsis)
}

// keyLine is the last row in Waiting grey; wide terminals get more air between hints.
func (m Model) keyLine(keys []string) string {
	gap := "  "
	if m.boxed() {
		gap = "   "
	}
	return ansi.Truncate(m.opts.Palette.Paint(Waiting, " "+strings.Join(keys, gap)), m.width, m.opts.Glyphs.Ellipsis)
}
