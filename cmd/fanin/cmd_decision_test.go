package main

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// addDecision stores an open decision on task a1 and returns its ID.
func addDecision(t *testing.T, st *store.Store) string {
	t.Helper()
	var id string
	if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		var err error
		id, err = tx.AddDecision(ctx, model.Decision{TaskID: "a1", RunID: "r1", Project: projAlpha, Question: "parse or read?",
			Options: []model.Option{{Label: "parse"}, {Label: "read"}}, Chosen: 1, Why: "matches the package"})
		return err
	}); err != nil {
		t.Fatalf("AddDecision: %v", err)
	}
	return id
}

func TestDecisionLineImportant(t *testing.T) {
	d := wire.Decision{ID: "d1", State: "open", TaskID: "a1", Question: "q?", Chosen: 1, Why: "w", Options: []wire.Option{{Label: "x"}}}
	if got := decisionLine(d); strings.Contains(got, decisionImportant) {
		t.Errorf("decisionLine = %q, want no important marker", got)
	}
	d.Important = true
	if got := decisionLine(d); !strings.Contains(got, decisionImportant) {
		t.Errorf("OA-46: decisionLine = %q, want the important marker", got)
	}
}

func TestDecisionCommand(t *testing.T) {
	t.Run("OA-42_list_shows_the_state_and_confirm_resolves_it", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		id := addDecision(t, st)
		code, out, errOut := ownerRun(t, url, decisionCmd, "list", "--open")
		if code != cli.ExitOK || !strings.Contains(out, "["+string(model.DecisionOpen)+"]") || !strings.Contains(out, "parse or read? -> read") {
			t.Fatalf("list = %d, %q, %q; want the open decision with the chosen option", code, out, errOut)
		}
		if code, out, errOut := ownerRun(t, url, decisionCmd, "confirm", id); code != cli.ExitOK || out != id+": confirmed\n" {
			t.Fatalf("confirm = %d, %q, %q", code, out, errOut)
		}
		if _, out, _ := ownerRun(t, url, decisionCmd, "list", "--open"); out != decisionListEmpty+"\n" {
			t.Errorf("open list after confirm = %q, want none", out)
		}
		if _, out, _ := ownerRun(t, url, decisionCmd, "list"); !strings.Contains(out, "["+string(model.DecisionConfirmed)+"]") {
			t.Errorf("full list = %q, want the confirmed decision", out)
		}
	})
	t.Run("OA-43_overturn_of_a_confirmed_decision_exits_one", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		id := addDecision(t, st)
		ownerRun(t, url, decisionCmd, "confirm", id)
		code, _, errOut := ownerRun(t, url, decisionCmd, "overturn", id, "--text", "use read")
		if code != cli.ExitError || !strings.Contains(errOut, "already resolved") {
			t.Errorf("overturn = %d, %q; want a refusal", code, errOut)
		}
	})
	t.Run("OA-44_overturn_without_a_follow_up_queue_is_refused_and_records_nothing", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		id := addDecision(t, st)
		if code, _, errOut := ownerRun(t, url, decisionCmd, "overturn", id, "--text", "use read"); code != cli.ExitError {
			t.Fatalf("overturn = %d, %q; want 1", code, errOut)
		}
		d, err := st.Decision(context.Background(), id)
		if err != nil || d.State != model.DecisionOpen {
			t.Errorf("decision = %+v, %v; want it still open", d, err)
		}
	})
	t.Run("OA-42_usage_errors", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		for _, args := range [][]string{
			{decisionCmd}, {decisionCmd, "frobnicate"}, {decisionCmd, decisionConfirm}, {decisionCmd, "overturn", "d1"},
			{decisionCmd, "overturn"}, {decisionCmd, "list", "surplus"},
		} {
			if code, _, errOut := ownerRun(t, url, args...); code != cli.ExitUsage {
				t.Errorf("%v = %d, %q; want a usage error", args, code, errOut)
			}
		}
	})
	t.Run("OA-42_unknown_decision_exits_one", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		if code, _, errOut := ownerRun(t, url, decisionCmd, "confirm", "nope"); code != cli.ExitError {
			t.Errorf("confirm = %d, %q; want 1", code, errOut)
		}
	})
}

const projectFlag = "--project"

