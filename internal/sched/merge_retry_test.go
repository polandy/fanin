package sched

import (
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// retryAttempts is the merge.retry_attempts of the retry tests, the default.
const retryAttempts = 3

var errStoreDown = errors.New("injected store fault")

// mergeRetryConfig is mergeConfig with the default merge retries.
func mergeRetryConfig() config.Config {
	cfg := mergeConfig()
	cfg.Projects[0].Merge.RetryAttempts = retryAttempts
	return cfg
}

// failWrites fails the first n writes whose op contains match with errStoreDown; every other write goes through.
func failWrites(match string, n int) func(int, string) error {
	var mu sync.Mutex
	failed := 0
	return func(_ int, op string) error {
		mu.Lock()
		defer mu.Unlock()
		if failed < n && strings.Contains(op, match) {
			failed++
			return errStoreDown
		}
		return nil
	}
}

// retries are the reason and attempt of every merge_retried event of id, as "reason/attempt".
func (h *harness) retries(id model.TaskID) []string {
	h.t.Helper()
	evs, err := h.st.Events(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Type == model.EventMergeRetried {
			out = append(out, ev.Attrs[model.AttrReason]+"/"+ev.Attrs[model.AttrAttempt])
		}
	}
	return out
}

// stuckMerge makes the first n merges of r signal on the returned channel and hang until the test ends; with
// mergedFirst the forge shows the PR merged before the first one hangs.
func stuckMerge(t *testing.T, r *mergeRig, n int, mergedFirst bool) chan struct{} {
	t.Helper()
	release := released(t)
	in := make(chan struct{}, 1)
	calls := 0
	r.m.during = func() {
		calls++
		if calls > n {
			return
		}
		if mergedFirst && calls == 1 {
			r.f.mu.Lock()
			for i := range r.f.prs {
				r.f.prs[i].State = forge.StateMerged
			}
			r.f.mu.Unlock()
		}
		in <- struct{}{}
		<-release
	}
	return in
}

// see SCENARIOS MG-22
func TestMergeLeaseRetry(t *testing.T) {
	parallel(t)
	leaseRetry := string(model.RetryMergeLease) + "/1"

	t.Run("MG-22_an_expired_merge_lease_with_the_PR_merged_records_one_merge_and_asks_nothing", func(t *testing.T) {
		r := newMergeRig(t, mergeRetryConfig())
		in := stuckMerge(t, r, 1, true)
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.await(in)
		r.expire(model.LeaseMerge)
		r.until(func() bool { return len(r.retries("a1")) == 1 })
		if got := r.task("a1").State; got == model.TaskNeedsOwner {
			t.Fatal("the owner was asked before the retry")
		}
		r.advance(RetryBackoff)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := len(r.events("a1", model.EventMerged)); got != 1 {
			t.Errorf("merged events = %d, want 1", got)
		}
		if got := len(r.m.boundHeads()); got != 1 {
			t.Errorf("merge calls = %d, want only the stuck one", got)
		}
		if diff := cmp.Diff([]string{leaseRetry}, r.retries("a1")); diff != "" {
			t.Errorf("retries (-want +got):\n%s", diff)
		}
		if got := r.stats.MergeRetries(string(model.RetryMergeLease)); got != 1 {
			t.Errorf("fanin_merge_retries_total{reason=merge_lease} = %d, want 1", got)
		}
	})

	t.Run("MG-22_an_expired_merge_lease_with_the_PR_open_retries_and_merges_once", func(t *testing.T) {
		r := newMergeRig(t, mergeRetryConfig())
		in := stuckMerge(t, r, 1, false)
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.await(in)
		r.expire(model.LeaseMerge)
		r.until(func() bool { return len(r.retries("a1")) == 1 })
		r.advance(RetryBackoff)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := len(r.events("a1", model.EventMerged)); got != 1 {
			t.Errorf("merged events = %d, want 1", got)
		}
		if got := len(r.m.boundHeads()); got != 2 {
			t.Errorf("merge calls = %d, want the stuck one and the retry", got)
		}
	})

	t.Run("MG-22_three_failed_attempts_ask_the_owner_exactly_once", func(t *testing.T) {
		r := newMergeRig(t, mergeRetryConfig())
		in := stuckMerge(t, r, retryAttempts+1, false)
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		for attempt := range retryAttempts {
			r.await(in)
			r.expire(model.LeaseMerge)
			r.until(func() bool { return len(r.retries("a1")) == attempt+1 })
			if got := r.task("a1").State; got == model.TaskNeedsOwner {
				t.Fatalf("the owner was asked after attempt %d of %d", attempt+1, retryAttempts)
			}
			r.advance(RetryBackoff << attempt)
		}
		r.await(in)
		r.expire(model.LeaseMerge)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.quiet()
		want := []string{leaseRetry, string(model.RetryMergeLease) + "/2", string(model.RetryMergeLease) + "/3"}
		if diff := cmp.Diff(want, r.retries("a1")); diff != "" {
			t.Errorf("retries (-want +got):\n%s", diff)
		}
		asked := 0
		for _, d := range r.events("a1", model.EventTaskState) {
			if strings.Contains(d, ErrLeaseExpired.Error()) {
				asked++
			}
		}
		if asked != 1 {
			t.Errorf("owner asked %d times, want once", asked)
		}
		if got := r.lastStateAttrs("a1")[model.AttrMergeGivenUp]; got != model.AttrTrue {
			t.Errorf("task_state %s = %q, want %q: the spent merge frees its lane", model.AttrMergeGivenUp, got, model.AttrTrue)
		}
		if got := r.stats.MergeRetries(string(model.RetryMergeLease)); got != retryAttempts {
			t.Errorf("fanin_merge_retries_total{reason=merge_lease} = %d, want %d", got, retryAttempts)
		}
	})

	t.Run("MG-22_an_unreadable_PR_during_the_retry_is_an_error_never_a_verdict", func(t *testing.T) {
		r := newMergeRig(t, mergeRetryConfig())
		in := stuckMerge(t, r, 1, false)
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.await(in)
		r.f.mu.Lock()
		r.f.prs, r.f.errs, r.f.reads = nil, []error{errBaseCI}, 0
		r.f.mu.Unlock()
		r.expire(model.LeaseMerge)
		r.until(func() bool { return len(r.retries("a1")) == 1 })
		r.advance(RetryBackoff)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if d := r.lastDetail("a1"); !strings.HasPrefix(d, MergeErrorDetail) || !strings.Contains(d, errBaseCI.Error()) {
			t.Errorf("detail = %q, want a merge ERROR naming %q", d, errBaseCI)
		}
		if got := len(r.events("a1", model.EventMerged)); got != 0 {
			t.Errorf("merged events = %d, want none", got)
		}
		if got := len(r.m.boundHeads()); got != 1 {
			t.Errorf("merge calls = %d, want only the stuck one", got)
		}
	})

	t.Run("MG-22_an_expired_pre-go_lease_runs_the_check_again_and_merges", func(t *testing.T) {
		fr := &preGoRunner{out: preGoOut, in: make(chan struct{}, 1), block: make(chan struct{})}
		r := preGoRigWith(t, fr, mergeRetryConfig())
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.await(fr.in)
		r.goMerge("a1")
		r.expire(model.LeasePreGo)
		r.until(func() bool { return len(r.retries("a1")) == 1 })
		r.noMerge()
		fr.unblock()
		r.advance(RetryBackoff)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{string(model.RetryPreGoLease) + "/1"}, r.retries("a1")); diff != "" {
			t.Errorf("retries (-want +got):\n%s", diff)
		}
		if got := len(r.events("a1", model.EventMerged)); got != 1 {
			t.Errorf("merged events = %d, want 1", got)
		}
	})
}

