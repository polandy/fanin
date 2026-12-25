package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	gocmp "github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
)

const watchedRun = "a1-run-1"

// heldText is the reason a fakeWatch gives the chosen host.
const heldText = "held by the load"

// fakeWatch marks every answer it is shown, the chosen candidate included, and books starts.
type fakeWatch struct {
	mu     sync.Mutex
	seen   []string
	starts []bookedStart
	err    error
	// choose is the answer of Choose; nil reads no load. asked are the hosts and picks of each question.
	choose func(hosts []string) (LoadChoice, error)
	asked  []chooseAsk
}

type chooseAsk struct {
	Hosts   []string
	Picking map[string][]hostload.Class
	Class   hostload.Class
}

func (f *fakeWatch) Choose(_ context.Context, hosts []string, picking map[string][]hostload.Class, class hostload.Class) (LoadChoice, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, chooseAsk{Hosts: slices.Clone(hosts), Picking: picking, Class: class})
	if f.choose == nil {
		return LoadChoice{}, nil
	}
	return f.choose(hosts)
}

func (f *fakeWatch) Holds() bool { return false }

func (f *fakeWatch) Watch(_ context.Context, _ model.Task, _ config.Project, _ hostload.Class, at Placement,
	_ []hostload.Class) (Placement, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen = append(f.seen, at.Host)
	at.WouldHold = true
	at.Candidates = slices.Clone(at.Candidates)
	for i, c := range at.Candidates {
		if c.Host == at.Host {
			at.Candidates[i].Reason = PlaceReason{Kind: PlaceFull, Text: heldText}
		}
	}
	return at, f.err
}

func (f *fakeWatch) Started(host string, run model.RunID, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, bookedStart{Host: host, Run: run, At: at})
}

func (f *fakeWatch) booked() []bookedStart {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.starts)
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

// see SCENARIOS LD-9: without a Placer the keeper watches the spread. It sees the host the spread chose and every start,
// and its mark moves no task.
func TestLD9TheLoadKeeperWatchesTheSpread(t *testing.T) {
	h := spreadHarness(t, []string{hostFar, hostNext}, bothUp())
	w := &fakeWatch{}
	h.loads = w
	h.start()
	h.startOwner("a1")
	h.startOwner("a2")
	if diff := gocmp.Diff([]string{hostFar, hostNext}, h.hostsOf("a1", "a2")); diff != "" {
		t.Errorf("hosts of the tasks (-want +got):\n%s", diff)
	}
	var got []string
	for _, b := range w.booked() {
		got = append(got, b.Host+" "+string(b.Run))
	}
	want := []string{hostFar + " " + string(RunID("a1", 1)), hostNext + " " + string(RunID("a2", 1))}
	if diff := gocmp.Diff(want, got); diff != "" {
		t.Errorf("starts of the keeper (-want +got):\n%s", diff)
	}
	// The start log names the hosts that were not chosen, never the chosen one with its load.
	logs := h.logs.String()
	if !strings.Contains(logs, hostNext+" has 0 live") || strings.Contains(logs, heldText) {
		t.Errorf("the start log names %q or lacks why %s was not chosen:\n%s", heldText, hostNext, logs)
	}
}
