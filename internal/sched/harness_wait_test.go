package sched

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
)

// bareHarness is a harness with a loop that never waits: only background work can move its driver.
func bareHarness(t *testing.T) *harness {
	return &harness{t: t, s: &Scheduler{}, waiting: make(chan struct{})}
}

// holdBackground starts counted background work that ends once release is called.
func (h *harness) holdBackground() (release func()) {
	held := make(chan struct{})
	h.s.goCounted(h.t.Context(), slog.New(slog.DiscardHandler), func(context.Context) { <-held })
	return func() { close(held) }
}

// see SCENARIOS WD-8
func TestHarnessWaitsOnASignal(t *testing.T) {
	t.Run("WD-8_a_wait_for_background_work_looks_again_only_when_some_of_it_ended", func(t *testing.T) {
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

	t.Run("WD-8_no_test_of_the_package_yields_in_a_loop", func(t *testing.T) {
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

// see SCENARIOS WD-8
func TestProgressCheckReadsAChangedStore(t *testing.T) {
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
	})

	t.Run("WD-8_a_phase_broken_after_a_check_is_reported_by_the_next_one", func(t *testing.T) {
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
}
