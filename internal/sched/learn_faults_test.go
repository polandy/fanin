package sched

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// The query fragments the learn fault tests fail.
const (
	qLearnRows   = "FROM learn_tasks l JOIN"
	qRedCauses   = "(? = '' OR e.project_id = "
	qRedEvidence = "e.at <= ?\n\t\tAND e.project_id = "
	qNextTaskID  = "SELECT COUNT(*) FROM tasks WHERE project = ?"
	qLessons     = "FROM learn_entries WHERE"
)

// learnRig is a bare scheduler on its own store whose read hook fails the nth query holding frag.
type learnRig struct {
	t    *testing.T
	s    *Scheduler
	st   *store.Store
	path string
	mu   sync.Mutex
	frag string
	nth  int
	seen int
	// onRead runs once before the first query holding frag when nth is 0.
	onRead func()
}

func newLearnRig(t *testing.T, owner Questions) *learnRig {
	t.Helper()
	r := &learnRig{t: t, path: storetest.Path(t)}
	clk := clock.NewManual(epoch)
	var err error
	r.st, err = store.Open(t.Context(), r.path, clk, store.WithoutSync(), store.WithReadHook(r.read))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.st.Close(); err != nil {
			t.Error(err)
		}
	})
	r.s = &Scheduler{d: Deps{Store: r.st, Clock: clk, Owner: owner, Log: slog.New(slog.DiscardHandler)}}
	return r
}

func (r *learnRig) read(query string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frag == "" || !strings.Contains(query, r.frag) {
		return nil
	}
	r.seen++
	if r.nth == 0 && r.onRead != nil {
		f := r.onRead
		r.onRead = nil
		f()
	}
	if r.seen == r.nth {
		return errStoreFault
	}
	return nil
}

// failQuery fails the nth query holding frag from now on.
func (r *learnRig) failQuery(frag string, nth int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.frag, r.nth, r.seen = frag, nth, 0
}

// sql runs stmt on a second connection to the rig's store file.
func (r *learnRig) sql(stmt string) {
	r.t.Helper()
	db, err := sql.Open("sqlite", "file:"+r.path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		r.t.Fatal(err)
	}
	_, err = db.ExecContext(context.Background(), stmt)
	if err := errors.Join(err, db.Close()); err != nil {
		r.t.Fatal(err)
	}
}

