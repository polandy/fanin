package sched

import (
	"errors"
	"fmt"
	"testing"
)

// see SCENARIOS RP-12
func TestCrashParts(t *testing.T) {
	t.Run("RP-12_the_parts_of_make_test-crash_replay_every_write_index_once", func(t *testing.T) {
		const writes = 37
		for _, parts := range []int{1, 2, crashParts, 5} {
			seen := map[int]int{}
			for k := range parts {
				gk, gn, err := parsePart(partOf(k, parts))
				if err != nil || gk != k || gn != parts {
					t.Fatalf("parsePart(%q) = %d, %d, %v; want %d, %d, nil", partOf(k, parts), gk, gn, err, k, parts)
				}
				for n := 1; n <= writes; n++ {
					if replayed(n, gk, gn) {
						seen[n]++
					}
				}
			}
			for n := 1; n <= writes; n++ {
				if seen[n] != 1 {
					t.Errorf("%d parts replay write %d %d times, want once", parts, n, seen[n])
				}
			}
		}
	})

	t.Run("RP-12_a_bad_part_is_an_error", func(t *testing.T) {
		for _, s := range []string{"", "1", "4/4", "-1/4", "0/0", "a/4", "0/b"} {
			if _, _, err := parsePart(s); !errors.Is(err, errBadPart) {
				t.Errorf("parsePart(%q) = %v, want %v", s, err, errBadPart)
			}
		}
	})
}

func partOf(k, n int) string { return fmt.Sprintf("%d/%d", k, n) }
