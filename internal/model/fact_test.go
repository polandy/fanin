package model_test

import (
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS OC-63
func TestFailedFacts(t *testing.T) {
	facts := []model.Fact{{Name: model.FactTestFirst, Pass: false}, {Name: "other", Pass: true}}
	t.Run("OC-63_the_failed_facts_round_trip_through_the_attr", func(t *testing.T) {
		v := model.JoinFacts(model.FailedFacts(facts))
		if got := model.SplitFacts(v); !slices.Equal(got, []string{model.FactTestFirst}) {
			t.Errorf("SplitFacts(%q) = %q, want the test-first fact", v, got)
		}
	})
	t.Run("OC-63_no_failed_fact_is_none", func(t *testing.T) {
		v := model.JoinFacts(model.FailedFacts(facts[1:]))
		if v != model.FactsNone || model.SplitFacts(v) != nil || model.SplitFacts("") != nil {
			t.Errorf("JoinFacts = %q, want %q that splits to none", v, model.FactsNone)
		}
	})
}

// see SCENARIOS OC-65
func TestFactsNamedBy(t *testing.T) {
	open := model.Blocker{ID: "B1", Summary: "Test-first order is broken", Status: model.BlockerOpen}
	for _, tc := range []struct {
		name string
		l    []model.Blocker
		want []string
	}{
		{"an_open_blocker_naming_the_order", []model.Blocker{open}, []string{model.FactTestFirst}},
		{"a_done_blocker_names_nothing", []model.Blocker{{ID: "B1", Summary: open.Summary, Status: model.BlockerDone}}, nil},
		{"another_blocker_names_nothing", []model.Blocker{{ID: "B2", Summary: "wrap the error", Status: model.BlockerOpen}}, nil},
	} {
		t.Run("OC-65_"+tc.name, func(t *testing.T) {
			if got := model.FactsNamedBy(tc.l); !slices.Equal(got, tc.want) {
				t.Errorf("FactsNamedBy = %q, want %q", got, tc.want)
			}
		})
	}
}
