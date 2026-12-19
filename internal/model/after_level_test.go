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
		ids, verified, err := SplitAfter([]string{"a1", "a2@verified", "a3@merged"})
		if err != nil || !slices.Equal(ids, []TaskID{"a1", "a2", "a3"}) || !slices.Equal(verified, []TaskID{"a2"}) {
			t.Fatalf("SplitAfter = %v, %v, %v", ids, verified, err)
		}
	})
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
