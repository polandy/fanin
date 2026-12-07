package tui

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/exp/teatest"
	"github.com/muesli/termenv"

	"github.com/polandy/fanin/internal/cli"
)

func update1(m Model, msg tea.Msg) Model {
	next, _ := m.Update(msg)
	return next.(Model)
}

func keyRune(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }

// see SCENARIOS TU-1
func TestTU1StartsInInboxAndQuitsAtOnce(t *testing.T) {
	m := testModel(Options{})
	if !strings.Contains(m.Lines()[0], "Inbox") {
		t.Errorf("start header %q does not name the Inbox", m.Lines()[0])
	}
	next, cmd := m.Update(keyRune('q'))
	if !next.(Model).Quit() {
		t.Error("q did not mark the model as quit")
	}
	if cmd == nil {
		t.Fatal("q returned no command; want tea.Quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Errorf("q command returned %T, want tea.QuitMsg", cmd())
	}
}

// see SCENARIOS TU-1
func TestTU1ViewFlagPicksTheStartView(t *testing.T) {
	for _, name := range ViewNames() {
		v, err := ParseView(name)
		if err != nil {
			t.Fatalf("ParseView(%q): %v", name, err)
		}
		if got := testModel(Options{View: v}).view; got != v {
			t.Errorf("--view %s starts in %v", name, got)
		}
	}
	if v, err := ParseView(""); err != nil || v != ViewInbox {
		t.Errorf("ParseView(\"\") = %v, %v; want the Inbox", v, err)
	}
	if _, err := ParseView("nope"); err == nil || !strings.Contains(err.Error(), "inbox, board") {
		t.Errorf("ParseView(nope) error %v does not list the views", err)
	}
}

// see SCENARIOS TU-1
func TestTU1QuitSmokeWithTeatest(t *testing.T) {
	tm := teatest.NewTestModel(t, testModel(Options{}), teatest.WithInitialTermSize(80, 24))
	tm.Send(keyRune('q'))
	final := tm.FinalModel(t)
	if !final.(Model).Quit() {
		t.Error("final model did not quit on q")
	}
}

// see SCENARIOS TU-2
func TestTU2NoTerminalNoStart(t *testing.T) {
	err := Run(context.Background(), RunOptions{In: bytes.NewBuffer(nil), Out: &bytes.Buffer{}, Getenv: func(string) string { return "" }})
	if !errors.Is(err, ErrNotTerminal) {
		t.Fatalf("Run without a terminal = %v, want ErrNotTerminal", err)
	}
	if !strings.Contains(err.Error(), "terminal") || !strings.Contains(err.Error(), "fanin overview") {
		t.Errorf("error %q must name the terminal and the fix", err)
	}
	if !errors.Is(err, ErrNotTerminal) || errors.Is(err, cli.ErrUsage) {
		t.Error("a missing terminal is a runtime error, not a usage error")
	}
}

// see SCENARIOS TU-21
func TestTU21KeyAliasesAndSheetKeys(t *testing.T) {
	keys := []struct {
		name string
		key  tea.KeyMsg
		want string
	}{
		{"esc is b", tea.KeyMsg{Type: tea.KeyEsc}, "b"},
		{"down is j", tea.KeyMsg{Type: tea.KeyDown}, "j"},
		{"up is k", tea.KeyMsg{Type: tea.KeyUp}, "k"},
		{"enter", tea.KeyMsg{Type: tea.KeyEnter}, "enter"},
		{"letter", keyRune('v'), "v"},
		{"function key is nothing", tea.KeyMsg{Type: tea.KeyF5}, ""},
		{"ctrl+a is nothing", tea.KeyMsg{Type: tea.KeyCtrlA}, ""},
	}
	for _, c := range keys {
		t.Run(c.name, func(t *testing.T) {
			if got := keyName(c.key); got != c.want {
				t.Errorf("keyName = %q, want %q", got, c.want)
			}
		})
	}

	m := testModel(Options{})
	m = update1(m, keyRune('v'))
	if m.sheet != sheetViews {
		t.Fatal("v did not open the views sheet")
	}
	m = update1(m, keyRune('x'))
	if m.sheet != sheetViews || !strings.Contains(m.Lines()[len(m.Lines())-2], "not in this sheet · b closes") {
		t.Errorf("a key that is no entry must keep the sheet and say so; message line %q", m.Lines()[len(m.Lines())-2])
	}
	m = update1(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.sheet != sheetNone {
		t.Error("Esc did not close the sheet like b")
	}
}

// see SCENARIOS TU-21
func TestTU21EveryViewReachableByLetterOrDigit(t *testing.T) {
	for i, name := range ViewNames() {
		t.Run(name, func(t *testing.T) {
			m := testModel(Options{})
			m = update1(m, keyRune('v'))
			m = update1(m, keyRune(rune('1'+i)))
			if m.view != View(i) || m.sheet != sheetNone {
				t.Errorf("v then %d: view %v sheet %v, want %v and no sheet", i+1, m.view, m.sheet, name)
			}
		})
	}
	m := update1(testModel(Options{View: ViewBoard}), keyRune('?'))
	if m.view != ViewHelp {
		t.Fatal("? did not open Help")
	}
	if got := update1(m, keyRune('b')); got.view != ViewBoard {
		t.Errorf("b in Help returned to %v, want Board", got.view)
	}
	if got := update1(m, tea.KeyMsg{Type: tea.KeyEsc}); got.view != ViewBoard {
		t.Errorf("Esc in Help returned to %v, want Board", got.view)
	}
}

var forbiddenKeyWords = regexp.MustCompile(`(?i)esc|ctrl\+|shift\+|alt\+|\bF\d+\b|[↑↓←→]`)

// see SCENARIOS TU-21
func TestTU21KeyLinesNameOnlyPlainKeys(t *testing.T) {
	for _, v := range []View{ViewInbox, ViewBoard, ViewPipeline, ViewHosts, ViewErrors, ViewHelp} {
		for _, sheet := range []bool{false, true} {
			m := testModel(Options{View: v, Width: 80, Height: 24})
			if sheet {
				m = update1(m, keyRune('v'))
			}
			rows := m.Lines()
			if kl := rows[len(rows)-1]; forbiddenKeyWords.MatchString(kl) {
				t.Errorf("view %v sheet %v: key line %q shows a key that needs a modifier or is an alias", v, sheet, kl)
			}
		}
	}
}

func TestMessageStaysUntilBack(t *testing.T) {
	m := testModel(Options{Width: 44, Height: 30})
	m = update1(m, MessageMsg{Level: Done, Icon: "✓", Text: "answered 341"})
	m = update1(m, keyRune('j'))
	if !strings.Contains(m.Lines()[28], "✓ answered 341") {
		t.Errorf("message line %q lost the message before b", m.Lines()[28])
	}
	m = update1(m, keyRune('b'))
	if strings.TrimSpace(m.Lines()[28]) != "" {
		t.Errorf("message line %q survived b", m.Lines()[28])
	}
}

func TestSizeMessageResizes(t *testing.T) {
	m := update1(testModel(Options{}), tea.WindowSizeMsg{Width: 44, Height: 30})
	checkGeometry(t, m.View(), size{44, 30})
}

// TestTU24SixColoursOnlyOnIconsAndWords covers TU-24: the ANSI profile emits exactly the six palette codes.
// see SCENARIOS TU-24
func TestTU24SixColoursOnlyOnIconsAndWords(t *testing.T) {
	pal := ColorProfilePalette(termenv.ANSI)
	codes := map[Meaning]string{}
	for _, mn := range Meanings {
		got := pal.Paint(mn, "x")
		codes[mn] = strings.TrimSuffix(strings.TrimPrefix(got, "\x1b["), "x\x1b[0m")
	}
	want := map[Meaning]string{Attention: "33m", Running: "34m", Waiting: "90m", Done: "32m", Error: "31m", Accent: "36m"}
	for mn, code := range want {
		if codes[mn] != code {
			t.Errorf("meaning %d paints with %q, want ANSI 16 code %q", mn, codes[mn], code)
		}
	}

	span := regexp.MustCompile(`\x1b\[(\d+)m([^\x1b]*)\x1b\[0m`)
	allowed := map[string]bool{"33": true, "34": true, "90": true, "32": true, "31": true, "36": true}
	icons := []string{"?", "✓", "▶", "◆", "◌", "‖", "⊘", "✕", "»", "●", "⚠", "━", "asks you", "need you", "your go", "loading", "live", "reconnecting", "offline", "not"}
	links := []LinkMsg{{State: LinkLoading}, {State: LinkLive}, {State: LinkReconnecting, Attempt: 2, Backoff: 4 * time.Second}, {State: LinkOffline}}
	for _, l := range links {
		for _, key := range []string{"", "v", "vx", "?"} {
			m := testModel(Options{Palette: pal, Width: 80, Height: 24})
			m = update1(m, l)
			for _, r := range key {
				m = update1(m, keyRune(r))
			}
			rows := m.Lines()
			for _, row := range rows {
				for _, s := range span.FindAllStringSubmatch(row, -1) {
					if !allowed[s[1]] {
						t.Errorf("colour code %s is not in the palette: %q", s[1], row)
					}
				}
			}
			// The header and key line are Waiting grey by rule; every other coloured span needs an icon or a word.
			for _, row := range rows[1 : len(rows)-1] {
				for _, s := range span.FindAllStringSubmatch(row, -1) {
					if !hasAny(s[2], icons) && !regexp.MustCompile(`^[0-9a-z]$`).MatchString(s[2]) {
						t.Errorf("coloured span %q holds no icon, palette word or key: %q", s[2], row)
					}
				}
			}
		}
	}
}

func hasAny(s string, subs []string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}
