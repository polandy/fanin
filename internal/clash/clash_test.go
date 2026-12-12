package clash

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func series(t *testing.T, patterns ...string) []Series {
	t.Helper()
	s, err := ParseSeries(patterns)
	if err != nil {
		t.Fatalf("ParseSeries(%v): %v", patterns, err)
	}
	return s
}

const (
	adr7a  = "docs/dev/adr/0007-a.md"
	sameGo = "x/same.go"
)

func TestParseSeries(t *testing.T) {
	tests := []struct {
		name     string
		patterns []string
		wantErr  bool
	}{
		{"CH-30 one group", []string{`adr/(\d{4})-`}, false},
		{"CH-30 empty list is the default", nil, false},
		{"CH-30 no group", []string{`adr/\d{4}-`}, true},
		{"CH-30 two groups", []string{`(adr)/(\d{4})-`}, true},
		{"CH-30 bad regexp", []string{`adr/(\d{4`}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseSeries(tt.patterns)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr && !errors.Is(err, ErrSeries) {
				t.Errorf("err = %v, want ErrSeries", err)
			}
		})
	}
}

func TestDetect(t *testing.T) {
	adr := series(t, `docs/dev/adr/(\d{4})-`)
	early := Entry{Task: "t-early", PR: 10, Added: []string{adr7a, sameGo}}
	later := Entry{Task: "t-later", PR: 12, Added: []string{"docs/dev/adr/0007-b.md", sameGo}}
	tests := []struct {
		name    string
		entries []Entry
		want    []Slot
	}{
		{"CH-30 same added path", []Entry{
			{Task: "a", PR: 1, Added: []string{sameGo}}, {Task: "b", PR: 2, Added: []string{sameGo}}},
			[]Slot{{Path: sameGo}}},
		{"CH-31 same series number", []Entry{
			{Task: "a", PR: 1, Added: []string{adr7a}},
			{Task: "b", PR: 2, Added: []string{"docs/dev/adr/0007-b.md"}}},
			[]Slot{{Series: `docs/dev/adr/(\d{4})-`, Number: "0007"}}},
		{"CH-31 different numbers do not clash", []Entry{
			{Task: "a", PR: 1, Added: []string{adr7a}},
			{Task: "b", PR: 2, Added: []string{"docs/dev/adr/0008-b.md"}}}, nil},
		{"CH-31 path and number clash are two slots", []Entry{early, later},
			[]Slot{{Path: sameGo}, {Series: `docs/dev/adr/(\d{4})-`, Number: "0007"}}},
		{"CH-33 a modified file is not in Added", []Entry{
			{Task: "a", PR: 1, Added: []string{"x/new.go"}}, {Task: "b", PR: 2}}, nil},
		{"CH-30 one entry alone", []Entry{early}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []Slot
			for _, c := range Detect(adr, tt.entries) {
				got = append(got, c.Slot)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("slots mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestDetectWhoYields(t *testing.T) {
	adr := series(t, `adr/(\d{4})-`)
	a := Entry{Task: "t-a", PR: 30, Added: []string{"adr/0001-a.md"}}
	b := Entry{Task: "t-b", PR: 20, Added: []string{"adr/0001-b.md"}}
	for _, order := range [][]Entry{{a, b}, {b, a}} {
		cs := Detect(adr, order)
		if len(cs) != 1 {
			t.Fatalf("clashes = %d, want 1", len(cs))
		}
		if cs[0].Keep.Task != "t-b" || cs[0].Yield.Task != "t-a" {
			t.Errorf("CH-32 keep %s yield %s, want the earlier PR #20 to keep and #30 to yield", cs[0].Keep.Task,
				cs[0].Yield.Task)
		}
	}
}

func TestClashKeyAndNext(t *testing.T) {
	adr := series(t, `adr/(\d{4})-`)
	cs := Detect(adr, []Entry{
		{Task: "a", PR: 1, Added: []string{"adr/0007-a.md"}},
		{Task: "b", PR: 2, Added: []string{"adr/0007-b.md", "adr/0009-c.md"}},
	})
	if len(cs) != 1 {
		t.Fatalf("clashes = %d, want 1", len(cs))
	}
	if got, want := cs[0].Key(), "1/2/adr/(\\d{4})-#0007"; got != want {
		t.Errorf("CH-34 Key = %q, want %q", got, want)
	}
	taken := []string{"adr/0008-base.md", "adr/0003-old.md", "adr/0009-c.md"}
	if got, want := NextFree(adr, cs[0].Slot, taken), "0010"; got != want {
		t.Errorf("CH-32 NextFree = %q, want %q", got, want)
	}
	if got := NextFree(adr, Slot{Path: "p.go"}, taken); got != "" {
		t.Errorf("NextFree of a path clash = %q, want empty", got)
	}
}

func TestBlockers(t *testing.T) {
	t.Run("CH-45_a_gapless_series_blocks_on_every_earlier_PR_that_adds_to_it", func(t *testing.T) {
		series, err := ParseSeries(nil)
		if err != nil {
			t.Fatal(err)
		}
		series = MarkGapless(series, nil)
		pat := DefaultGapless[0]
		if !Gapless(series, pat) || Gapless(series, DefaultSeries[0]) {
			t.Fatalf("gapless = migrations %v, adr %v, want true and false", Gapless(series, pat), Gapless(series, DefaultSeries[0]))
		}
		entries := []Entry{
			{Task: "c", PR: 9, Added: []string{"migrations/0070_c.sql"}},
			{Task: "a", PR: 3, Added: []string{"migrations/0068_a.sql"}},
			{Task: "n", PR: 4, Added: []string{"docs/x.md"}},
			{Task: "b", PR: 5, Added: []string{"migrations/0068_b.sql"}},
		}
		var got []int
		for _, e := range Blockers(series, pat, entries, 9) {
			got = append(got, e.PR)
		}
		if want := []int{3, 5}; !slices.Equal(got, want) {
			t.Errorf("blockers of #9 = %v, want %v", got, want)
		}
		if got := Blockers(series, pat, entries, 3); len(got) != 0 {
			t.Errorf("blockers of the earliest PR = %v, want none", got)
		}
	})
}

const (
	taskOld = "t-old"
	taskNew = "t-new"
)

func TestDetectOrdersByReadinessPriorityAge(t *testing.T) {
	adr := series(t, `adr/(\d{4})-`)
	older := Entry{Task: taskOld, PR: 20, Added: []string{"adr/0001-a.md"}}
	newer := Entry{Task: taskNew, PR: 30, Added: []string{"adr/0001-b.md"}}
	tests := []struct {
		name         string
		older, newer Entry
		keep         string
	}{
		{"CH-32_ready_beats_older", older, withRank(newer, true, 1), taskNew},
		{"CH-32_priority_beats_older_when_both_ready", withRank(older, true, 1), withRank(newer, true, 0), taskNew},
		{"CH-32_older_wins_on_equal_rank", withRank(older, true, 1), withRank(newer, true, 1), taskOld},
		{"CH-32_ready_beats_priority", withRank(older, true, 1), withRank(newer, false, 0), taskOld},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, order := range [][]Entry{{tt.older, tt.newer}, {tt.newer, tt.older}} {
				cs := Detect(adr, order)
				if len(cs) != 1 || string(cs[0].Keep.Task) != tt.keep {
					t.Fatalf("clashes = %+v, want one kept by %s", cs, tt.keep)
				}
			}
		})
	}
}

func withRank(e Entry, ready bool, priority int) Entry {
	e.Ready, e.Priority = ready, priority
	return e
}