func TestDecisionConfirmAll(t *testing.T) {
	t.Run("OA-56_all_confirms_every_open_decision_and_says_how_many", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		a, b := addDecision(t, st), addDecision(t, st)
		code, out, errOut := ownerRun(t, url, decisionCmd, decisionConfirm, "--all")
		if code != cli.ExitOK || !strings.Contains(out, a+": confirmed") || !strings.Contains(out, b+": confirmed") ||
			!strings.Contains(out, "2 confirmed") {
			t.Fatalf("confirm --all = %d, %q, %q; want both confirmed and a summary", code, out, errOut)
		}
		if _, out, _ := ownerRun(t, url, decisionCmd, "list", "--open"); out != decisionListEmpty+"\n" {
			t.Errorf("open list after confirm --all = %q, want none", out)
		}
	})
	t.Run("OA-56_all_with_a_project_leaves_the_other_projects_open", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		id := addDecision(t, st)
		code, out, errOut := ownerRun(t, url, decisionCmd, decisionConfirm, "--all", projectFlag, "no-such-project")
		if code != cli.ExitOK || !strings.Contains(out, "no open decisions to confirm") {
			t.Fatalf("confirm --all --project = %d, %q, %q; want nothing to confirm", code, out, errOut)
		}
		d, err := st.Decision(context.Background(), id)
		if err != nil || d.State != model.DecisionOpen {
			t.Errorf("decision = %+v, %v; want it still open", d, err)
		}
		if code, out, errOut := ownerRun(t, url, decisionCmd, decisionConfirm, "--all", projectFlag, projAlpha); code != cli.ExitOK ||
			!strings.Contains(out, id+": confirmed") {
			t.Errorf("confirm --all --project %s = %d, %q, %q; want it confirmed", projAlpha, code, out, errOut)
		}
	})
	t.Run("OA-56_all_with_nothing_open_is_not_an_error", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		if code, out, _ := ownerRun(t, url, decisionCmd, decisionConfirm, "--all"); code != cli.ExitOK || !strings.Contains(out, "no open decisions to confirm") {
			t.Errorf("confirm --all = %d, %q; want ok and no open decisions", code, out)
		}
	})
	t.Run("OA-56_all_and_an_id_or_project_without_all_is_a_usage_error", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		for _, args := range [][]string{
			{decisionCmd, decisionConfirm, "--all", "d1"}, {decisionCmd, decisionConfirm, projectFlag, projAlpha}, {decisionCmd, decisionConfirm, "d1", projectFlag, projAlpha},
		} {
			if code, _, errOut := ownerRun(t, url, args...); code != cli.ExitUsage {
				t.Errorf("%v = %d, %q; want a usage error", args, code, errOut)
			}
		}
	})
}

func TestRenderDecisions(t *testing.T) {
	ds := []wire.Decision{
		{ID: "d1", TaskID: "a1", Project: projAlpha, Question: "parse or read?", State: string(model.DecisionOpen), Chosen: 2,
			Why: "matches", Options: []wire.Option{{Label: "parse"}, {Label: "read"}}},
		{ID: "d2", TaskID: "a1", Project: projAlpha, State: string(model.DecisionConfirmed)},
		{ID: "d3", TaskID: "b1", Project: "gamma-two", State: string(model.DecisionOpen)},
	}
	t.Run("OA-42_overview_lists_only_the_open_decisions_of_the_project", func(t *testing.T) {
		got := renderDecisions(ds, projAlpha)
		if !strings.Contains(got, "worker decisions to review (1):") || !strings.Contains(got, "d1 a1: parse or read? -> read (matches)") ||
			strings.Contains(got, "d2") || strings.Contains(got, "d3") {
			t.Errorf("renderDecisions = %q", got)
		}
	})
	t.Run("OA-46_important_decisions_come_first_and_are_marked", func(t *testing.T) {
		mixed := []wire.Decision{ds[0], {ID: "d4", TaskID: "a1", Project: projAlpha, Question: "scope?", State: string(model.DecisionOpen),
			Chosen: 1, Important: true, Options: []wire.Option{{Label: "keep"}}}}
		got := renderDecisions(mixed, projAlpha)
		if i4, i1 := strings.Index(got, "d4"), strings.Index(got, "d1"); i4 < 0 || i1 < 0 || i4 > i1 || !strings.Contains(got, decisionImportant) {
			t.Errorf("renderDecisions = %q, want d4 (important) before d1", got)
		}
	})
	t.Run("OA-42_an_empty_section_prints_a_dash", func(t *testing.T) {
		if got := renderDecisions(nil, projAlpha); !strings.Contains(got, "(0):") || !strings.Contains(got, overviewEmpty) {
			t.Errorf("renderDecisions = %q", got)
		}
	})
}
