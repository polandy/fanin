package main

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func addLesson(t *testing.T, st *store.Store) int64 {
	t.Helper()
	var id int64
	if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) (err error) {
		id, err = tx.AddLearnEntry(ctx, model.LearnEntry{Project: projAlpha, Cause: model.RedLint, Rule: "Wrap errors.",
			Why: "errorlint.", Bad: "fmt.Errorf(\"%v\")", Good: "a\nb", Trigger: "non-wrapping", Check: "make lint",
			TaskID: "a1", PR: 9, MergedAt: statusT0})
		if err != nil {
			return err
		}
		return tx.CountLearn(ctx, projAlpha, model.LearnMalformed, 2)
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestLessonsCommand lists the memory with every field and removes one entry (SCENARIOS RC-13, RC-14).
func TestLessonsCommand(t *testing.T) {
	t.Run("RC-14_list_and_stats_lessons_show_fields_provenance_and_counts", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		id := addLesson(t, st)
		for _, args := range [][]string{{lessonsCmd}, {lessonsCmd, lessonsList, projectFlag, projAlpha},
			{statsCmd, statsLessons}} {
			code, out, errOut := ownerRun(t, url, args...)
			if code != cli.ExitOK {
				t.Fatalf("%v = %d, %q", args, code, errOut)
			}
			for _, want := range []string{projAlpha + ": 1 entries", "malformed 2", strconv.FormatInt(id, 10) +
				" [lint] Wrap errors. (1 hits; PR #9, task a1, merged 2", "why: errorlint.", "trigger: non-wrapping",
				"bad: fmt.Errorf", "good: a\n        b", "check: make lint"} {
				if !strings.Contains(out, want) {
					t.Errorf("%v lacks %q:\n%s", args, want, out)
				}
			}
		}
	})
	t.Run("RC-13_rm_removes_one_entry", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		id := addLesson(t, st)
		sid := strconv.FormatInt(id, 10)
		if code, out, errOut := ownerRun(t, url, lessonsCmd, lessonsRm, projAlpha, sid); code != cli.ExitOK ||
			!strings.Contains(out, "removed lesson "+sid) {
			t.Fatalf("rm = %d, %q, %q", code, out, errOut)
		}
		list, err := st.LearnEntries(context.Background(), projAlpha)
		if err != nil || len(list) != 0 {
			t.Errorf("memory after rm = %v, %v; want empty", list, err)
		}
		if code, _, errOut := ownerRun(t, url, lessonsCmd, lessonsRm, projAlpha, sid); code != cli.ExitError ||
			!strings.Contains(errOut, "not found") {
			t.Errorf("rm again = %d, %q; want not found", code, errOut)
		}
	})
	t.Run("RC-13_usage_errors", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		for _, args := range [][]string{{lessonsCmd, lessonsRm, projAlpha}, {lessonsCmd, lessonsRm, projAlpha, "x"},
			{lessonsCmd, verbBogus}, {lessonsCmd, lessonsList, argExtra}, {lessonsCmd, lessonsList, "--bad"}} {
			if code, _, _ := ownerRun(t, url, args...); code != cli.ExitUsage {
				t.Errorf("%v = %d, want usage", args, code)
			}
		}
	})
	t.Run("RC-14_an_empty_memory_says_so", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		if _, out, _ := ownerRun(t, url, lessonsCmd); out != lessonsEmpty+"\n" {
			t.Errorf("list = %q, want %q", out, lessonsEmpty)
		}
	})
}