// see SCENARIOS RP-27
func TestMergeStoreRetry(t *testing.T) {
	parallel(t)
	storeRetry := []string{string(model.RetryStoreError) + "/1"}

	t.Run("RP-27_a_store_error_before_the_forge_call_runs_the_merge_again", func(t *testing.T) {
		r := newMergeRig(t, mergeRetryConfig())
		r.storeOpts = []store.Option{store.WithWriteHook(failWrites("AcquireLock", 1))}
		r.reopen()
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(func() bool { return len(r.retries("a1")) == 1 })
		r.noMerge()
		r.advance(RetryBackoff)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := len(r.m.boundHeads()); got != 1 {
			t.Errorf("merge calls = %d, want 1", got)
		}
		if diff := cmp.Diff(storeRetry, r.retries("a1")); diff != "" {
			t.Errorf("retries (-want +got):\n%s", diff)
		}
	})

	t.Run("RP-27_a_store_error_after_the_forge_merge_retries_the_record_with_exactly_one_merge_call", func(t *testing.T) {
		r := newMergeRig(t, mergeRetryConfig())
		r.storeOpts = []store.Option{store.WithWriteHook(failWrites("("+string(model.EventMerged), 2))}
		r.reopen()
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(func() bool { return len(r.retries("a1")) == 1 })
		r.advance(RetryBackoff)
		r.until(func() bool { return len(r.retries("a1")) == 2 })
		r.advance(2 * RetryBackoff)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := len(r.m.boundHeads()); got != 1 {
			t.Errorf("merge calls = %d, want exactly 1", got)
		}
		merged := r.attrs("a1", model.EventMerged)
		if len(merged) != 1 {
			t.Fatalf("merged events = %d, want 1", len(merged))
		}
		if got, want := merged[0][model.AttrHead], r.m.boundHeads()[0]; got != want {
			t.Errorf("merged head = %q, want the forge-merged %q (MG-21)", got, want)
		}
		if got, want := merged[0][model.AttrPR], strconv.Itoa(prNumber); got != want {
			t.Errorf("merged pr = %q, want %q (VF-29)", got, want)
		}
		want := []string{storeRetry[0], string(model.RetryStoreError) + "/2"}
		if diff := cmp.Diff(want, r.retries("a1")); diff != "" {
			t.Errorf("retries (-want +got):\n%s", diff)
		}
		if got := r.stats.MergeRetries(string(model.RetryStoreError)); got != 2 {
			t.Errorf("fanin_merge_retries_total{reason=store_error} = %d, want 2", got)
		}
	})

	t.Run("RP-27_a_failed_append_of_the_merged_event_retries_the_record", func(t *testing.T) {
		r := newMergeRig(t, mergeRetryConfig())
		r.start()
		r.sql(`CREATE TRIGGER fault_merged BEFORE INSERT ON events WHEN NEW.type_id = (SELECT id FROM event_types WHERE name = 'merged')
			BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(func() bool { return len(r.retries("a1")) == 1 })
		r.sql(`DROP TRIGGER fault_merged`)
		r.advance(RetryBackoff)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := len(r.m.boundHeads()); got != 1 {
			t.Errorf("merge calls = %d, want exactly 1", got)
		}
		if got := len(r.events("a1", model.EventMerged)); got != 1 {
			t.Errorf("merged events = %d, want 1", got)
		}
		if diff := cmp.Diff(storeRetry, r.retries("a1")); diff != "" {
			t.Errorf("retries (-want +got):\n%s", diff)
		}
	})
}
