package sched

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

const (
	dupFile = "internal/store/read_test.go"
	dupTest = "TestReadHang"
)

// suspectFix seeds the open fix-lane task of a suspect test in dupFile, with its recorded cause.
func (h *harness) suspectFix(id model.TaskID) {
	h.t.Helper()
	task := ownerTask(id)
	task.Title = SuspectFixTitle + "internal/store." + dupTest
	task.Prompt = task.Title + " hangs in " + dupFile
	task.FixLane = true
	h.addTask(task)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetFixCause(ctx, id, model.CauseOfText("", task.Prompt).WithTests("internal/store."+dupTest))
	})
}

// namingTask seeds a paused owner task whose text names text, so only its expedite can start it.
func (h *harness) namingTask(id model.TaskID, text string) {
	h.t.Helper()
	task := ownerTask(id)
	task.Prompt = text
	h.addTask(task)
	h.sql(`UPDATE tasks SET state = 'paused' WHERE id = '` + string(id) + `'`)
}

func (h *harness) expediteMatched(id model.TaskID, force bool) (model.FixMatch, error) {
	h.t.Helper()
	return owner.New(h.st, noDeliver{}, nil).ExpediteMatched(h.t.Context(), id, expediteWhy, model.ExpediteOpts{Force: force})
}

func TestFixLaneOneTaskPerCause(t *testing.T) {
	parallel(t)
	t.Run("CH-39_expedite_naming_the_file_of_an_open_fix_is_a_duplicate_and_force_enters", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.suspectFix("f1")
		h.namingTask("a2", "The "+dupFile+" suite is flaky, make it deterministic.")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		m, err := h.expediteMatched("a2", false)
		if err != nil {
			t.Fatal(err)
		}
		if m.Task != "f1" || !strings.Contains(m.Why, dupFile) {
			t.Fatalf("match = %+v, want f1 for the shared file %s", m, dupFile)
		}
		h.quiet()
		a2 := h.task("a2")
		if a2.DuplicateOf != "f1" || a2.FixLane || a2.State != model.TaskQueued {
			t.Errorf("a2 = duplicate_of %q, fix_lane %v, state %s; want queued behind f1 outside the lane",
				a2.DuplicateOf, a2.FixLane, a2.State)
		}
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %d, want none for a duplicate", len(runs))
		}
		if n := len(h.rt.starts()); n != 1 {
			t.Errorf("starts = %d, want only the open fix task's worker", n)
		}
		if evs := h.events("a2", model.EventFixDuplicate); len(evs) != 1 || !strings.Contains(evs[0], "f1") {
			t.Errorf("fix_duplicate events of a2 = %q, want one naming f1", evs)
		}
		w, ok := model.WaitingOf(h.task("a2"), model.WaitInput{})
		if !ok || w.Kind != model.WaitDuplicate || !strings.Contains(w.Text, "f1") {
			t.Errorf("waiting = %+v, want a duplicate of f1", w)
		}
		if _, err := h.expediteMatched("a2", true); err != nil {
			t.Fatal(err)
		}
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		if n := len(h.rt.starts()); n != 2 {
			t.Errorf("starts = %d, want both tasks with --force", n)
		}
	})

	t.Run("CH-39_a_shared_test_name_matches_and_the_check_name_alone_does_not", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.suspectFix("f1")
		h.namingTask("a2", "Fix "+dupTest+" which hangs.")
		h.namingTask("a3", "The unit-tests check is red; look at the pkg/other.TestOther failure in the go-test check.")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		if m, err := h.expediteMatched("a2", false); err != nil || m.Task != "f1" {
			t.Fatalf("expedite a2 = %+v, %v; want a match with f1 on %s", m, err, dupTest)
		}
		if m, err := h.expediteMatched("a3", false); err != nil || m.Task != "" {
			t.Fatalf("expedite a3 = %+v, %v; want no match", m, err)
		}
		h.until(h.runIn(RunID("a3", 1), model.RunWorking))
	})

	t.Run("CH-39_no_shared_test_or_file_enters_both", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.suspectFix("f1")
		h.namingTask("a2", "Tidy internal/sched/other.go and TestSomethingElse.")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		if m, err := h.expediteMatched("a2", false); err != nil || m.Task != "" {
			t.Fatalf("expedite = %+v, %v; want no match", m, err)
		}
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		if a2 := h.task("a2"); a2.DuplicateOf != "" || !a2.FixLane {
			t.Errorf("a2 = duplicate_of %q, fix_lane %v; want a lane task", a2.DuplicateOf, a2.FixLane)
		}
	})

	t.Run("CH-39_a_merge_of_the_open_task_cancels_the_duplicate_as_superseded", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.suspectFix("f1")
		h.namingTask("a2", "Fix "+dupFile)
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		if _, err := h.expediteMatched("a2", false); err != nil {
			t.Fatal(err)
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: projAlpha, TaskID: "f1",
				Detail: "merged"})
			return err
		})
		h.until(func() bool { return h.task("a2").State == model.TaskCanceled })
		if a2 := h.task("a2"); a2.SupersededBy != "f1" {
			t.Errorf("a2 superseded_by = %q, want f1", a2.SupersededBy)
		}
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %d, want none", len(runs))
		}
	})

	t.Run("CH-39_a_failed_open_task_lets_the_oldest_duplicate_start", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.suspectFix("f1")
		h.namingTask("a2", "Fix "+dupFile)
		h.namingTask("a3", "Also fix "+dupFile)
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		for _, id := range []model.TaskID{"a2", "a3"} {
			if m, err := h.expediteMatched(id, false); err != nil || m.Task != "f1" {
				t.Fatalf("expedite %s = %+v, %v; want a match with f1", id, m, err)
			}
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "f1", model.TaskFailed, "gave up")
		})
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.quiet()
		if a2 := h.task("a2"); !a2.FixLane || a2.DuplicateOf != "" {
			t.Errorf("a2 = fix_lane %v, duplicate_of %q; want a lane task", a2.FixLane, a2.DuplicateOf)
		}
		if a3 := h.task("a3"); a3.DuplicateOf != "a2" || len(h.runs("a3")) != 0 {
			t.Errorf("a3 = duplicate_of %q, runs %d; want queued behind a2", a3.DuplicateOf, len(h.runs("a3")))
		}
	})

	t.Run("CH-39_a_store_error_reading_the_lane_tasks_marks_nothing_and_is_reported", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.suspectFix("f1")
		h.namingTask("a2", "Fix "+dupFile)
		h.sql(`UPDATE fix_causes SET tests = 'not json' WHERE task_id = 'f1'`)
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		if _, err := h.expediteMatched("a2", false); err == nil {
			t.Fatal("expedite = nil error, want the unreadable cause reported")
		}
		h.quiet()
		a2 := h.task("a2")
		if a2.DuplicateOf != "" || a2.FixLane || len(h.runs("a2")) != 0 {
			t.Errorf("a2 = duplicate_of %q, fix_lane %v, runs %d; want it untouched", a2.DuplicateOf, a2.FixLane,
				len(h.runs("a2")))
		}
	})

	t.Run("CH-39_the_worker_of_the_open_task_gets_the_duplicate_text_as_a_note", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.suspectFix("f1")
		h.namingTask("a2", "Please also check "+dupFile+" for races.")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		if _, err := h.expediteMatched("a2", false); err != nil {
			t.Fatal(err)
		}
		agent := h.runs("f1")[0].Worker.Agent
		got := h.nudged(agent, 1)
		if !strings.HasPrefix(got[0], DupNoteHeader) || !strings.Contains(got[0], "for races") {
			t.Errorf("note to %s = %q, want %q and the duplicate's text", agent, got[0], DupNoteHeader)
		}
	})
	t.Run("CH-39_a_note_the_worker_refuses_does_not_undo_the_duplicate", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.suspectFix("f1")
		h.namingTask("a2", "Please also check "+dupFile+" for races.")
		h.rt.promptErr = errors.New("herdr: pane gone")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		if _, err := h.expediteMatched("a2", false); err != nil {
			t.Fatal(err)
		}
		h.quiet()
		if got := h.task("a2").DuplicateOf; got != "f1" {
			t.Errorf("a2 duplicate_of = %q, want f1 although the note failed", got)
		}
	})
}

