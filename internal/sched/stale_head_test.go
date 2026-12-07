package sched

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

var errCompare = errors.New("compare: HTTP 502")

// fakeBaseSync answers how far each head is behind the base and records the branch updates; an update moves the PR
// to movedPR, which contains the base.
type fakeBaseSync struct {
	mu      sync.Mutex
	behind  map[string]int
	err     error
	f       *fakeForge
	updates []string
}

func (b *fakeBaseSync) Behind(_ context.Context, _ config.Project, _ int, head string) (int, error) {
	offLoop("BaseSync.Behind")
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.behind[head], b.err
}

func (b *fakeBaseSync) UpdateBranch(_ context.Context, _ config.Project, _ int, head string) error {
	offLoop("BaseSync.UpdateBranch")
	b.mu.Lock()
	b.updates = append(b.updates, head)
	b.mu.Unlock()
	b.f.answer(movedPR())
	return nil
}

func (b *fakeBaseSync) updated() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.updates...)
}

// staleRig is a PR rig whose green head is behind the base by behind commits.
func staleRig(t *testing.T, behind int, err error) (*mergeRig, *fakeBaseSync) {
	t.Helper()
	r := prRig(t, mergeConfig())
	bs := &fakeBaseSync{behind: map[string]int{greenPR().HeadSHA: behind}, err: err, f: r.f}
	r.baseSync = bs
	r.start()
	r.report(r.startPR("a1", ""), donePR)
	return r, bs
}

func TestStaleHeadMerge(t *testing.T) {
	t.Run("MG-29_a_head_behind_the_base_is_not_merged_the_branch_is_updated_and_the_new_head_merges", func(t *testing.T) {
		r, bs := staleRig(t, 2, nil)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{greenPR().HeadSHA}, bs.updated()); diff != "" {
			t.Errorf("branch updates (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{movedHead}, r.m.boundHeads()); diff != "" {
			t.Errorf("merged heads (-want +got):\n%s", diff)
		}
		if v := r.events("a1", model.EventGateVerdict); len(v) != 2 {
			t.Errorf("verdicts = %q, want one for each head", v)
		}
	})

	t.Run("MG-29_an_unreadable_compare_merges_nothing_and_asks_the_owner", func(t *testing.T) {
		r, bs := staleRig(t, 0, errCompare)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.Contains(got, errCompare.Error()) {
			t.Errorf("task detail = %q, want the compare error", got)
		}
		if got := r.m.boundHeads(); len(got) != 0 {
			t.Errorf("merge calls = %q, want none", got)
		}
		if got := bs.updated(); len(got) != 0 {
			t.Errorf("branch updates = %q, want none", got)
		}
	})

	t.Run("MG-29_a_head_that_contains_the_base_merges_without_an_update", func(t *testing.T) {
		r, bs := staleRig(t, 0, nil)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := bs.updated(); len(got) != 0 {
			t.Errorf("branch updates = %q, want none", got)
		}
		if diff := cmp.Diff([]string{greenPR().HeadSHA}, r.m.boundHeads()); diff != "" {
			t.Errorf("merged heads (-want +got):\n%s", diff)
		}
	})
}
