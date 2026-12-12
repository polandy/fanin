package tui

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/polandy/fanin/internal/clock"
)

// updating reads the -update flag that x/exp/golden (via teatest) registers.
func updating() bool { return flag.Lookup("update").Value.String() == "true" }

// size is one golden terminal size.
type size struct{ w, h int }

var goldenSizes = []size{{44, 30}, {80, 24}, {120, 40}}

// fixedNow is the clock of every golden: 12:04:31.
func fixedNow() time.Time { return time.Date(2026, 12, 3, 12, 4, 31, 0, time.UTC) }

func testModel(o Options) Model {
	if o.Clock == nil {
		o.Clock = clock.NewManual(fixedNow())
	}
	return New(o)
}

// checkGolden compares got with testdata/<name>.golden, or rewrites it under -update.
func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if updating() {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("create golden directory: %v", err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden %s: %v", path, err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v; run go test ./internal/tui -update", path, err)
	}
	if string(want) != got {
		t.Errorf("%s differs from the screen; run go test ./internal/tui -update and review the diff\nwant:\n%s\ngot:\n%s", path, want, got)
	}
}

// checkGeometry asserts exactly h rows and no row wider than w (TU-4).
func checkGeometry(t *testing.T, screen string, s size) {
	t.Helper()
	rows := strings.Split(screen, "\n")
	if len(rows) != s.h {
		t.Errorf("screen has %d rows, want %d", len(rows), s.h)
	}
	for i, r := range rows {
		if lipgloss.Width(r) > s.w {
			t.Errorf("row %d is %d cells wide, terminal has %d: %q", i+1, lipgloss.Width(r), s.w, r)
		}
	}
}

func sizeName(s size) string {
	return strings.Join([]string{itoa(s.w), itoa(s.h)}, "x")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// TestTU4ViewsMatchGoldens covers TU-4: every view and sheet at the three sizes, plus the link states.
// see SCENARIOS TU-4
func TestTU4ViewsMatchGoldens(t *testing.T) {
	live := LinkMsg{State: LinkLive, LastData: fixedNow().Add(-33 * time.Second)}
	cases := []struct {
		name string
		opts Options
		keys string
		link *LinkMsg
	}{
		{name: "inbox", opts: Options{View: ViewInbox}},
		{name: "inbox-project", opts: Options{View: ViewInbox, Project: "fanin"}},
		{name: "board", opts: Options{View: ViewBoard}},
		{name: "pipeline", opts: Options{View: ViewPipeline}},
		{name: "hosts", opts: Options{View: ViewHosts}},
		{name: "errors", opts: Options{View: ViewErrors}},
		{name: "help", opts: Options{View: ViewHelp}},
		{name: "views-sheet", opts: Options{}, keys: "v"},
		{name: "views-sheet-wrong-key", opts: Options{}, keys: "vx"},
		{name: "link-live", opts: Options{}, link: &live},
		{name: "link-reconnecting", opts: Options{}, link: &LinkMsg{State: LinkReconnecting, Attempt: 3, Backoff: 4 * time.Second, LastData: fixedNow().Add(-33 * time.Second)}},
		{name: "link-offline", opts: Options{}, link: &LinkMsg{State: LinkOffline, Since: fixedNow().Add(-21 * time.Second), LastData: fixedNow().Add(-33 * time.Second)}},
		{name: "inbox-ascii", opts: Options{Glyphs: ASCIIGlyphs()}, link: &live},
	}
	for _, c := range cases {
		for _, s := range append(goldenSizes, size{43, 12}) {
			t.Run(c.name+"-"+sizeName(s), func(t *testing.T) {
				o := c.opts
				o.Width, o.Height = s.w, s.h
				m := testModel(o)
				if c.link != nil {
					m = update1(m, *c.link)
				}
				for _, r := range c.keys {
					m = update1(m, keyRune(r))
				}
				screen := m.View()
				checkGeometry(t, screen, s)
				checkGolden(t, c.name+"-"+sizeName(s), screen)
			})
		}
	}
}

// TestTU4TooNarrow covers TU-4 at 43 columns.
// see SCENARIOS TU-4
func TestTU4TooNarrow(t *testing.T) {
	m := testModel(Options{Width: 43, Height: 30})
	if got := m.View(); !strings.Contains(got, "terminal too narrow (min 44)") {
		t.Errorf("43 columns shows %q, want the too-narrow text", got)
	}
	checkGeometry(t, m.View(), size{43, 30})
}
