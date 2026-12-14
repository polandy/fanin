package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

var overviewT0 = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// overviewSnapshot is the ST-2 fixture: alpha has a batch of five done tasks, queued work, an owner question,
// a paused, a failed and a stranded task, both holds and a decision; gamma has nothing open.
func overviewSnapshot() wire.Snapshot {
	task := func(id, title, state string) wire.BoardTask {
		return wire.BoardTask{ID: id, Title: title, State: state, Shape: "pr", UpdatedAt: overviewT0}
	}
	blocked := task("a7", "after the next", string(model.TaskQueued))
	blocked.Blocked, blocked.WaitKind, blocked.WaitOn = true, string(model.WaitPlanned), "a6"
	high := task("a6", "the next one", string(model.TaskQueued))
	high.Priority = string(model.PriorityHigh)
	asking := task("a8", "pick a model", string(model.TaskNeedsOwner))
	asking.QuestionID = "q1"
	paused := task("a9", "paused for a while", string(model.TaskPaused))
	paused.Reason = "paused a9-1: token budget spent"
	failed := task("a13", "spawn it", string(model.TaskFailed))
	failed.Reason = "spawn failed: invalid_agent_name"
	stranded := task("a14", "after the failed one", string(model.TaskQueued))
	stranded.Blocked, stranded.Reason = true, "waits on failed a13"
	stranded.WaitKind, stranded.WaitOn = string(model.WaitStuck), "failed a13"
	return wire.Snapshot{
		Projects: []string{projAlpha, projGamma},
		Board: []wire.BoardProject{
			{
				Project: projAlpha,
				Done: wire.BoardDone{Count: 5, Newest: []wire.BoardTask{
					task("a5", "fifth", string(model.TaskDone)), task("a4", "fourth", string(model.TaskDone)), task("a3", "third", string(model.TaskDone)),
					task("a2", "second", string(model.TaskDone)),
				}},
				Next:    []wire.BoardTask{high, blocked},
				Waiting: []wire.BoardTask{asking, paused, failed, stranded},
				Ready: []wire.BoardReady{{ID: "a12", Title: "ship the report", PR: 17,
					Verdict: "GREEN ship the report; changes code", UpdatedAt: overviewT0}},
				Holds: []wire.Hold{
					{ID: "h1", Project: projAlpha, Kind: "ci", Reason: "main is red", FixTask: "a10"},
					{ID: "h2", Project: projAlpha, Kind: "merge", Reason: "hook failed"},
				},
				Decisions: []wire.BoardTask{task("a11", "choose the store layout", string(model.TaskQueued))},
			},
			{Project: projGamma},
		},
	}
}

