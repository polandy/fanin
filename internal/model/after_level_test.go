package model

import (
	"slices"
	"strings"
	"testing"
)

func TestParseAfterEntry(t *testing.T) {
	cases := []struct {
		in    string
		id    TaskID
		level AfterLevel
		bad   bool
	}{
		{in: "a1", id: "a1", level: AfterMerged},
		{in: "a1@merged", id: "a1", level: AfterMerged},
		{in: "a1@verified", id: "a1", level: AfterVerified},
		{in: "a1@started", id: "a1", level: AfterStarted},
		{in: "a1@deployed", bad: true},
		{in: "@verified", bad: true},
		{in: "a1@verified@merged", bad: true},
	}
	for _, c := range cases {
		t.Run("CH-64_"+c.in, func(t *testing.T) {
			id, level, err := ParseAfterEntry(c.in)
			if c.bad {
				if err == nil {
					t.Fatalf("ParseAfterEntry(%q) = %q, %q; want an error", c.in, id, level)
				}
				return
			}
			if err != nil || id != c.id || level != c.level {
				t.Fatalf("ParseAfterEntry(%q) = %q, %q, %v; want %q, %q", c.in, id, level, err, c.id, c.level)
			}
		})
	}
	t.Run("CH-64_split_keeps_the_order_and_lists_the_verified_ones", func(t *testing.T) {
		ids, verified, started, err := SplitAfter([]string{"a1", "a2@verified", "a3@merged"})
		if err != nil || len(started) != 0 || !slices.Equal(ids, []TaskID{"a1", "a2", "a3"}) || !slices.Equal(verified, []TaskID{"a2"}) {
			t.Fatalf("SplitAfter = %v, %v, %v", ids, verified, err)
		}
	})
}

func TestAfterStartedLevel(t *testing.T) {
	t.Run("CH-99_an_unknown_level_names_the_three_levels", func(t *testing.T) {
		_, _, err := ParseAfterEntry("A@begun")
		if err == nil {
			t.Fatal("ParseAfterEntry(A@begun) = nil; want an error")
		}
		for _, part := range []string{`"A@begun"`, string(AfterStarted), string(AfterMerged), string(AfterVerified)} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("error = %q; want it to hold %s", err, part)
			}
		}
	})
	t.Run("CH-95_the_strongest_level_of_a_task_named_twice_counts", func(t *testing.T) {
		_, verified, started, err := SplitAfter([]string{"a@started", "a", "b@started", "b@started", "c@started", "c@verified"})
		if err != nil || !slices.Equal(started, []TaskID{"b"}) || !slices.Equal(verified, []TaskID{"c"}) {
			t.Fatalf("SplitAfter = verified %v, started %v, %v; want [c] and [b]", verified, started, err)
		}
	})
	t.Run("CH-99_a_change_of_the_level_alone_is_a_changed_wait", func(t *testing.T) {
		plain := Task{After: []TaskID{"a"}}
		started := Task{After: []TaskID{"a"}, AfterStarted: []TaskID{"a"}}
		if got := plain.Text().Changed(started.Text()); !slices.Equal(got, []string{EditFieldAfter}) {
			t.Errorf("Changed = %v; want [after]", got)
		}
	})
}

func TestWaitingOfStarted(t *testing.T) {
	b := Task{ID: "b", Project: "p", State: TaskQueued, After: []TaskID{"a"}, AfterStarted: []TaskID{"a"}}
	const text = "after a (waits for its start)"
	for _, c := range []struct {
		name  string
		a     Task
		class WaitClass
		want  string
	}{
		{"CH-95_a_queued_task", Task{State: TaskQueued}, WaitPlanned, text},
		{"CH-96_a_backlog_task", Task{State: TaskBacklog}, WaitPlanned, text},
		{"CH-95_a_task_that_waits_itself", Task{State: TaskQueued, After: []TaskID{"gone"}}, WaitPlanned, text},
		{"CH-95_a_circle_is_still_shown", Task{State: TaskQueued, After: []TaskID{"b"}}, WaitStuck,
			"waits in a circle: b -> a -> b; remove one of these waits"},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.a.ID, c.a.Project = "a", "p"
			w, ok := WaitingOf(b, waitIn(b, c.a))
			if !ok || w.Kind != WaitPredecessor || w.Class != c.class || w.Text != c.want {
				t.Errorf("WaitingOf = %+v, %v; want a %s predecessor wait %q", w, ok, c.class, c.want)
			}
		})
	}
	for _, c := range []struct {
		name string
		f    ForeignTask
		want string
	}{
		{"XP-50_the_text_names_the_project", ForeignTask{Project: "q", State: TaskQueued}, "after a in q (waits for its start)"},
		{"XP-50_a_circle_through_the_other_project_is_still_shown", ForeignTask{Project: "q", State: TaskQueued, WaitsFor: "b"},
			"waits in a circle: b -> a -> b; remove one of these waits"},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := waitIn(b)
			in.Foreign = map[TaskID]ForeignTask{"a": c.f}
			if w, ok := WaitingOf(b, in); !ok || w.Text != c.want || w.RootProject != "q" {
				t.Errorf("WaitingOf = %+v, %v; want %q in q", w, ok, c.want)
			}
		})
	}
}

func TestWaitingOfVerified(t *testing.T) {
	dep := func() Task {
		return Task{ID: "b", Project: "p", State: TaskQueued, After: []TaskID{"a"}, AfterVerified: []TaskID{"a"}}
	}
	cases := []struct {
		name string
		hook HookOutcome
		task Task
		want string
	}{
		{"CH-67_failed_hook_names_the_level_and_the_failure", HookFailed, dep(), "post-merge hook failed"},
		{"CH-67_unknown_hook_is_not_a_pass", HookUnknown, dep(), "has not passed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := waitIn(c.task)
			in.Done["a"] = true
			in.Hooks = map[TaskID]HookOutcome{"a": c.hook}
			w, ok := WaitingOf(c.task, in)
			if !ok || w.Kind != WaitPredecessor || !strings.Contains(w.Text, "verified") || !strings.Contains(w.Text, c.want) {
				t.Fatalf("WaitingOf = %+v, %v; want a predecessor wait naming verified and %q", w, ok, c.want)
			}
		})
	}
	t.Run("CH-67_a_passed_hook_does_not_wait", func(t *testing.T) {
		in := waitIn(dep())
		in.Done["a"] = true
		in.Hooks = map[TaskID]HookOutcome{"a": HookPassed}
		if w, ok := WaitingOf(dep(), in); ok && w.Kind == WaitPredecessor {
			t.Fatalf("WaitingOf = %+v; a passed hook frees the verified edge", w)
		}
	})
	t.Run("CH-67_plain_after_ignores_the_hook", func(t *testing.T) {
		plain := Task{ID: "b", Project: "p", State: TaskQueued, After: []TaskID{"a"}}
		in := waitIn(plain)
		in.Done["a"] = true
		in.Hooks = map[TaskID]HookOutcome{"a": HookFailed}
		if w, ok := WaitingOf(plain, in); ok && w.Kind == WaitPredecessor {
			t.Fatalf("WaitingOf = %+v; a plain after waits for done only", w)
		}
	})
}
