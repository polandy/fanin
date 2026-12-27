package model

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

// see SCENARIOS GH-118
func TestRunIDs(t *testing.T) {
	t.Run("GH-118_run_ids_survive_the_attr", func(t *testing.T) {
		for _, ids := range [][]int64{nil, {7}, {7, 8, 9000000000}} {
			got, err := ParseRunIDs(JoinRunIDs(ids))
			if diff := cmp.Diff(ids, got); err != nil || diff != "" {
				t.Errorf("ParseRunIDs(JoinRunIDs(%v)) err %v (-want +got):\n%s", ids, err, diff)
			}
		}
	})
	t.Run("GH-118_a_broken_run_id_is_an_error", func(t *testing.T) {
		if ids, err := ParseRunIDs("7,x"); err == nil {
			t.Errorf("ParseRunIDs = %v, nil; want an error", ids)
		}
	})
}
