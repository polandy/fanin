package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/sched"
)

// loadTop is a project of rank top on host-a beside far.
const loadTop = "top"

var errNoteDown = errors.New("channel down")

// noteSink records the notes it gets and fails while fail is set.
type noteSink struct {
	mu    sync.Mutex
	notes []notify.Note
	fail  bool
}

func (n *noteSink) Notify(_ context.Context, note notify.Note) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.fail {
		return errNoteDown
	}
	n.notes = append(n.notes, note)
	return nil
}

func (n *noteSink) sent() []notify.Note {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]notify.Note(nil), n.notes...)
}

// enforceRig is a loadRig with placement.load enforce, a top-ranked project on host-a and a note sink.
func enforceRig(t *testing.T) (*loadRig, *noteSink) {
	t.Helper()
	r := newLoadRig(t, config.PlacementEnforce)
	cfg := loadConfig(config.PlacementEnforce)
	cfg.Projects = append(cfg.Projects, config.Project{Name: loadTop, Loop: config.LoopFanin, Host: loadHost,
		Path: "/srv/clones/top", MaxParallel: 3, Rank: model.RankTop})
	r.live.Set(cfg)
	sink := &noteSink{}
	r.k.d.Notify = sink
	return r, sink
}

// placeIn asks for a start of task id of project on host-a.
func (r *loadRig) placeIn(project string, id model.TaskID, class hostload.Class, picking ...hostload.Class) sched.Placement {
	r.t.Helper()
	p, _ := r.live.Current().Project(project)
	at, err := r.k.Watch(r.t.Context(), model.Task{ID: id, Project: project}, p, class,
		sched.Placement{Host: loadHost, Candidates: []sched.Candidate{{Host: loadHost}}}, picking)
	if err != nil {
		r.t.Fatal(err)
	}
	return at
}

// see SCENARIOS LD-2: with enforce a start the judge does not admit names no host and is no would-hold.
func TestLD2EnforceNamesNoHost(t *testing.T) {
	r, _ := enforceRig(t)
	if !r.k.Holds() {
		t.Error("Holds = false with enforce")
	}
	r.fill()
	at := r.placeIn(loadRemote, "t1", hostload.ClassOrdinary)
	why := at.Candidates[0].Reason
	if at.Host != "" || at.WouldHold || why.Kind != sched.PlaceFull || why.Text != "host host-a is full (load 1.2 per core for 1.5 min, limit 1.0)" {
		t.Errorf("answer = %+v, want no host, full by its load", at)
	}
	r.k.step(t.Context())
	if n := r.wouldHold(loadHost); n != 0 {
		t.Errorf("would-hold count = %d, want 0: enforce holds", n)
	}
	if got, _ := r.k.Snapshot(loadHost); got.Mode != string(config.PlacementEnforce) || len(got.HeldTasks) != 1 {
		t.Errorf("snapshot = %+v, want mode enforce holding t1", got)
	}
	r.live.Set(loadConfig(config.PlacementObserve))
	if r.k.Holds() {
		t.Error("Holds = true with observe")
	}
}

// see SCENARIOS LD-4: a start in its pick is charged like a booked one, with the pass its class uses.
func TestLD4ThePickIsCharged(t *testing.T) {
	r, _ := enforceRig(t)
	r.reads(12) // (12 + 2) / 16 starts one, (12 + 4) / 16 does not
	if at := r.placeIn(loadRemote, "t1", hostload.ClassOrdinary); at.Host != loadHost {
		t.Fatalf("first answer = %+v, want host-a", at)
	}
	if at := r.placeIn(loadRemote, "t2", hostload.ClassOrdinary, hostload.ClassOrdinary); at.Host != "" {
		t.Errorf("answer beside a pick = %+v, want no host", at)
	}
	r.fill()
	if at := r.placeIn(loadRemote, "t3", hostload.ClassPriority); at.Host != loadHost {
		t.Errorf("a priority start on a soft-full host = %+v, want host-a by the pass", at)
	}
	if at := r.placeIn(loadRemote, "t4", hostload.ClassPriority, hostload.ClassPriority); at.Host != "" {
		t.Errorf("a priority start beside a priority pick that passed = %+v, want no host: one pass per settling time", at)
	}
}

// see SCENARIOS LD-18: a held task of a normal project is told how many tasks of top-ranked projects go first.
func TestLD18TheWaitCountsTheTopTasksAhead(t *testing.T) {
	r, _ := enforceRig(t)
	r.fill()
	r.placeIn(loadTop, "p1", hostload.ClassOrdinary)
	r.placeIn(loadTop, "p2", hostload.ClassOrdinary)
	if at := r.placeIn(loadRemote, "t1", hostload.ClassOrdinary); at.Candidates[0].Reason.Ahead != 2 {
		t.Errorf("ahead of t1 = %+v, want 2", at.Candidates[0].Reason)
	}
	if at := r.placeIn(loadTop, "p3", hostload.ClassOrdinary); at.Candidates[0].Reason.Ahead != 0 {
		t.Errorf("ahead of a top task = %d, want 0", at.Candidates[0].Reason.Ahead)
	}
}

