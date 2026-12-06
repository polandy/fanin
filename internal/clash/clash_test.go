package clash

import (
	"errors"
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

func TestParseSeries(t *testing.T) {
	tests := []struct {
		name     string
		patterns []string
		wantErr  bool
	}{
		{"CH-26 one group", []string{`adr/(\d{4})-`}, false},
		{"CH-26 empty list is the default", nil, false},
		{"CH-26 no group", []string{`adr/\d{4}-`}, true},
		{"CH-26 two groups", []string{`(adr)/(\d{4})-`}, true},
		{"CH-26 bad regexp", []string{`adr/(\d{4`}, true},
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
	early := Entry{Task: "t-early", PR: 10, Added: []string{"docs/dev/adr/0007-a.md", "x/same.go"}}
	later := Entry{Task: "t-later", PR: 12, Added: []string{"docs/dev/adr/0007-b.md", "x/same.go"}}
	tests := []struct {
		name    string
		entries []Entry
		want    []Slot
	}{
		{"CH-26 same added path", []Entry{
			{Task: "a", PR: 1, Added: []string{"x/same.go"}}, {Task: "b", PR: 2, Added: []string{"x/same.go"}}},
			[]Slot{{Path: "x/same.go"}}},
		{"CH-27 same series number", []Entry{
			{Task: "a", PR: 1, Added: []string{"docs/dev/adr/0007-a.md"}},
			{Task: "b", PR: 2, Added: []string{"docs/dev/adr/0007-b.md"}}},
			[]Slot{{Series: `docs/dev/adr/(\d{4})-`, Number: "0007"}}},
		{"CH-27 different numbers do not clash", []Entry{
			{Task: "a", PR: 1, Added: []string{"docs/dev/adr/0007-a.md"}},
			{Task: "b", PR: 2, Added: []string{"docs/dev/adr/0008-b.md"}}}, nil},
		{"CH-27 path and number clash are two slots", []Entry{early, later},
			[]Slot{{Path: "x/same.go"}, {Series: `docs/dev/adr/(\d{4})-`, Number: "0007"}}},
		{"CH-29 a modified file is not in Added", []Entry{
			{Task: "a", PR: 1, Added: []string{"x/new.go"}}, {Task: "b", PR: 2}}, nil},
		{"CH-26 one entry alone", []Entry{early}, nil},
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
			t.Errorf("CH-28 keep %s yield %s, want the earlier PR #20 to keep and #30 to yield", cs[0].Keep.Task,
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
		t.Errorf("CH-30 Key = %q, want %q", got, want)
	}
	taken := []string{"adr/0008-base.md", "adr/0003-old.md", "adr/0009-c.md"}
	if got, want := NextFree(adr, cs[0].Slot, taken), "0010"; got != want {
		t.Errorf("CH-28 NextFree = %q, want %q", got, want)
	}
	if got := NextFree(adr, Slot{Path: "p.go"}, taken); got != "" {
		t.Errorf("NextFree of a path clash = %q, want empty", got)
	}
}
