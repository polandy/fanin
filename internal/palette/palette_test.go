package palette

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// Test inputs used more than once.
const (
	projFanin   = "fanin"
	projJITPack = "JIT-Pack"
	notAColor   = "red"
)

// TestNamesUI4 covers SCENARIOS UI-4: the palette and its order are fixed, since the index picks the colour.
func TestNamesUI4(t *testing.T) {
	want := []string{"blue", "amber", "violet", "teal", "rose", "green", "orange", "cyan"}
	if diff := cmp.Diff(want, Names()); diff != "" {
		t.Errorf("Names (-want +got):\n%s", diff)
	}
	Names()[0] = notAColor
	if Names()[0] != Blue {
		t.Error("Names returned the palette itself; a caller changed it")
	}
}

// TestDerivedUI4 covers SCENARIOS UI-4: the colour depends only on the name; the first five are the mockup's
// projects, where nixos-server and JIT-Pack collide on violet.
func TestDerivedUI4(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"honeycomb", Amber},
		{projFanin, Green},
		{"Stella", Rose},
		{"nixos-server", Violet},
		{projJITPack, Violet},
		// Case flips bit 5 of a byte, which never reaches the low three bits of the hash.
		{"FANIN", Green},
		{"Zürich", Blue},
		{"", Green},
	} {
		t.Run("UI-4_"+tc.name, func(t *testing.T) {
			for range 3 {
				if got := Derived(tc.name); got != tc.want {
					t.Fatalf("Derived(%q) = %q, want %q", tc.name, got, tc.want)
				}
			}
		})
	}
}

// TestOfUI5 (see SCENARIOS UI-4, UI-5): an override wins over the derived colour and must be a palette name.
func TestOfUI5(t *testing.T) {
	for _, tc := range []struct {
		name, project, override, want string
		err                           error
	}{
		{"UI-4_no_override_is_derived", projFanin, "", Green, nil},
		{"UI-5_override_wins", projJITPack, Orange, Orange, nil},
		{"UI-5_override_may_equal_derived", projFanin, Green, Green, nil},
		{"UI-5_unknown_name", projFanin, notAColor, "", ErrUnknown},
		{"UI-5_wrong_case", projFanin, "Blue", "", ErrUnknown},
		{"UI-5_blank", projFanin, " ", "", ErrUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Of(tc.project, tc.override)
			if !errors.Is(err, tc.err) {
				t.Fatalf("Of(%q, %q) error = %v, want %v", tc.project, tc.override, err, tc.err)
			}
			if got != tc.want {
				t.Errorf("Of(%q, %q) = %q, want %q", tc.project, tc.override, got, tc.want)
			}
			if err != nil && (!strings.Contains(err.Error(), tc.override) || !strings.Contains(err.Error(), Cyan)) {
				t.Errorf("error %q does not name the value and the allowed names", err)
			}
		})
	}
}

// TestValidUI5 (see SCENARIOS UI-5): only the eight lower-case names are valid.
func TestValidUI5(t *testing.T) {
	for _, n := range Names() {
		if !Valid(n) {
			t.Errorf("Valid(%q) = false, want true", n)
		}
	}
	for _, n := range []string{"", "Blue", "BLUE", notAColor, " blue", "blue "} {
		if Valid(n) {
			t.Errorf("Valid(%q) = true, want false", n)
		}
	}
}

// projNames returns n distinct project names.
func projNames(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "proj-" + string(rune('a'+i))
	}
	return out
}

// noOverrides maps each name to no override.
func noOverrides(names []string) map[string]string {
	m := make(map[string]string, len(names))
	for _, n := range names {
		m[n] = ""
	}
	return m
}

// colourCounts counts how often each colour is used.
func colourCounts(got map[string]string) map[string]int {
	c := map[string]int{}
	for _, col := range got {
		c[col]++
	}
	return c
}

// TestAssignDistinctUI4 covers SCENARIOS UI-4: as many projects as colours, none configured: all distinct.
func TestAssignDistinctUI4(t *testing.T) {
	for _, n := range []int{1, 2, 5, len(names)} {
		got := Assign(noOverrides(projNames(n)))
		if c := colourCounts(got); len(c) != n {
			t.Errorf("%d projects: %d distinct colours in %v, want %d", n, len(c), got, n)
		}
	}
}

// TestAssignOverrideTakenUI4 covers SCENARIOS UI-4: a configured colour counts as taken and is never changed.
func TestAssignOverrideTakenUI4(t *testing.T) {
	names := projNames(len(names))
	in := noOverrides(names)
	want := Derived(names[1])
	in[names[0]] = want
	got := Assign(in)
	if got[names[0]] != want {
		t.Errorf("configured colour = %q, want %q", got[names[0]], want)
	}
	if got[names[1]] == want {
		t.Errorf("derived project %q took the configured colour %q", names[1], want)
	}
	if c := colourCounts(got); len(c) != len(names) {
		t.Errorf("colours not distinct: %v", got)
	}
}

// TestAssignOverflowSpreadUI4 covers SCENARIOS UI-4: one project more than colours repeats exactly one colour twice.
func TestAssignOverflowSpreadUI4(t *testing.T) {
	got := Assign(noOverrides(projNames(len(names) + 1)))
	twice := 0
	for col, n := range colourCounts(got) {
		switch {
		case n == 2:
			twice++
		case n > 2:
			t.Errorf("colour %q used %d times", col, n)
		}
	}
	if twice != 1 {
		t.Errorf("%d colours used twice, want 1: %v", twice, got)
	}
	// Spread holds for a larger overflow too.
	for col, n := range colourCounts(Assign(noOverrides(projNames(2*len(names) + 3)))) {
		if n < 2 || n > 3 {
			t.Errorf("colour %q used %d times among %d projects", col, n, 2*len(names)+3)
		}
	}
}

// TestAssignDeterministicUI4 covers SCENARIOS UI-4: the result does not depend on call or map order.
func TestAssignDeterministicUI4(t *testing.T) {
	in := noOverrides(projNames(len(names) + 2))
	first := Assign(in)
	for range 20 {
		if diff := cmp.Diff(first, Assign(in)); diff != "" {
			t.Fatalf("Assign differs between calls (-first +got):\n%s", diff)
		}
	}
	shuffled := map[string]string{}
	for i := len(in) - 1; i >= 0; i-- {
		shuffled[projNames(len(in))[i]] = ""
	}
	if diff := cmp.Diff(first, Assign(shuffled)); diff != "" {
		t.Errorf("Assign depends on insertion order (-first +got):\n%s", diff)
	}
}

// TestAssignSingleKeepsHashUI4 covers SCENARIOS UI-4: a lone project keeps its hashed colour.
func TestAssignSingleKeepsHashUI4(t *testing.T) {
	for _, n := range []string{"honeycomb", projFanin, "Stella", "nixos-server", projJITPack} {
		if got := Assign(map[string]string{n: ""})[n]; got != Derived(n) {
			t.Errorf("%s = %q, want %q", n, got, Derived(n))
		}
	}
}