func TestSuspectFixAdoptsOpenLaneTask(t *testing.T) {
	parallel(t)
	t.Run("CH-39_fanind_makes_no_second_fix_task_for_a_cause_an_open_task_names", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		task := ownerTask("o1")
		task.Prompt = "Fix " + dupTest + " by hand."
		task.FixLane = true
		h.addTask(task)
		h.addTask(ownerTask("a1"))
		h.addTask(ownerTask("a2"))
		var fix model.TaskID
		s := loopSched(t, h.st, h.clk)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			key := model.SuspectKey("internal/store." + dupTest)
			if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: projAlpha, Test: key, TaskID: "a1",
				RunID: "a1-run"}); err != nil {
				return err
			}
			var err error
			fix, err = s.queueSuspectFix(ctx, tx, config.Project{Name: projAlpha}, model.Run{TaskID: "a2", ID: "a2-run"}, key, "", "")
			return err
		})
		if fix != "o1" {
			t.Errorf("fix task = %q, want the open lane task o1", fix)
		}
		if got := h.fixTasks(); len(got) != 0 {
			t.Errorf("suspect fix tasks = %d, want none besides o1", len(got))
		}
	})
}

func TestFixLaneStoreFailures(t *testing.T) {
	parallel(t)
	t.Run("CH-39_an_unreadable_cause_fails_the_ci_hold_and_the_settle_instead_of_guessing", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.suspectFix("f1")
		h.namingTask("a2", "Fix "+dupFile)
		h.start()
		if _, err := h.expediteMatched("a2", false); err != nil {
			t.Fatal(err)
		}
		h.quiet()
		h.sql(`DROP TABLE fix_causes`)
		p := h.cfg.Projects[0]
		if _, err := h.s.setCIHold(t.Context(), p, []string{"ci"}, forge.BranchHead{SHA: headFirst}, "", digest.Digest{}); err == nil {
			t.Error("setCIHold = nil error, want the unreadable lane cause reported")
		}
		if err := h.s.settleDuplicates(t.Context(), p, "f1", false); err == nil {
			t.Error("settleDuplicates = nil error, want the unreadable cause reported")
		}
		if err := h.s.settleDuplicates(t.Context(), p, "f1", true); err != nil {
			t.Errorf("settleDuplicates(merged) = %v, want the duplicate cancelled without a cause read", err)
		}
		if got := h.task("a2").State; got != model.TaskCanceled {
			t.Errorf("a2 = %s, want canceled", got)
		}
	})
	t.Run("CH-39_a_note_for_an_unknown_task_is_an_error", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.start()
		ev := model.Event{Type: model.EventFixDuplicate, TaskID: "ghost"}
		if err := h.s.noteDuplicate(t.Context(), h.cfg.Projects[0], ev); err == nil {
			t.Error("noteDuplicate = nil error, want the unknown task reported")
		}
	})
	t.Run("CH-39_unreadable_duplicates_runs_or_suspects_are_errors", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.suspectFix("f1")
		h.namingTask("a2", "Fix "+dupFile)
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		if _, err := h.expediteMatched("a2", false); err != nil {
			t.Fatal(err)
		}
		h.quiet()
		p := h.cfg.Projects[0]
		ev := model.Event{Type: model.EventFixDuplicate, TaskID: "a2"}
		h.sql(`PRAGMA foreign_keys = OFF`)
		h.sql(`DROP TABLE suspect_tests`)
		err := h.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			_, err := h.s.queueSuspectFix(ctx, tx, p, model.Run{}, "pkg.TestX", "", "")
			return err
		})
		if err == nil {
			t.Error("queueSuspectFix = nil error, want the unreadable suspect tests reported")
		}
		h.sql(`DROP VIEW events_v`)
		h.sql(`DROP TABLE runs`)
		if err := h.s.noteDuplicate(t.Context(), p, ev); err == nil {
			t.Error("noteDuplicate = nil error, want the unreadable runs reported")
		}
		h.sql(`ALTER TABLE tasks DROP COLUMN duplicate_of`)
		if err := h.s.settleDuplicates(t.Context(), p, "f1", false); err == nil {
			t.Error("settleDuplicates = nil error, want the unreadable duplicates reported")
		}
	})
}
