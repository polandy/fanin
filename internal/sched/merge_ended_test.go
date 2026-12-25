package sched

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// TestMergeEndedStale: a merge end that arrives after its context ended, its lease ended or its task ended is
// dropped: no retryDone, no state change (see SCENARIOS MG-32).
func TestMergeEndedStale(t *testing.T) {
	parallel(t)
	const sentinel = 2
	key := retryKey{"a1", model.LeaseMerge}
	tests := []struct {
		name string
		// stale breaks the precondition of the end; it returns the context mergeEnded runs with.
		stale func(r *mergeRig, ctx context.Context, j mergeJob) context.Context
		// leaseLeft is whether the lease must still be in flight after the call.
		leaseLeft bool
	}{
		{"MG-32_cancelled_context", func(_ *mergeRig, ctx context.Context, _ mergeJob) context.Context {
			ctx, cancel := context.WithCancel(ctx)
			cancel()
			return ctx
		}, true},
		{"MG-32_lease_already_ended", func(r *mergeRig, ctx context.Context, j mergeJob) context.Context {
			if _, err := r.st.EndLease(ctx, j.lease); err != nil {
				t.Error(err)
			}
			return ctx
		}, false},
		{"MG-32_task_gone", func(r *mergeRig, ctx context.Context, _ mergeJob) context.Context {
			if err := r.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				return tx.SetTaskState(ctx, "a1", model.TaskCanceled, "owner")
			}); err != nil {
				t.Error(err)
			}
			return ctx
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newMergeRig(t, mergeConfig())
			r.start()
			r.startAnalysis("a1")
			var inflight bool
			var attempts int
			r.onLoop(func(ctx context.Context) {
				j := mergeJob{p: r.alpha(), run: model.Run{ID: RunID("a1", 1), TaskID: "a1"}, pr: prNumber}
				l, _, err := r.s.takeLeaseAt(ctx, j.p, "a1", model.LeaseMerge, j.ref(), "", nil)
				if err != nil {
					t.Error(err)
					return
				}
				j.lease = l
				r.s.retries.attempts = map[retryKey]int{key: sentinel}
				r.s.mergeEnded(tt.stale(r, ctx, j), j, mergeEnd{})
				_, inflight = r.s.inflight[l.Token]
				attempts = r.s.retries.attempts[key]
			})
			if attempts != sentinel {
				t.Errorf("retry attempts of a1 = %d, want %d: the stale end must not clear them", attempts, sentinel)
			}
			if inflight != tt.leaseLeft {
				t.Errorf("lease in flight = %t, want %t", inflight, tt.leaseLeft)
			}
		})
	}
}
