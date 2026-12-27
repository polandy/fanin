package permission

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

var errWriteFault = errors.New("write fault")

// newModeEnv is newEnv with a run started in mode; fail, once set, fails every later store write.
func newModeEnv(t *testing.T, mode model.PermissionMode, fail *atomic.Bool, allow ...string) *env {
	t.Helper()
	clk := clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC))
	path := storetest.Path(t)
	st := storetest.OpenFile(t, path, clk, func(int, string) error {
		if fail != nil && fail.Load() {
			return errWriteFault
		}
		return nil
	})
	if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: taskID, Project: proj, Title: "build", Shape: model.ShapePR}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, taskID, model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: runID, TaskID: taskID, Number: 1, Token: testToken, PermissionMode: mode})
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	return openEnv(t, st, clk, path, allow...)
}

// denials is the run's denial count: its permission_denied events.
func (e *env) denials(t *testing.T) int {
	t.Helper()
	return len(e.events(t, model.EventPermissionDenied))
}

func (e *env) questions(t *testing.T) []model.OwnerQuestion {
	t.Helper()
	qs, err := e.st.TaskQuestions(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	return qs
}

// rawExec runs a statement on the env's database file behind the store's back.
func (e *env) rawExec(t *testing.T, stmt string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+e.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := db.ExecContext(context.Background(), stmt); err != nil {
		t.Fatal(err)
	}
}

const runStartedRows = `type_id = (SELECT id FROM event_types WHERE name = 'run_started')`

func TestDecideDontAsk(t *testing.T) {
	ctx := context.Background()
	t.Run("PM-15_uncovered_call_is_denied_at_once_without_a_question_and_counted", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil, "Bash(git status*)")
		for n := 1; n <= 2; n++ {
			a, err := e.svc.Decide(ctx, runID, testToken, bash("make deploy"))
			if err != nil || !a.Deny || a.Allow {
				t.Fatalf("Decide = %+v, %v; want Deny", a, err)
			}
			if !strings.Contains(a.Reason, string(model.PermissionDontAsk)) || !strings.Contains(a.Reason, formNone) {
				t.Errorf("reason %q names neither the mode nor the form to use", a.Reason)
			}
			if got := e.denials(t); got != n {
				t.Errorf("after %d calls: run's denial counter = %d; want %d", n, got, n)
			}
			if qs := e.questions(t); len(qs) != 0 {
				t.Errorf("questions = %+v; want none", qs)
			}
		}
		evs := e.events(t, model.EventPermissionDenied)
		want := describe(toolBash, bash("make deploy").Input)
		if len(evs) != 2 || evs[0].Detail != want || evs[0].RunID != runID {
			t.Errorf("permission_denied events = %+v; want two of run %s with detail %q", evs, runID, want)
		}
		if evs := e.events(t, model.EventPermissionAsked); len(evs) != 0 {
			t.Errorf("permission_asked events = %+v; want none", evs)
		}
		if task, err := e.st.Task(ctx, taskID); err != nil || task.State != model.TaskRunning {
			t.Errorf("task = %v, %v; want it still running", task.State, err)
		}
	})
	t.Run("PM-15_a_burst_past_the_write_budget_counts_every_denial", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil)
		calls := model.ObservationEventLimit + 1
		for range calls {
			if a, err := e.svc.Decide(ctx, runID, testToken, bash("make deploy")); err != nil || !a.Deny {
				t.Fatalf("Decide = %+v, %v; want Deny", a, err)
			}
		}
		if got := e.denials(t); got != calls {
			t.Errorf("denial counter = %d; want %d", got, calls)
		}
		if evs := e.events(t, model.EventSuppressed); len(evs) != 0 {
			t.Errorf("event_suppressed = %+v; want none", evs)
		}
	})
	t.Run("PM-15_the_reason_names_the_form_to_use", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil)
		for cmd, form := range map[string]string{"tee out.txt": formFiles, "rm -rf build": formMove} {
			a, err := e.svc.Decide(ctx, runID, testToken, bash(cmd))
			if err != nil || !a.Deny || !strings.Contains(a.Reason, form) {
				t.Errorf("Decide(%q) = %+v, %v; want Deny pointing to %q", cmd, a, err, form)
			}
		}
	})
	t.Run("PM-15_covered_call_is_approved_as_before_and_not_counted", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil, "Bash(git status*)")
		a, err := e.svc.Decide(ctx, runID, testToken, bash("git status -s"))
		if err != nil || !a.Allow || a.Deny {
			t.Fatalf("Decide = %+v, %v; want Allow", a, err)
		}
		if got := e.denials(t); got != 0 {
			t.Errorf("denial counter = %d; want 0", got)
		}
		if evs := e.events(t, model.EventPermissionApproved); len(evs) != 1 {
			t.Errorf("permission_approved events = %+v; want one", evs)
		}
	})
	t.Run("PM-15_the_question_tool_still_gets_no_verdict", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil)
		a, err := e.svc.Decide(ctx, runID, testToken, faninmcp.Hook{Event: faninmcp.HookPermission, Tool: toolAskUserQuestion})
		if err != nil || a.Allow || a.Deny {
			t.Fatalf("Decide = %+v, %v; want no verdict", a, err)
		}
		if got := e.denials(t); got != 0 {
			t.Errorf("denial counter = %d; want 0", got)
		}
	})
	for _, tc := range []struct {
		name string
		mode model.PermissionMode
	}{
		{"PM-15_auto_run_still_asks_the_owner", model.PermissionAuto},
		{"PM-18_run_started_without_the_mode_asks_the_owner_as_auto", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newModeEnv(t, tc.mode, nil)
			ch := e.decideAsync(t, bash("rm -rf build"))
			q := e.waitQuestion(t)
			if q.Kind != model.QuestionPermission {
				t.Errorf("question = %+v; want a permission question", q)
			}
			if got := e.denials(t); got != 0 {
				t.Errorf("denial counter = %d; want 0", got)
			}
			if _, err := e.owner.Answer(ctx, taskID, "2", owner.Ref{QuestionID: q.ID}); err != nil {
				t.Fatal(err)
			}
			if r := <-ch; r.err != nil || !r.a.Deny {
				t.Fatalf("Decide = %+v, %v; want the owner's deny", r.a, r.err)
			}
		})
	}
	for _, tc := range []struct{ name, stmt string }{
		{"PM-18_an_unknown_mode_denies_at_once",
			`UPDATE events SET attrs = '{"permission_mode":"bypassPermissions"}' WHERE ` + runStartedRows},
		{"PM-18_a_missing_run_started_denies_at_once", `DELETE FROM events WHERE ` + runStartedRows},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newModeEnv(t, model.PermissionAuto, nil, "Bash(git status*)")
			e.rawExec(t, tc.stmt)
			a, err := e.svc.Decide(ctx, runID, testToken, bash("make deploy"))
			if err != nil || !a.Deny || !strings.Contains(a.Reason, "cannot read the permission mode") {
				t.Fatalf("Decide = %+v, %v; want a deny naming the unreadable mode", a, err)
			}
			if qs := e.questions(t); len(qs) != 0 {
				t.Errorf("questions = %+v; want none", qs)
			}
			if a, err := e.svc.Decide(ctx, runID, testToken, bash("git status")); err != nil || !a.Allow {
				t.Errorf("covered call: Decide = %+v, %v; want Allow as before", a, err)
			}
		})
	}
	t.Run("PM-15_an_unwritable_denial_is_an_error_not_a_verdict", func(t *testing.T) {
		var fail atomic.Bool
		e := newModeEnv(t, model.PermissionDontAsk, &fail)
		fail.Store(true)
		a, err := e.svc.Decide(ctx, runID, testToken, bash("rm -rf build"))
		if !errors.Is(err, errWriteFault) || a.Allow || a.Deny {
			t.Fatalf("Decide = %+v, %v; want the write fault and no verdict", a, err)
		}
	})
}

