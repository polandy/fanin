package sched

import (
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// gatePhases lists the phases the task's gate_phase events name, oldest first.
func (h *harness) gatePhases(id model.TaskID) []string {
	h.t.Helper()
	var out []string
	for _, ev := range h.eventsOf(id, model.EventGatePhase) {
		out = append(out, ev.Attrs[model.AttrGatePhase])
	}
	return out
}

// gateRecord reads the task's stored gate record; it fails the test when there is none.
func (h *harness) gateRecord(id model.TaskID) model.GateRecord {
	h.t.Helper()
	rec, ok, err := h.st.GateRecord(h.t.Context(), id)
	if err != nil || !ok {
		h.t.Fatalf("gate record of %s: ok %v, %v", id, ok, err)
	}
	return rec
}

// readsAgain fires the gate's next read and waits until the forge was read once more.
func (r *mergeRig) readsAgain() {
	r.t.Helper()
	reads := r.f.prReads()
	r.noBackground()
	r.advance(gate.WatchInterval)
	r.until(func() bool { return r.f.prReads() > reads })
	r.quiet()
}

func TestGatePhaseRecord(t *testing.T) {
	parallel(t)
	t.Run("GH-86_identical_reads_write_no_event_a_new_phase_writes_one", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r := prRig(t, cfg, pendingPR())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return len(r.gatePhases("a1")) == 1 })
		first := r.gateRecord("a1")
		reads := r.f.prReads()
		for range 3 {
			r.readsAgain()
		}
		if got := r.f.prReads() - reads; got < 3 {
			t.Fatalf("GH-86: %d more reads, want at least 3", got)
		}
		if got := r.gatePhases("a1"); len(got) != 1 || got[0] != string(model.GatePhaseCI) {
			t.Errorf("GH-86: gate_phase events after identical reads = %q, want one %s", got, model.GatePhaseCI)
		}
		if got := r.gateRecord("a1"); !got.ReadAt.Equal(first.ReadAt) || !got.Since.Equal(first.Since) {
			t.Errorf("GH-86: identical reads rewrote the record: %+v, want %+v", got, first)
		}
		rec := r.gateRecord("a1").Reading
		if rec.CI != model.GateCIRunning || rec.Green != 0 || rec.Total != 1 || rec.Review != model.GateReviewReady ||
			rec.Head != headFirst {
			t.Errorf("GH-84: reading = %+v, want CI running 0 of 1 with a ready review on abc123", rec)
		}
		r.f.answer(redPR())
		r.readsAgain()
		r.until(func() bool { return len(r.gatePhases("a1")) == 2 })
		if got := r.gatePhases("a1"); got[1] != string(model.GatePhaseFixing) {
			t.Errorf("GH-86: phases = %q, want %s second", got, model.GatePhaseFixing)
		}
	})

	t.Run("GH-88_an_unreadable_read_is_the_phase_unreadable", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r := prRig(t, cfg, pendingPR(), pendingPR(), pendingPR())
		r.f.errs = []error{nil, errors.New("forge answered 502"), nil}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return len(r.gatePhases("a1")) == 1 })
		r.quiet()
		r.noBackground()
		r.advance(gate.RetryInterval)
		r.until(func() bool { return len(r.gatePhases("a1")) == 2 })
		rec := r.gateRecord("a1")
		if rec.Phase != model.GatePhaseUnreadable || !rec.Reading.Unreadable || rec.Reading.CI != model.GateCIUnknown ||
			rec.Reading.Head != headFirst {
			t.Errorf("GH-88: record = %+v, want unreadable with every condition unknown on abc123", rec)
		}
		r.quiet()
		r.noBackground()
		r.advance(gate.RetryInterval)
		r.until(func() bool { return len(r.gatePhases("a1")) == 3 })
		want := []string{string(model.GatePhaseCI), string(model.GatePhaseUnreadable), string(model.GatePhaseCI)}
		if got := r.gatePhases("a1"); len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
			t.Errorf("GH-88: phases = %q, want %q", got, want)
		}
	})

	t.Run("GH-87_after_a_restart_an_identical_read_writes_no_event", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r := prRig(t, cfg, pendingPR())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(func() bool { return len(r.gatePhases("a1")) == 1 })
		before := r.gateRecord("a1")
		r.quiet()
		r.noBackground()
		r.restart()
		r.readsAgain()
		r.readsAgain()
		if got := r.gatePhases("a1"); len(got) != 1 {
			t.Errorf("GH-87: phases after the restart = %q, want the one from before", got)
		}
		if got := r.gateRecord("a1"); got.Phase != before.Phase || !got.Since.Equal(before.Since) {
			t.Errorf("GH-87: record after the restart = %+v, want %+v", got, before)
		}
	})
}
