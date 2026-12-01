package palette

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// Test inputs used more than once.
const (
	projFanin = "fanin"
	notAColor = "red"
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
		{"JIT-Pack", Violet},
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

// TestOfUI5 covers SCENARIOS UI-4 and UI-5: an override wins over the derived colour and must be a palette name.
func TestOfUI5(t *testing.T) {
	for _, tc := range []struct {
		name, project, override, want string
		err                           error
	}{
		{"UI-4_no_override_is_derived", projFanin, "", Green, nil},
		{"UI-5_override_wins", "JIT-Pack", Orange, Orange, nil},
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

// TestValidUI5 covers SCENARIOS UI-5: only the eight lower-case names are valid.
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