// unasked is the PreToolUse signal of a dontAsk run for tool with input.
func unasked(tool, input string) faninmcp.Hook {
	return faninmcp.Hook{Event: faninmcp.HookUnasked, Tool: tool, Input: input}
}

// TestDecideUnaskedPM20 covers SCENARIOS PM-20: the PreToolUse signal of a dontAsk run denies at once and counts a
// call of a tool that needs a rule when no rule covers it, approves a fixed form, and leaves everything else to claude.
func TestDecideUnaskedPM20(t *testing.T) {
	ctx := context.Background()
	t.Run("PM-20_uncovered_call_is_denied_counted_and_nobody_is_asked", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil, "Bash(git status*)")
		for n, h := range []faninmcp.Hook{unasked(toolBash, "make deploy"), unasked("Edit", "/srv/wt/a.go"),
			unasked("Write", "/srv/wt/b.go"), unasked("mcp__other__tool", "")} {
			a, err := e.svc.Decide(ctx, runID, testToken, h)
			if err != nil || !a.Deny || a.Allow || !strings.Contains(a.Reason, string(model.PermissionDontAsk)) {
				t.Fatalf("Decide(%+v) = %+v, %v; want a deny naming the mode", h, a, err)
			}
			if got := e.denials(t); got != n+1 {
				t.Errorf("denial counter = %d; want %d", got, n+1)
			}
		}
		if qs := e.questions(t); len(qs) != 0 {
			t.Errorf("questions = %+v; want none", qs)
		}
	})
	t.Run("PM-20_covered_call_and_a_tool_without_rules_get_no_verdict_and_no_event", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil, "Bash(git status*)", "mcp__fanin")
		for _, h := range []faninmcp.Hook{unasked(toolBash, "git status -s"), unasked(toolReport, ""),
			unasked("Read", "/srv/wt/a.go"), unasked("Grep", "/srv/wt"), unasked("TodoWrite", ""),
			unasked(toolAskUserQuestion, "")} {
			if a, err := e.svc.Decide(ctx, runID, testToken, h); err != nil || a != (faninmcp.HookAnswer{}) {
				t.Errorf("Decide(%+v) = %+v, %v; want no verdict", h, a, err)
			}
		}
		for _, typ := range []model.EventType{model.EventPermissionApproved, model.EventPermissionDenied,
			model.EventPermissionAsked} {
			if evs := e.events(t, typ); len(evs) != 0 {
				t.Errorf("%s events = %+v; want none", typ, evs)
			}
		}
	})
	t.Run("PM-20_a_fixed_form_is_approved_and_recorded", func(t *testing.T) {
		e, wt := placesEnv(t)
		h := inTree("rm a.txt", wt)
		h.Event = faninmcp.HookUnasked
		if a, err := e.svc.Decide(ctx, runID, testToken, h); err != nil || !a.Allow {
			t.Fatalf("Decide = %+v, %v; want Allow", a, err)
		}
		if evs := e.events(t, model.EventPermissionApproved); len(evs) != 1 {
			t.Errorf("permission_approved events = %d; want 1", len(evs))
		}
	})
	t.Run("PM-20_an_auto_run_gets_no_verdict", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionAuto, nil)
		if a, err := e.svc.Decide(ctx, runID, testToken, unasked(toolBash, "make deploy")); err != nil ||
			a != (faninmcp.HookAnswer{}) {
			t.Errorf("Decide = %+v, %v; want no verdict", a, err)
		}
		if got := e.denials(t); got != 0 {
			t.Errorf("denial counter = %d; want 0", got)
		}
	})
	t.Run("PM-20_an_unreadable_mode_denies", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil)
		e.rawExec(t, `DELETE FROM events WHERE `+runStartedRows)
		a, err := e.svc.Decide(ctx, runID, testToken, unasked(toolBash, "make deploy"))
		if err != nil || !a.Deny || !strings.Contains(a.Reason, "cannot read the permission mode") {
			t.Fatalf("Decide = %+v, %v; want a deny naming the unreadable mode", a, err)
		}
	})
}

