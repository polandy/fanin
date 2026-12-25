package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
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
	// updateErr is the update's answer; only a nil one or forge.ErrHeadMoved moves the PR.
	updateErr error
	// noop leaves the PR head as it was after a successful update.
	noop bool
}

func (b *fakeBaseSync) Behind(_ context.Context, _ config.Project, _ int, head string) (int, error) {
	offLoop("BaseSync.Behind")
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.behind[head], b.err
}

func (b *fakeBaseSync) UpdateBranch(_ context.Context, _ config.Project, _ int, head string) (string, error) {
	offLoop("BaseSync.UpdateBranch")
	b.mu.Lock()
	b.updates = append(b.updates, head)
	err := b.updateErr
	b.mu.Unlock()
	if !b.noop && (err == nil || errors.Is(err, forge.ErrHeadMoved)) {
		b.f.answer(movedPR())
	}
	return "", err
}

func (b *fakeBaseSync) updated() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.updates...)
}

// staleRig is a PR rig whose green head is behind the base by behind commits.
func staleRig(t *testing.T, behind int, err, updateErr error) (*mergeRig, *fakeBaseSync) {
	t.Helper()
	r := prRig(t, mergeConfig())
	bs := &fakeBaseSync{behind: map[string]int{greenPR().HeadSHA: behind}, err: err, f: r.f, updateErr: updateErr}
	r.baseSync = bs
	r.start()
	r.report(r.startPR("a1", ""), donePR)
	return r, bs
}

func TestStaleHeadMerge(t *testing.T) {
	parallel(t)
	t.Run("MG-29_a_head_behind_the_base_is_not_merged_the_branch_is_updated_and_the_new_head_merges", func(t *testing.T) {
		r, bs := staleRig(t, 2, nil, nil)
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
		r, bs := staleRig(t, 0, errCompare, nil)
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
		r, bs := staleRig(t, 0, nil, nil)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := bs.updated(); len(got) != 0 {
			t.Errorf("branch updates = %q, want none", got)
		}
		if diff := cmp.Diff([]string{greenPR().HeadSHA}, r.m.boundHeads()); diff != "" {
			t.Errorf("merged heads (-want +got):\n%s", diff)
		}
	})
	refused := []struct {
		name string
		err  error
	}{
		{"MG-29_a_branch_update_the_forge_refuses_as_a_conflict_merges_nothing_and_asks_the_owner",
			fmt.Errorf("%w: merge conflict", forge.ErrNotMergeable)},
		{"MG-29_a_failed_branch_update_merges_nothing_and_asks_the_owner", errCompare},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			r, bs := staleRig(t, 1, nil, tc.err)
			r.until(r.taskIn("a1", model.TaskNeedsOwner))
			if got := r.m.boundHeads(); len(got) != 0 {
				t.Errorf("merge calls = %q, want none", got)
			}
			if diff := cmp.Diff([]string{greenPR().HeadSHA}, bs.updated()); diff != "" {
				t.Errorf("branch updates (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("MG-29_a_head_moved_during_the_update_is_gated_again", func(t *testing.T) {
		r, _ := staleRig(t, 1, nil, forge.ErrHeadMoved)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{movedHead}, r.m.boundHeads()); diff != "" {
			t.Errorf("merged heads (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS MG-49: a catch-up the store cannot record is logged; the updated branch is gated again all the same.
func TestCatchUpNotRecorded(t *testing.T) {
	r, bs := staleRig(t, 1, nil, nil)
	r.until(r.taskIn("a1", model.TaskDone))
	if got := len(bs.updated()); got != 1 {
		t.Fatalf("branch updates = %d, want 1", got)
	}
	var logs strings.Builder
	s := &Scheduler{d: Deps{Store: closedStore(t, clock.NewManual(epoch)), Log: slog.New(slog.NewTextHandler(&logs, nil))}}
	s.noteCatchUp(t.Context(), mergeJob{p: config.Project{Name: projAlpha, Base: baseMain},
		run: model.Run{ID: "r1", TaskID: "a1"}, pr: prNumber}, "h1")
	if !strings.Contains(logs.String(), "catch-up not recorded") {
		t.Errorf("log = %q, want the unrecorded catch-up", logs.String())
	}
}
