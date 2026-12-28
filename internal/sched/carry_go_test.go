package sched

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// mergeOnlyBranches answers OnlyMerges with only and records the heads it was asked about.
type mergeOnlyBranches struct {
	fakeBranchWork
	only bool
	err  error
	asks [][2]string
}

func (b *mergeOnlyBranches) OnlyMerges(_ context.Context, _ config.Project, _, from, to string) (bool, error) {
	offLoop("BaseMerges.OnlyMerges")
	b.asks = append(b.asks, [2]string{from, to})
	return b.only, b.err
}

// movedRig is a go-policy PR whose first merge the forge refuses as moved while the PR already shows movedHead.
func movedRig(t *testing.T, b *mergeOnlyBranches) *mergeRig {
	t.Helper()
	r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitHub, codeFile)
	r.branches = b
	r.m.first = fmt.Errorf("%w: expected head sha didn't match current head ref (HTTP 422)", forge.ErrHeadMoved)
	r.m.during = func() { r.f.answer(movedPR()) }
	r.start()
	r.readyPR()
	r.goMerge("a1")
	return r
}

func TestGoAcrossMovedHead(t *testing.T) {
	parallel(t)
	t.Run("MG-33_a_base_merge_fanind_did_not_make_is_gated_again_and_asks_for_a_go_again", func(t *testing.T) {
		b := &mergeOnlyBranches{only: true}
		r := movedRig(t, b)
		r.verdicts(2)
		r.noBackground()
		if got := r.m.boundHeads(); len(got) != 1 {
			t.Errorf("bound heads = %q, want only the refused attempt", got)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want %s and no owner question for the refusal", got, model.TaskGating)
		}
		if got := r.events("a1", model.EventGoEnded); len(got) != 1 {
			t.Errorf("go_ended = %q, want one", got)
		}
		if len(b.asks) == 0 || b.asks[0][1] != movedHead {
			t.Errorf("OnlyMerges asks = %v, want one for %s", b.asks, movedHead)
		}
	})
	t.Run("MG-33_a_content_commit_after_the_go_asks_for_a_go_again", func(t *testing.T) {
		r := movedRig(t, &mergeOnlyBranches{only: false})
		r.verdicts(2)
		r.quiet()
		if got := r.m.boundHeads(); len(got) != 1 {
			t.Errorf("bound heads = %q, want only the refused attempt", got)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want %s", got, model.TaskGating)
		}
	})
	t.Run("MG-33_an_unreadable_history_asks_for_a_go_again", func(t *testing.T) {
		r := movedRig(t, &mergeOnlyBranches{err: fmt.Errorf("git fetch: offline")})
		r.verdicts(2)
		r.quiet()
		if got := r.m.boundHeads(); len(got) != 1 {
			t.Errorf("bound heads = %q, want only the refused attempt", got)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want %s", got, model.TaskGating)
		}
	})
}

// carryStore is a real store holding task a1 of projAlpha.
func carryStore(t *testing.T, clk clock.Clock) *store.Store {
	t.Helper()
	st := storetest.Open(t, clk)
	if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: "a1", Project: projAlpha, Shape: model.ShapePR, Title: "carry"})
	}); err != nil {
		t.Fatal(err)
	}
	return st
}

