package main

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

const (
	adrSeries = `adr/(\d{4})-`
	adrOld    = "docs/dev/adr/0027-x.md"
	adrNew    = "docs/dev/adr/0028-x.md"
)

// see SCENARIOS CH-95
func TestRenumberFactsCH95(t *testing.T) {
	p := config.Project{Name: project, ReserveNumbers: true}
	task := model.Task{ID: "t1", AllowedPaths: []string{adrOld}}
	renamed := []forge.FilePatch{{Path: adrNew, From: adrOld}}
	tests := []struct {
		name string
		res  fakeReservations
		rest []string
	}{
		{"CH-95_the_PR's_task_holds_the_number", fakeReservations{task: "t1",
			numbers: map[string][]int{adrSeries: {28}}}, nil},
		{"CH-96_another_task_holds_it", fakeReservations{task: "t2",
			numbers: map[string][]int{adrSeries: {28}}}, []string{adrNew}},
		{"CH-96_the_task_holds_another_number", fakeReservations{task: "t1",
			numbers: map[string][]int{adrSeries: {29}}}, []string{adrNew}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &forges{reservations: tt.res}
			facts, err := f.renumberFacts(t.Context(), p, 7, task, scope.Facts{Allowed: task.AllowedPaths})
			if err != nil {
				t.Fatalf("renumberFacts = %v", err)
			}
			rest, _, err := scope.Resolve(facts, []string{adrNew}, renamed)
			if err != nil {
				t.Fatalf("Resolve = %v", err)
			}
			if diff := cmp.Diff(tt.rest, rest); diff != "" {
				t.Fatalf("rest -want +got:\n%s", diff)
			}
		})
	}
	t.Run("CH-95_without_reserve_numbers_the_rule_is_off", func(t *testing.T) {
		f := &forges{reservations: fakeReservations{task: "t1"}}
		facts, err := f.renumberFacts(t.Context(), config.Project{Name: project}, 7, task, scope.Facts{})
		if err != nil || facts.Series != nil || facts.Reserved != nil {
			t.Fatalf("renumberFacts = %+v, %v, want the facts unchanged", facts, err)
		}
	})
}

// see SCENARIOS CH-98
func TestRenumberFactsCH98(t *testing.T) {
	errDisk := errors.New("disk I/O error")
	task := model.Task{ID: "t1", AllowedPaths: []string{adrOld}}
	f := &forges{reservations: fakeReservations{err: errDisk}}
	p := config.Project{Name: project, ReserveNumbers: true}
	facts, err := f.renumberFacts(t.Context(), p, 7, task, scope.Facts{Allowed: task.AllowedPaths})
	if err != nil {
		t.Fatalf("renumberFacts = %v", err)
	}
	if _, _, err := scope.Resolve(facts, []string{adrNew}, []forge.FilePatch{{Path: adrNew, From: adrOld}}); !errors.Is(
		err, errDisk) {
		t.Fatalf("Resolve = %v, want %v", err, errDisk)
	}
	p.ClashSeries = []string{"no-group"}
	if _, err := f.renumberFacts(t.Context(), p, 7, task, scope.Facts{}); err == nil {
		t.Fatal("renumberFacts accepted a series without a capture group")
	}
}