// reds appends n red verdicts of cause in project alpha.
func (r *learnRig) reds(n int, cause model.RedCause) {
	r.t.Helper()
	err := r.st.Transition(r.t.Context(), func(ctx context.Context, tx *store.Tx) error {
		for i := range n {
			if _, err := tx.AppendEvent(ctx, learnRedOf(r.t, model.TaskID("z"+string(rune('1'+i))), 40+i, cause)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *learnRig) rows() []model.LearnRow {
	r.t.Helper()
	rows, err := r.st.LearnOf(r.t.Context(), projAlpha, model.RedLint)
	if err != nil {
		r.t.Fatal(err)
	}
	return rows
}

func learnProject() config.Project { return learnConfig(testConfig()).Projects[0] }

// TestLearnFaults: an unreadable or unwritable store is an error of the trigger and queues nothing (SCENARIOS LR-1).
func TestLearnFaults(t *testing.T) {
	for _, tc := range []struct {
		name, frag string
		nth        int
	}{
		{"LR-1_unreadable_learn_rows", qLearnRows, 1},
		{"LR-1_unreadable_red_causes", qRedCauses, 1},
		{"LR-1_unreadable_evidence", qRedEvidence, 1},
		{"LR-1_unreadable_learn_rows_in_the_transaction", qLearnRows, 2},
		{"LR-1_unreadable_task_count", qNextTaskID, 1},
		{"LR-4_unreadable_lessons_memory", qLessons, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newLearnRig(t, nil)
			r.reds(3, model.RedLint)
			r.failQuery(tc.frag, tc.nth)
			p := learnProject()
			p.Lessons.MemoryChars = 1500
			if err := r.s.learn(t.Context(), p, model.RedLint); !errors.Is(err, errStoreFault) {
				t.Errorf("learn = %v, want the store fault", err)
			}
			r.failQuery("", 0)
			if got := r.rows(); len(got) != 0 {
				t.Errorf("learn rows = %v, want none", got)
			}
		})
	}
	t.Run("LR-1_an_unwritable_task_is_an_error", func(t *testing.T) {
		r := newLearnRig(t, nil)
		r.reds(3, model.RedLint)
		r.sql(`CREATE TRIGGER fault_tasks BEFORE INSERT ON tasks BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		if err := r.s.learn(t.Context(), learnProject(), model.RedLint); err == nil {
			t.Error("learn on an unwritable store = nil, want an error")
		}
		if got := r.rows(); len(got) != 0 {
			t.Errorf("learn rows = %v, want none", got)
		}
	})
	t.Run("LR-2_a_learn_task_created_meanwhile_wins", func(t *testing.T) {
		r := newLearnRig(t, nil)
		r.reds(3, model.RedLint)
		r.mu.Lock()
		r.frag, r.onRead = qRedEvidence, func() {
			r.sql(`INSERT INTO tasks (id, project, title, prompt, shape, state, owner_task, after_ids, owner_model,
				project_model, picked_model, created_at, updated_at, worker_kind, allowed_paths, branch, pr, priority,
				labels, upgrade, chosen_model, model_rule, fix_lane, superseded_by, fix_lane_seq, milestone, size, rank)
				VALUES ('alpha-x', 'alpha', 't', 'p', 'pr', 'queued', 1, '[]', '', '', '', 1, 1, '', '[]', '', 0,
				'normal', '[]', 0, '', '', 0, '', 0, '', '', 1)`)
			r.sql(`INSERT INTO learn_tasks (task_id, project, cause, count, threshold, window_seconds, created_at)
				VALUES ('alpha-x', 'alpha', 'lint', 3, 3, 3600, 1)`)
		}
		r.mu.Unlock()
		if err := r.s.learn(t.Context(), learnProject(), model.RedLint); err != nil {
			t.Fatal(err)
		}
		if got := r.rows(); len(got) != 1 || got[0].TaskID != "alpha-x" {
			t.Errorf("learn rows = %+v, want only the one created meanwhile", got)
		}
	})
}

// TestLearnOwnerFaults: the backlog learn task without an owner channel asks nobody; a failed question is an error.
func TestLearnOwnerFaults(t *testing.T) {
	noPaths := func() config.Project {
		p, on := learnProject(), true
		p.Learn.Enabled, p.Learn.AllowedPaths = &on, nil
		return p
	}
	t.Run("LR-6_no_owner_channel_parks_the_task_silently", func(t *testing.T) {
		r := newLearnRig(t, nil)
		r.reds(3, model.RedLint)
		if err := r.s.learn(t.Context(), noPaths(), model.RedLint); err != nil {
			t.Fatal(err)
		}
		if got := r.rows(); len(got) != 1 || got[0].State != model.TaskBacklog {
			t.Errorf("learn rows = %+v, want one in the backlog", got)
		}
	})
	t.Run("LR-6_a_failed_question_is_an_error", func(t *testing.T) {
		nf := &noteFault{}
		nf.ask.Store(true)
		r := newLearnRig(t, nf)
		r.reds(3, model.RedLint)
		if err := r.s.learn(t.Context(), noPaths(), model.RedLint); !errors.Is(err, errNote) {
			t.Errorf("learn = %v, want the note failure", err)
		}
	})
	for _, col := range []string{"allowed_paths", "state"} {
		t.Run("LR-6_an_unwritable_promotion_of_"+col+"_is_an_error", func(t *testing.T) {
			r := newLearnRig(t, nil)
			r.reds(3, model.RedLint)
			if err := r.s.learn(t.Context(), noPaths(), model.RedLint); err != nil {
				t.Fatal(err)
			}
			r.sql(`CREATE TRIGGER fault_promote BEFORE UPDATE OF ` + col +
				` ON tasks BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
			if err := r.s.learn(t.Context(), learnProject(), model.RedLint); err == nil {
				t.Error("promote on an unwritable store = nil, want an error")
			}
			if got := r.rows(); len(got) != 1 || got[0].State != model.TaskBacklog {
				t.Errorf("learn rows = %+v, want the task still in the backlog", got)
			}
		})
	}
}

// TestBR7UnreadableTaskLog: it is an error, not a resume. Only the fault sweep reached this read, so coverage moved.
func TestBR7UnreadableTaskLog(t *testing.T) {
	r := newLearnRig(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	resumed, err := r.s.restartResume(ctx, config.Project{}, model.Task{ID: "a1"}, model.Run{}, model.Result{})
	if !errors.Is(err, context.Canceled) || resumed {
		t.Fatalf("restartResume = %t, %v, want false and context.Canceled", resumed, err)
	}
}