// see SCENARIOS LD-5: an unknown verdict names the missing field and the age of the reading.
func TestLD5TheWaitNamesTheReadingAndItsAge(t *testing.T) {
	r, _ := enforceRig(t)
	r.clk.Advance(hostload.ProbeInterval)
	rd := reading(idle, clonesDir, loadWorkdir)
	rd.MemoryAvailable = nil
	r.k.Loaded(t.Context(), loadHost, rd, true)
	r.clk.Advance(hostload.ProbeInterval)
	at := r.placeIn(loadRemote, "t1", hostload.ClassOrdinary)
	why := at.Candidates[0].Reason
	if at.Host != "" || why.Kind != sched.PlaceUnknown || !strings.Contains(why.Text, "memory_available") ||
		!strings.Contains(why.Text, "the reading is 30s old") {
		t.Errorf("answer = %+v, want unknown naming memory_available and the age", at)
	}
}

// see SCENARIOS LD-8: a host full for 30 min with a task waiting gets one note; a failed note is tried again and never
// doubled; a second note only after the host had room.
func TestLD8OneNoteForAHostThatStaysFull(t *testing.T) {
	r, sink := enforceRig(t)
	full := func(d int) {
		for range d {
			r.reads(busy)
			r.placeIn(loadRemote, "t1", hostload.ClassOrdinary)
			r.placeIn(loadRemote, "t2", hostload.ClassOrdinary)
			r.k.noteFull(t.Context())
		}
	}
	full(hostload.LoadFullAfter - 1 + 59) // 29.5 min after the reading that made it full
	if n := len(sink.sent()); n != 0 {
		t.Fatalf("%d notes before 30 min", n)
	}
	sink.fail = true
	full(1)
	sink.mu.Lock()
	sink.fail = false
	sink.mu.Unlock()
	full(4)
	notes := sink.sent()
	if len(notes) != 1 {
		t.Fatalf("notes = %+v, want exactly one", notes)
	}
	text := notes[0].Text
	for _, want := range []string{"host host-a", "load 1.2 per core for 31.5 min, limit 1.0", "30 min", "2 tasks", "t1, t2"} {
		if !strings.Contains(text, want) {
			t.Errorf("note %q lacks %q", text, want)
		}
	}
	r.reads(idle, idle)
	r.k.noteFull(t.Context())
	full(hostload.LoadFullAfter - 1 + 61)
	if n := len(sink.sent()); n != 2 {
		t.Errorf("notes = %d after room in between and 30 min full again, want 2", n)
	}
}

// see SCENARIOS LD-8: observe sends no note, and neither does a full host that holds no task.
func TestLD8NoNoteWithoutAHold(t *testing.T) {
	r, sink := enforceRig(t)
	for range 70 {
		r.fill()
		r.k.noteFull(t.Context())
	}
	r.k.d.Notify = nil
	r.placeIn(loadRemote, "t1", hostload.ClassOrdinary)
	r.k.noteFull(t.Context())
	cfg := r.live.Current()
	cfg.Placement.Load = config.PlacementObserve
	r.live.Set(cfg)
	r.k.d.Notify = sink
	r.fill()
	r.k.noteFull(t.Context())
	if n := len(sink.sent()); n != 0 {
		t.Errorf("notes = %d, want none", n)
	}
}

// see SCENARIOS LD-2: with enforce a keeper that cannot count the live workers names no host, so the start fails closed.
func TestLD2AnUnreadableStoreHoldsTheStart(t *testing.T) {
	r, _ := enforceRig(t)
	r.reads(idle)
	if err := r.st.Close(); err != nil {
		t.Fatal(err)
	}
	p, _ := r.live.Current().Project(loadRemote)
	at, err := r.k.Watch(t.Context(), model.Task{ID: "t1", Project: loadRemote}, p, hostload.ClassOrdinary,
		sched.Placement{Host: loadHost, Candidates: []sched.Candidate{{Host: loadHost}}}, nil)
	if err == nil || !strings.Contains(err.Error(), loadHost) || at.Host != "" {
		t.Errorf("answer = %+v, %v; want no host beside an error that names host-a", at, err)
	}
}

// see SCENARIOS LD-8: the note says full only of a full host, and counts the waiting tasks in words.
func TestLD8TheNoteText(t *testing.T) {
	for _, c := range []struct {
		name    string
		state   model.HostLoadState
		waiting []string
		want    string
	}{
		{"LD-8_full_two_tasks", model.HostLoadFull, []string{"t1", "t2"},
			"host host-a has been full for 30 min (load 1.2 per core, limit 1.0); 2 tasks wait for it: t1, t2. " +
				"Load from outside fanin does not clear by waiting."},
		{"LD-8_unknown_one_task", model.HostLoadUnknown, []string{"t1"},
			"host host-a has had no usable load reading for 30 min (no reading for 2 min); 1 task waits for it: t1. " +
				"Load from outside fanin does not clear by waiting."},
	} {
		t.Run(c.name, func(t *testing.T) {
			words := "load 1.2 per core, limit 1.0"
			if c.state == model.HostLoadUnknown {
				words = "no reading for 2 min"
			}
			if got := fullNoteText(loadHost, 30, c.state, words, c.waiting); got != c.want {
				t.Errorf("note = %q, want %q", got, c.want)
			}
		})
	}
}