func TestServerRulePM20(t *testing.T) {
	for _, tc := range []struct {
		entry, tool string
		want        bool
	}{
		{"mcp__fanin", toolReport, true},
		{"mcp__fanin__*", toolReport, true},
		{"mcp__fanin", "mcp__fanin_x__tool", false},
		{toolReport, toolReport, false},
		{"mcp__", toolReport, false},
		{"Bash(git status*)", toolReport, false},
	} {
		if got := serverRule(tc.entry, tc.tool); got != tc.want {
			t.Errorf("PM-20: serverRule(%q, %q) = %v; want %v", tc.entry, tc.tool, got, tc.want)
		}
	}
}

// toolReport is the report tool of fanin's MCP server.
const toolReport = "mcp__fanin__fanin_report"

// TestUnaskedLeavesClaudeRuleFormsPM20 covers SCENARIOS PM-20: in a dontAsk run, a call that an allowlist rule of the
// tool's family names in a form fanin cannot judge, a compound Bash command and a read-only Bash command get no
// verdict and no count, so claude decides; a call no entry of its family names is still denied.
func TestUnaskedLeavesClaudeRuleFormsPM20(t *testing.T) {
	ctx := context.Background()
	t.Run("PM-20_calls_a_claude_rule_may_cover_get_no_verdict", func(t *testing.T) {
		for _, tc := range []struct {
			name, entry string
			h           faninmcp.Hook
		}{
			{"webfetch_domain_rule", "WebFetch(domain:pkg.go.dev)", unasked("WebFetch", "")},
			{"notebookedit_path_rule", "NotebookEdit(docs/**)", unasked("NotebookEdit", "")},
			{"cwd_relative_edit_rule", "Edit(docs/**)", unasked("Edit", "/srv/wt/docs/a.md")},
			{"absolute_edit_rule", "Edit(//srv/wt/**)", unasked("Edit", "/srv/wt/a.go")},
			{"write_under_an_edit_rule", "Edit(docs/**)", unasked("Write", "/srv/wt/docs/b.md")},
			{"multiedit_under_a_write_rule", "Write(src/**)", unasked("MultiEdit", "/srv/wt/src/c.go")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				e := newModeEnv(t, model.PermissionDontAsk, nil, tc.entry)
				if a, err := e.svc.Decide(ctx, runID, testToken, tc.h); err != nil || a != (faninmcp.HookAnswer{}) {
					t.Errorf("Decide(%+v) under %q = %+v, %v; want no verdict", tc.h, tc.entry, a, err)
				}
				if got := e.denials(t); got != 0 {
					t.Errorf("denial counter = %d; want 0", got)
				}
			})
		}
	})
	t.Run("PM-20_compound_and_read_only_bash_get_no_verdict", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil, "Bash(git status*)")
		for _, cmd := range []string{"git status && git log", "cat go.mod", "grep -rn foo internal", "pwd", "ls -la | head"} {
			if a, err := e.svc.Decide(ctx, runID, testToken, unasked(toolBash, cmd)); err != nil ||
				a != (faninmcp.HookAnswer{}) {
				t.Errorf("Decide(%q) = %+v, %v; want no verdict", cmd, a, err)
			}
		}
		if got := e.denials(t); got != 0 {
			t.Errorf("denial counter = %d; want 0", got)
		}
	})
	t.Run("PM-20_claude_built_in_read_only_bash_gets_no_verdict_without_an_entry", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil)
		for _, cmd := range []string{"find . -name '*.go'", "du -sh .", "cd internal", "git rev-parse HEAD",
			"git log --oneline -5", "git diff --stat", "git blame go.mod", "git ls-files", "git branch"} {
			if a, err := e.svc.Decide(ctx, runID, testToken, unasked(toolBash, cmd)); err != nil ||
				a != (faninmcp.HookAnswer{}) {
				t.Errorf("Decide(%q) = %+v, %v; want no verdict", cmd, a, err)
			}
		}
		if got := e.denials(t); got != 0 {
			t.Errorf("denial counter = %d; want 0", got)
		}
	})
	t.Run("PM-20_a_git_form_that_writes_is_denied", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil)
		for _, cmd := range []string{"git commit -m x", "git checkout main", "git"} {
			if a, err := e.svc.Decide(ctx, runID, testToken, unasked(toolBash, cmd)); err != nil || !a.Deny {
				t.Errorf("Decide(%q) = %+v, %v; want Deny", cmd, a, err)
			}
		}
		if got := e.denials(t); got != 3 {
			t.Errorf("denial counter = %d; want 3", got)
		}
	})
	t.Run("PM-20_a_scratch_form_is_approved_not_left_to_claude", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil)
		h := unasked(toolBash, "mktemp -d -p /tmp/claude-501/alpha/s1/scratchpad")
		if a, err := e.svc.Decide(ctx, runID, testToken, h); err != nil || !a.Allow {
			t.Fatalf("Decide = %+v, %v; want Allow", a, err)
		}
		if evs := e.events(t, model.EventPermissionApproved); len(evs) != 1 {
			t.Errorf("permission_approved events = %d; want 1", len(evs))
		}
	})
	t.Run("PM-20_a_call_no_entry_of_its_family_names_is_denied", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil, "WebFetch(domain:pkg.go.dev)", "Bash(git status*)")
		for _, h := range []faninmcp.Hook{unasked("Write", "/srv/wt/a.go"), unasked("NotebookEdit", ""),
			unasked("WebSearch", ""), unasked(toolBash, "make deploy")} {
			if a, err := e.svc.Decide(ctx, runID, testToken, h); err != nil || !a.Deny {
				t.Errorf("Decide(%+v) = %+v, %v; want Deny", h, a, err)
			}
		}
		if got := e.denials(t); got != 4 {
			t.Errorf("denial counter = %d; want 4", got)
		}
	})
}
