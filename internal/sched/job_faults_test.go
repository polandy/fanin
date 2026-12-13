package sched

import (
	"bytes"
	"regexp"
	"runtime"
	"strconv"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/arbiter"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// createdIn is the trailer of a goroutine stack that names the goroutine that started it.
var createdIn = regexp.MustCompile(`created by .* in goroutine ([0-9]+)\n`)

// fakeGoroutines holds the goroutines inside a fake's own store read, which no fault counts.
var fakeGoroutines sync.Map

// inFake marks the current goroutine as inside a fake until the returned func runs.
func inFake() func() {
	id := goroutineID()
	fakeGoroutines.Store(id, true)
	return func() { fakeGoroutines.Delete(id) }
}

// counts reports whether the current goroutine makes the calls f counts: the loop's own, or with jobs a goroutine
// the loop started.
func (f *storeFault) counts() bool {
	id := goroutineID()
	if _, ok := fakeGoroutines.Load(id); ok {
		return false
	}
	if f.jobs {
		id = parentID()
	}
	v, ok := loopGoroutines.Load(id)
	return ok && v == errorReporter(f.t)
}

// parentID is the ID of the goroutine that started the current one, 0 for none.
func parentID() uint64 {
	buf := make([]byte, 1<<14)
	for {
		n := runtime.Stack(buf, false)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	m := createdIn.FindAllSubmatch(append(bytes.TrimSpace(buf), '\n'), -1)
	if len(m) == 0 {
		return 0
	}
	id, err := strconv.ParseUint(string(m[len(m)-1][1]), 10, 64)
	if err != nil {
		panic("sched test: unreadable goroutine trailer: " + err.Error())
	}
	return id
}

// see SCENARIOS WD-8
func TestJobFaultSweep(t *testing.T) {
	parallel(t)
	for _, c := range []struct {
		name string
		opt  func(*storeFault) store.Option
	}{
		{faultRead, func(f *storeFault) store.Option { f.jobs, f.wholePass = true, true; return store.WithReadHook(f.read) }},
		{faultWrite, func(f *storeFault) store.Option {
			f.jobs, f.wholePass = true, true
			return store.WithWriteHook(f.write)
		}},
	} {
		for _, rc := range []struct {
			name string
			rig  faultRig
		}{{"merge", mergeFaultRig}, {"scope_widen", widenFaultRig}, {"review", reviewFaultRig}} {
			t.Run("WD-8_each_"+c.name+"_of_a_"+rc.name+"_job_is_retried", func(t *testing.T) {
				base := resultUnder(t, rc.rig, c.opt, donePR, 0, "")
				want, total := base.state, base.calls
				if total == 0 {
					t.Fatal("the task made no store call off the loop")
				}
				for at := int64(1); at <= total; at += faultStride(total) {
					// a lost hook end keeps the merge hold for the owner: the deploy state is unknown (fail closed)
					if got := resultUnder(t, rc.rig, c.opt, donePR, at, want); got.state != want && !got.held {
						t.Errorf("fault at job store call %d of %d: task ends %s with no hold, want %s as without a fault",
							at, total, got.state, want)
					}
				}
			})
		}
	}
}

// widenFaultRig is a widen rig whose PR lists files outside the task's allowed paths, all widenable.
func widenFaultRig(t *testing.T) (*harness, func() model.Run) {
	r, _ := widenRig(t, widenConfig(), plainFiles)
	return r.harness, func() model.Run { return r.startScoped("a1", widenBase) }
}

// reviewFaultRig is a review rig whose PR gets a ready review on its first head.
func reviewFaultRig(t *testing.T) (*harness, func() model.Run) {
	r, _ := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
	return r.harness, func() model.Run { return r.startPR("a1", "") }
}

// arbiterFaultRig is an arbiter rig two stuck rounds in; the swept report escalates the ledger to the arbiter.
func arbiterFaultRig(t *testing.T) (*harness, func() model.Run) {
	ar := &fakeArbiter{rulings: []arbiter.Result{ruled(false, confirm("B1"))}}
	r := arbiterRig(t, "recommend", ar, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
	return r.harness, func() model.Run {
		run := r.startPR("a1", "")
		r.blockerRound(run, 1)
		r.blockerRound(run, 2)
		r.f.answer(noReviewPR("h3"))
		return run
	}
}
