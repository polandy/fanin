package sched

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// bareHarness is a harness with a loop that never waits: only background work can move its driver.
func bareHarness(t *testing.T) *harness {
	h := &harness{t: t, s: &Scheduler{}, waiting: make(chan struct{}), ended: make(signal, 1), past: make(chan struct{})}
	h.s.backgroundEnded = h.ended.post
	return h
}

// holdBackground starts counted background work that ends once release is called.
func (h *harness) holdBackground() (release func()) {
	held := make(chan struct{})
	h.s.goCounted(h.t.Context(), slog.New(slog.DiscardHandler), func(context.Context) { <-held })
	return func() { close(held) }
}

// TestHarnessWaitsOnASignal covers the waits of quality.md, "Scheduler test harness".
func TestHarnessWaitsOnASignal(t *testing.T) {
	parallel(t)
	t.Run("a_wait_for_background_work_looks_again_only_when_some_of_it_ended", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := bareHarness(t)
			first, second := h.holdBackground(), h.holdBackground()
			looks, most := 0, 1
			done := make(chan struct{})
			go func() {
				defer close(done)
				h.untilOff(func() bool {
					looks++
					if looks > most {
						t.Errorf("looks = %d with nothing ended since the last, want %d: the wait spins", looks, most)
						return true
					}
					return h.s.background.Load() == 0
				})
			}()
			for _, release := range []func(){first, second} {
				synctest.Wait()
				if looks != most {
					t.Errorf("looks = %d, want %d", looks, most)
				}
				most++
				release()
			}
			<-done
			if looks != most {
				t.Errorf("looks = %d after both ended, want %d", looks, most)
			}
		})
	})

	t.Run("a_drain_and_a_calm_end_with_the_last_background_work", func(t *testing.T) {
		for name, wait := range map[string]func(*harness){
			"drain": (*harness).drain,
			"calm": func(h *harness) {
				if !(&idleRig{harness: h}).calm() {
					t.Error("calm = false with no loop wait, want true")
				}
			},
		} {
			synctest.Test(t, func(t *testing.T) {
				h := bareHarness(t)
				first, second := h.holdBackground(), h.holdBackground()
				left := int64(-1)
				go func() {
					wait(h)
					left = h.s.background.Load()
				}()
				first()
				synctest.Wait()
				if left != -1 {
					t.Errorf("%s ended with %d goroutines left, want it to wait for the last", name, left)
				}
				second()
				synctest.Wait()
				if left != 0 {
					t.Errorf("%s left %d goroutines, want it done with 0", name, left)
				}
			})
		}
	})

	t.Run("a_late_answer_comes_once_the_driver_waits_for_background_work", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := bareHarness(t)
			answered := false
			h.s.goCounted(t.Context(), slog.New(slog.DiscardHandler), func(context.Context) {
				h.late()
				answered = true
			})
			synctest.Wait()
			if answered {
				t.Error("the call answered before the driver waited for it, want it held")
			}
			h.movedOn()
			if !answered {
				t.Error("movedOn returned before the held call answered")
			}
			h.late() // every later call answers at once
		})
	})

	t.Run("no_test_of_the_package_yields_in_a_loop", func(t *testing.T) {
		files, err := filepath.Glob("*_test.go")
		if err != nil || len(files) == 0 {
			t.Fatalf("test files = %d, %v; want the package's", len(files), err)
		}
		yield := "Go" + "sched("
		for _, name := range files {
			src, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(src), yield) {
				t.Errorf("%s calls runtime.%s): wait on a signal instead, a spinning wait takes a core from the tests that work", name, yield)
			}
		}
	})
}

// checkQueries runs fn on the loop and returns the store queries of the progress check at the wait after it.
func (h *harness) checkQueries(fn func(context.Context)) int64 {
	h.t.Helper()
	var from, n int64
	h.onLoop(func(ctx context.Context) {
		fn(ctx)
		h.beforeCheck = func() { from = h.st.Queries() }
		h.onWait = func() {
			n = h.st.Queries() - from
			h.beforeCheck, h.onWait = nil, nil
		}
	})
	return n
}

// progressQueries are the store queries of one progress check of a store with one task that reads no table twice for itself.
const progressQueries = 13

// see SCENARIOS WD-8, RP-48
func TestProgressCheckReadsAChangedStore(t *testing.T) {
	parallel(t)
	t.Run("WD-8_the_check_reads_the_rows_again_after_a_write_and_keeps_them_without_one", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.startOwner("a1")
		h.noBackground()
		unchanged := h.checkQueries(func(context.Context) {})
		written := h.checkQueries(func(ctx context.Context) {
			if err := h.touched(ctx); err != nil {
				t.Error(err)
			}
		})
		if unchanged == 0 || unchanged >= written {
			t.Errorf("queries of the check = %d on an unchanged store and %d after a write, want fewer without the write", unchanged, written)
		}
		if written > progressQueries {
			t.Errorf("queries of the check after a write = %d, want at most %d: the phase rows hold the tasks and leases", written, progressQueries)
		}
	})

	t.Run("RP-48_a_phase_broken_after_a_check_is_reported_by_the_next_one", func(t *testing.T) {
		h := newHarness(t, testConfig())
		var found []string
		h.onViolation = func(v string) { found = append(found, v) }
		h.start()
		h.startOwner("a1")
		h.noBackground()
		h.onLoop(func(ctx context.Context) {
			if len(found) != 0 {
				t.Errorf("violations before the write = %q, want none", found)
			}
			rawSQL(t, h.path, `UPDATE tasks SET phase = 'done' WHERE id = 'a1'`)
			if err := h.touched(ctx); err != nil {
				t.Error(err)
			}
		})
		h.onLoop(func(context.Context) {
			if len(found) != 1 || !strings.Contains(found[0], "stored phase") {
				t.Errorf("violations = %q, want the broken phase of a1", found)
			}
		})
	})

	t.Run("RP-48_the_check_sees_a_lease_ended_outside_a_counted_write_and_a_phase_broken_with_it", func(t *testing.T) {
		h := newHarness(t, testConfig())
		var found []string
		h.onViolation = func(v string) { found = append(found, v) }
		h.start()
		h.startOwner("a1")
		h.noBackground()
		var l store.Lease
		h.onLoop(func(ctx context.Context) {
			var err error
			if l, err = h.st.TakeLease(ctx, store.LeaseRequest{Project: projAlpha, TaskID: "a1",
				Kind: model.LeaseReview, Term: LeaseSlack}); err != nil {
				t.Error(err)
			}
		})
		h.onLoop(func(ctx context.Context) {
			if !h.snap.leases[l.Token] || len(found) != 0 {
				t.Errorf("lease seen = %t, violations = %q; want the lease seen and none", h.snap.leases[l.Token], found)
			}
			if ended, err := h.st.EndLease(ctx, l); err != nil || !ended {
				t.Errorf("EndLease = %t, %v; want it ended", ended, err)
			}
			rawSQL(t, h.path, `UPDATE tasks SET phase = 'done' WHERE id = 'a1'`)
		})
		h.onLoop(func(context.Context) {
			if h.snap.leases[l.Token] {
				t.Error("the check still sees the ended lease")
			}
			if len(found) != 1 || !strings.Contains(found[0], "stored phase") {
				t.Errorf("violations = %q, want the broken phase of a1", found)
			}
		})
	})
}
