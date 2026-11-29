package sched

import (
	"regexp"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// herdrName is herdr's rule for agent names.
var herdrName = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

func TestAgentName(t *testing.T) {
	t.Run("SP-14_a_short_name_stays_task_and_number", func(t *testing.T) {
		if got := AgentName("alpha-3", 2); got != "alpha-3-2" {
			t.Errorf("AgentName = %q, want %q", got, "alpha-3-2")
		}
	})

	t.Run("SP-14_a_long_or_odd_task_id_gets_a_valid_unique_name", func(t *testing.T) {
		ids := []model.TaskID{
			"nix-darwin-config-nix-darwin-config-3",
			"nix-darwin-config-nix-darwin-config-4",
			"Nix.Darwin Config-3",
			"a-very-long-project-name-that-goes-on-and-on-and-on-17",
		}
		seen := map[string]model.TaskID{}
		for _, id := range ids {
			for _, n := range []int{1, 2, 123} {
				got := AgentName(id, n)
				if !herdrName.MatchString(got) {
					t.Errorf("AgentName(%q, %d) = %q, want 1-32 chars of [a-z0-9_-]", id, n, got)
				}
				if other, ok := seen[got]; ok {
					t.Errorf("AgentName(%q, %d) = %q, the same as for %q", id, n, got, other)
				}
				seen[got] = id
				if again := AgentName(id, n); again != got {
					t.Errorf("AgentName(%q, %d) = %q then %q, want it deterministic", id, n, got, again)
				}
			}
		}
	})
}