func serveSnapshot(t *testing.T, snap wire.Snapshot) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/snapshot" {
			http.NotFound(w, r)
			return
		}
		if err := json.NewEncoder(w).Encode(snap); err != nil {
			t.Errorf("encode snapshot: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestOverview(t *testing.T) {
	t.Run("ST-2_renders_every_section_from_the_snapshot", func(t *testing.T) {
		url := serveSnapshot(t, overviewSnapshot())
		code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url}, "overview")
		if code != 0 || errOut != "" {
			t.Fatalf("overview = %d, stderr %q, want 0 and none", code, errOut)
		}
		golden := filepath.Join("testdata", "overview.golden")
		if *update {
			if err := os.WriteFile(golden, []byte(out), 0o600); err != nil {
				t.Fatalf("write golden: %v", err)
			}
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("read golden (run go test ./cmd/fanin -update): %v", err)
		}
		if diff := cmp.Diff(string(want), out); diff != "" {
			t.Errorf("overview (-want +got):\n%s", diff)
		}
	})

	t.Run("BR-10_two_counts_and_groups_split_planned_from_stuck_waits", func(t *testing.T) {
		url := serveSnapshot(t, overviewSnapshot())
		code, out, _ := runArgs(t, defaultRegistry, map[string]string{envURL: url}, "overview", projAlpha)
		for _, want := range []string{"waiting as planned (1):", "a7 after the next: behind a6",
			"stuck (1):", "a14 after the failed one: behind failed a13"} {
			if code != 0 || !strings.Contains(out, want) {
				t.Errorf("overview = %d %q, want a line with %q", code, out, want)
			}
		}
	})

	t.Run("BR-10_a_board_without_blocked_tasks_prints_no_wait_groups", func(t *testing.T) {
		url := serveSnapshot(t, overviewSnapshot())
		code, out, _ := runArgs(t, defaultRegistry, map[string]string{envURL: url}, "overview", projGamma)
		if code != 0 || strings.Contains(out, "planned") || strings.Contains(out, "stuck") {
			t.Errorf("overview = %d %q, want no planned or stuck group", code, out)
		}
	})

	t.Run("MG-31_a_release_hold_names_the_PR_it_waits_for", func(t *testing.T) {
		snap := overviewSnapshot()
		snap.Board[0].Holds = append(snap.Board[0].Holds, wire.Hold{ID: "h3", Project: projAlpha, Kind: holdRelease,
			Reason: "release v1.2.0", PR: 7})
		code, out, _ := runArgs(t, defaultRegistry, map[string]string{envURL: serveSnapshot(t, snap)}, "overview", projAlpha)
		want := "release hold h3: release v1.2.0 (waits for #7); lift with: fanin hold lift h3"
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("overview = %d %q, want a line with %q", code, out, want)
		}
	})

	t.Run("FX-2_a_branches_hold_names_its_scope_and_PRs", func(t *testing.T) {
		snap := overviewSnapshot()
		snap.Board[0].Holds = append(snap.Board[0].Holds, wire.Hold{ID: "h4", Project: projAlpha, Kind: "ci",
			Reason: "red on two PRs", Scope: "branches", PRs: []int{12, 15}})
		code, out, _ := runArgs(t, defaultRegistry, map[string]string{envURL: serveSnapshot(t, snap)}, "overview", projAlpha)
		want := "red on two PRs (scope branches, PRs #12, #15)"
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("overview = %d %q, want a line with %q", code, out, want)
		}
	})

	t.Run("OA-32_an_expedited_task_is_marked_as_fix_lane", func(t *testing.T) {
		snap := overviewSnapshot()
		snap.Board[0].Next[0].FixLane = true
		url := serveSnapshot(t, snap)
		code, out, _ := runArgs(t, defaultRegistry, map[string]string{envURL: url}, "overview", projAlpha)
		if want := "a6 the next one [priority high, fix lane]"; code != 0 || !strings.Contains(out, want) {
			t.Errorf("overview = %d %q, want a line with %q", code, out, want)
		}
	})

	t.Run("UI-11_a_structured_verdict_and_PR_link_print_the_same_overview", func(t *testing.T) {
		snap := overviewSnapshot()
		r := &snap.Board[0].Ready[0]
		r.GateVerdict = wire.GateVerdict{Gate: "github", State: "green", Ready: true, PR: r.PR, Head: "abc123",
			Summary: r.Verdict, Reviewer: "fanin/review", At: overviewT0}
		r.PRURL = "https://forge.example/o/r/pull/17"
		_, plain, _ := runArgs(t, defaultRegistry, map[string]string{envURL: serveSnapshot(t, overviewSnapshot())},
			"overview")
		code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: serveSnapshot(t, snap)}, "overview")
		if code != 0 || errOut != "" {
			t.Fatalf("overview = %d, stderr %q, want 0 and none", code, errOut)
		}
		if diff := cmp.Diff(plain, out); diff != "" {
			t.Errorf("overview (-plain +structured):\n%s", diff)
		}
	})

	t.Run("OB-6_token_totals_per_shape_model_and_phase_and_missing_readings", func(t *testing.T) {
		snap := overviewSnapshot()
		snap.Tokens = []wire.TokenTotal{
			{Project: projAlpha, Shape: "pr", Model: modelOpus, Phase: "fix", Calls: 2, Input: 50, CacheCreation: 4,
				CacheRead: 300, Output: 5, Billable: 110},
			{Project: projAlpha, Shape: "pr", Phase: "nudge", Calls: 1, Missing: 1},
		}
		url := serveSnapshot(t, snap)
		code, out, _ := runArgs(t, defaultRegistry, map[string]string{envURL: url}, "overview", projAlpha)
		for _, want := range []string{
			"tokens (billable-weighted)",
			"pr opus fix: 2 calls, input 50, cache creation 4, cache read 300, output 5, billable 110",
			"pr (default) nudge: 1 calls, input 0, cache creation 0, cache read 0, output 0, billable 0, " +
				"1 MISSING usage reading",
		} {
			if code != 0 || !strings.Contains(out, want) {
				t.Errorf("overview = %d %q, want a line with %q", code, out, want)
			}
		}
		_, gamma, _ := runArgs(t, defaultRegistry, map[string]string{envURL: url}, "overview", projGamma)
		if strings.Contains(gamma, "tokens") {
			t.Errorf("overview gamma = %q, want no tokens section", gamma)
		}
	})

	t.Run("OB-9_worker_tokens_per_PR_with_usd_shares_and_quality", func(t *testing.T) {
		snap := overviewSnapshot()
		usd := 0.0042
		snap.TaskTokens = []wire.TaskTokens{
			{Project: projAlpha, TaskID: "a1", Title: "build", Shape: "pr", PR: 12, USDEq: &usd,
				Models: []wire.TokenTotal{{Project: projAlpha, Shape: "pr", Model: modelOpus, Calls: 3, ModelCalls: 4,
					LateCalls: 1, Input: 100, CacheRead: 900, Output: 100, Subagent: 110, USDEq: &usd}},
				FirstReview: "not_ready", FixRounds: 2, RedCI: 1},
			{Project: projAlpha, TaskID: "a2", Title: "probe", Shape: "pr", Unpriced: []string{"haiku"},
				Models: []wire.TokenTotal{{Project: projAlpha, Shape: "pr", Model: "haiku", Calls: 1, Input: 10}}},
			{Project: projGamma, TaskID: "g1", Title: "gamma task", Shape: "pr"},
		}
		code, out, _ := runArgs(t, defaultRegistry, map[string]string{envURL: serveSnapshot(t, snap)}, "overview",
			projAlpha)
		for _, want := range []string{
			"worker tokens per task:",
			"#12 a1 build: 1100 tokens, USD-eq 0.0042, cache read 90%, late 1 of 4 calls, subagent 10%, " +
				"first review not_ready, 2 fix rounds, 1 red CI",
			"no PR a2 probe: 10 tokens, USD-eq unpriced (haiku), cache read 0%, late 0 of 0 calls, subagent 0%, " +
				"first review -, 0 fix rounds, 0 red CI",
		} {
			if code != 0 || !strings.Contains(out, want) {
				t.Errorf("overview = %d %q, want a line with %q", code, out, want)
			}
		}
		if strings.Contains(out, "g1") {
			t.Errorf("overview alpha = %q, want no gamma task", out)
		}
	})

	t.Run("ST-2_one_project_by_name_and_an_unknown_one_is_an_error", func(t *testing.T) {
		url := serveSnapshot(t, overviewSnapshot())
		code, out, _ := runArgs(t, defaultRegistry, map[string]string{envURL: url}, "overview", projGamma)
		if code != 0 || strings.Contains(out, projAlpha) || !strings.Contains(out, projGamma) {
			t.Errorf("overview gamma = %d %q, want only gamma", code, out)
		}
		code, _, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: url}, "overview", "nope")
		if code != 1 || !strings.Contains(errOut, `"nope"`) || !strings.Contains(errOut, "alpha, gamma") {
			t.Errorf("overview nope = %d %q, want exit 1 naming the project and the known ones", code, errOut)
		}
	})

	t.Run("ST-2_unreachable_daemon_is_an_error_not_an_empty_board", func(t *testing.T) {
		code, out, errOut := runArgs(t, defaultRegistry, map[string]string{envURL: "http://127.0.0.1:1"}, "overview")
		if code != 1 || out != "" || !strings.Contains(errOut, "overview:") {
			t.Errorf("overview = %d %q %q, want exit 1, no output and the cause", code, out, errOut)
		}
	})

	t.Run("ST-2_without_the_daemon_url_is_a_usage_error", func(t *testing.T) {
		code, _, errOut := runArgs(t, defaultRegistry, map[string]string{}, "overview")
		if code != 2 || !strings.Contains(errOut, envURL) {
			t.Errorf("overview = %d %q, want usage error naming %s", code, errOut, envURL)
		}
	})
}

func TestOverviewCountsIntakeWarningsIN18(t *testing.T) {
	got := renderBoard(wire.BoardProject{Project: projAlpha, IntakeWarned: 2})
	if !strings.Contains(got, "intake warnings (2)") {
		t.Errorf("board = %q; want the intake warning count", got)
	}
	if got := renderBoard(wire.BoardProject{Project: projAlpha}); strings.Contains(got, "intake warnings") {
		t.Errorf("board = %q; want no line without warnings", got)
	}
}