// Every return of baseMergedHead and the calls below it is driven here, so no run's coverage of them hangs on timing.
func TestBaseMergedHead(t *testing.T) {
	closed := movedPR()
	closed.State = forge.StateClosed
	for _, tc := range []struct {
		name       string
		noGates    bool
		gatesErr   error
		pr         forge.PR
		prErr      error
		branches   BranchWork
		noTask     bool
		workerKind string
		want       string
		wantLog    string
	}{
		{name: "MG-33_a_base_only_move_carries_the_new_head", pr: movedPR(), want: movedHead},
		{name: "MG-33_without_a_gate_nothing_is_carried", noGates: true},
		{name: "MG-33_an_unreadable_forge_carries_no_go", gatesErr: errUnitForge, wantLog: errUnitForge.Error()},
		{name: "MG-33_an_unreadable_PR_carries_no_go", prErr: errUnitForge, wantLog: "read the head"},
		{name: "MG-33_a_closed_PR_carries_no_go", pr: closed},
		{name: "MG-33_an_unmoved_head_carries_nothing", pr: greenPR()},
		{name: "MG-33_branch_work_that_cannot_compare_carries_no_go", pr: movedPR(), branches: &fakeBranchWork{},
			wantLog: "more than a base merge"},
		{name: "MG-33_an_unreadable_task_carries_no_go", pr: movedPR(), noTask: true, wantLog: "read task a1"},
		{name: "MG-33_a_task_without_a_worktree_carries_no_go", pr: movedPR(), workerKind: kindOC,
			wantLog: "more than a base merge"},
		{name: "MG-33_an_unreadable_history_carries_no_go", pr: movedPR(),
			branches: &mergeOnlyBranches{err: errUnitForge}, wantLog: errUnitForge.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clk := clock.NewManual(epoch)
			var st *store.Store
			if tc.noTask {
				st = closedStore(t, clk)
			} else {
				st = carryStore(t, clk)
			}
			var log strings.Builder
			d := Deps{Store: st, Branches: tc.branches, Log: slog.New(slog.NewTextHandler(&log, nil))}
			if !tc.noGates {
				d.Gates = &fakeGates{forge: &fakeForge{prs: []forge.PR{tc.pr}, errs: []error{tc.prErr}}, err: tc.gatesErr}
			}
			if d.Branches == nil {
				d.Branches = &mergeOnlyBranches{only: true}
			}
			s := &Scheduler{d: d}
			j := mergeJob{p: config.Project{Name: projAlpha, Path: pathAlpha, WorkerKind: tc.workerKind},
				run: model.Run{ID: "r1", TaskID: "a1"}, pr: prNumber}
			if got := s.baseMergedHead(t.Context(), j, greenPR().HeadSHA); got != tc.want {
				t.Errorf("baseMergedHead = %q, want %q", got, tc.want)
			}
			if !strings.Contains(log.String(), tc.wantLog) {
				t.Errorf("log = %q, want %q", log.String(), tc.wantLog)
			}
		})
	}
}

func TestUnreadableWorktreeIsNoOwnSync(t *testing.T) {
	parallel(t)
	t.Run("MG-37_an_unreadable_worktree_is_no_own_sync", func(t *testing.T) {
		for _, tc := range []struct {
			broken        bool
			want, wantLog string
		}{{false, movedHead, ""}, {true, "", "read the open worktrees"}} {
			path := storetest.Path(t)
			st := storetest.OpenFile(t, path, clock.NewManual(epoch), nil)
			if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
				return tx.CreateTask(ctx, model.Task{ID: "a1", Project: projAlpha, Shape: model.ShapePR, Title: "carry"})
			}); err != nil {
				t.Fatal(err)
			}
			if tc.broken {
				db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=synchronous(OFF)")
				if err != nil {
					t.Fatal(err)
				}
				_, err = db.ExecContext(t.Context(), "ALTER TABLE resources RENAME TO resources_aside")
				if cerr := db.Close(); err != nil || cerr != nil {
					t.Fatal(err, cerr)
				}
			}
			var log strings.Builder
			s := &Scheduler{d: Deps{Store: st, Branches: &mergeOnlyBranches{only: true},
				Gates: &fakeGates{forge: &fakeForge{prs: []forge.PR{movedPR()}, errs: []error{nil}}},
				Log:   slog.New(slog.NewTextHandler(&log, nil))}}
			j := mergeJob{p: config.Project{Name: projAlpha, Path: pathAlpha}, run: model.Run{ID: "r1", TaskID: "a1"},
				pr: prNumber}
			if got := s.baseMergedHead(t.Context(), j, greenPR().HeadSHA); got != tc.want {
				t.Errorf("broken %t: baseMergedHead = %q, want %q", tc.broken, got, tc.want)
			}
			if !strings.Contains(log.String(), tc.wantLog) {
				t.Errorf("broken %t: log = %q, want %q", tc.broken, log.String(), tc.wantLog)
			}
		}
	})
}
