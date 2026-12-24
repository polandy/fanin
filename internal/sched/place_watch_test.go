package sched

import (
	"context"
	"errors"
	"testing"
	"time"

	gocmp "github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
)

const watchedRun = "a1-run-1"

// fakeWatch marks every answer it is shown and books starts.
type fakeWatch struct {
	seen   []string
	starts []bookedStart
	err    error
}

func (f *fakeWatch) Watch(_ context.Context, _ model.Task, _ config.Project, _ hostload.Class, at Placement) (Placement, error) {
	f.seen = append(f.seen, at.Host)
	at.WouldHold = true
	return at, f.err
}

func (f *fakeWatch) Started(host string, run model.RunID, at time.Time) {
	f.starts = append(f.starts, bookedStart{Host: host, Run: run, At: at})
}

// see SCENARIOS LD-9: the load keeper sees the answer of whatever chose the host, and the starts reach both.
func TestLD9TheLoadKeeperWatchesTheChosenHost(t *testing.T) {
	pl, w := &fakePlacer{}, &fakeWatch{}
	d := requiredDeps(t, testConfig())
	d.Placer, d.Loads = pl, w
	s, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	place := func() (Placement, error) {
		return s.d.Placer.Place(t.Context(), model.Task{ID: "a1"}, config.Project{Name: projAlpha, Host: hostFar}, hostload.ClassOrdinary)
	}
	at, err := place()
	if err != nil || at.Host != hostFar || !at.WouldHold {
		t.Errorf("answer = %+v, %v, want %s with the keeper's mark", at, err, hostFar)
	}
	s.d.Placer.Started(hostFar, watchedRun, epoch)
	want := []bookedStart{{Host: hostFar, Run: watchedRun, At: epoch}}
	if diff := gocmp.Diff(want, w.starts); diff != "" {
		t.Errorf("starts of the keeper (-want +got):\n%s", diff)
	}
	if diff := gocmp.Diff(want, pl.booked()); diff != "" {
		t.Errorf("starts of the placer (-want +got):\n%s", diff)
	}
	w.err = errUnitPlace
	if at, err := place(); !errors.Is(err, errUnitPlace) || at.Host != hostFar {
		t.Errorf("a failed keeper answers %+v, %v, want %s beside the error", at, err, hostFar)
	}
	for name, answer := range map[string]func(int, model.Task, config.Project) (Placement, error){
		"no_host": refusing("a1"),
		"error": func(int, model.Task, config.Project) (Placement, error) {
			return Placement{Host: hostFar}, errUnitPlace
		},
	} {
		pl.answer, w.seen, w.err = answer, nil, nil
		at, err := place()
		if len(w.seen) != 0 || at.WouldHold || name == "error" != errors.Is(err, errUnitPlace) {
			t.Errorf("%s: the keeper saw %q, answer %+v, %v; want the placer's own answer", name, w.seen, at, err)
		}
	}
}
