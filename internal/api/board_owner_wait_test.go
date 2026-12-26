package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The fixtures of the owner-wait board tests.
const (
	// ownerGoQuestion is the id of a1's gated question.
	ownerGoQuestion = "go-a1"
	// listReady and listWaiting name the two owner lists.
	listReady, listWaiting = "ready", "waiting"
	// heldPaths are a1's allowed_paths and heldFile is a file of a2 inside them.
	heldPaths, heldFile = "src/**", "src/a.vue"
	// uiLaneBusy is the wait behind a1's lane.
	uiLaneBusy = "waits on a1: lane ui busy"
	// badVerdict is a verdict detail that does not parse.
	badVerdict = "garbage"
	// holdReason is the reason of the merge hold.
	holdReason = "merge broke"
)

// a1Event appends an event of a1 with attrs.
func a1Event(ctx context.Context, tx *store.Tx, typ model.EventType, attrs model.Attrs) error {
	_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: projAlpha, TaskID: "a1", Attrs: attrs})
	return err
}

// a1Verdict records a gate verdict of a1 for PR 159 at head h1.
func a1Verdict(ctx context.Context, tx *store.Tx, v model.GateVerdict) error {
	v.PR, v.Head, v.Summary = 159, "h1", "the gate's line"
	detail, attrs, err := v.Record()
	if err != nil {
		return err
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "a1",
		Detail: detail, Attrs: attrs})
	return err
}

// a1Asked opens a1's gated question for head.
func a1Asked(ctx context.Context, tx *store.Tx, head string) error {
	_, err := tx.AskQuestion(ctx, model.OwnerQuestion{ID: ownerGoQuestion, TaskID: "a1", Project: projAlpha,
		Kind: model.QuestionGated, Cause: model.StopGate, Question: "Project alpha: PR #159 of a1 needs your go.",
		Options: []model.Option{{Label: model.GatedGo}, {Label: "Wait"}}, Head: head})
	return err
}

// storedOwnerWait reads what model.AwaitsOwner needs about gating or needs_owner task a1 from the store.
func storedOwnerWait(t *testing.T, e *env) model.OwnerWait {
	t.Helper()
	ctx, ids := context.Background(), []model.TaskID{"a1"}
	newest := func(typ model.EventType) model.Event {
		evs, err := e.st.LatestEventsOf(ctx, typ, ids)
		if err != nil {
			t.Fatalf("read the newest %s: %v", typ, err)
		}
		return evs["a1"]
	}
	tasks, err := e.st.OpenTasks(ctx)
	if err != nil {
		t.Fatalf("OpenTasks: %v", err)
	}
	i := slices.IndexFunc(tasks, func(x model.Task) bool { return x.ID == "a1" })
	if i < 0 {
		t.Fatal("a1 is not open")
	}
	w := model.OwnerWait{State: tasks[i].State, Unpark: model.UnparkOwner, LastState: newest(model.EventTaskState),
		Verdict: newest(model.EventGateVerdict), Go: newest(model.EventOwnerGo), Carried: newest(model.EventGoCarried),
		Ended: newest(model.EventGoEnded), Resumed: newest(model.EventTaskResumed)}
	qs, err := e.st.OpenQuestions(ctx)
	if err != nil {
		t.Fatalf("OpenQuestions: %v", err)
	}
	for _, q := range qs {
		if q.TaskID == "a1" && q.Kind == model.QuestionGated {
			w.GoAsked, w.GoHead = true, q.Head
		}
	}
	return w
}

// ownerEntries are the entries of task id on the two owner lists of b.
func ownerEntries(b wire.BoardProject, id string) (waiting []wire.BoardTask, ready []wire.BoardReady) {
	for _, x := range b.Waiting {
		if x.ID == id {
			waiting = append(waiting, x)
		}
	}
	for _, x := range b.Ready {
		if x.ID == id {
			ready = append(ready, x)
		}
	}
	return waiting, ready
}

// see SCENARIOS BR-19, CH-110: the board lists a holder on an owner list exactly when model.AwaitsOwner names it,
// once, with what the owner does.
func TestBoardListsWhomAwaitsOwnerNames(t *testing.T) {
	ready := model.GateVerdict{State: model.VerdictGreen, Ready: true}
	green := model.GateVerdict{State: model.VerdictGreen}
	verdict := func(v model.GateVerdict, then ...func(context.Context, *store.Tx) error) func(context.Context, *store.Tx) error {
		return func(ctx context.Context, tx *store.Tx) error {
			if err := a1Verdict(ctx, tx, v); err != nil {
				return err
			}
			for _, f := range then {
				if err := f(ctx, tx); err != nil {
					return err
				}
			}
			return nil
		}
	}
	event := func(typ model.EventType, head string) func(context.Context, *store.Tx) error {
		return func(ctx context.Context, tx *store.Tx) error {
			attrs := model.Attrs{}
			if head != "" {
				attrs[model.AttrHead] = head
			}
			return a1Event(ctx, tx, typ, attrs)
		}
	}
	asked := func(head string) func(context.Context, *store.Tx) error {
		return func(ctx context.Context, tx *store.Tx) error { return a1Asked(ctx, tx, head) }
	}
	state := func(to model.TaskState, detail string) func(context.Context, *store.Tx) error {
		return func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskStateCause(ctx, "a1", to, model.StopOther, detail)
		}
	}
	mergeHold := func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.SetHold(ctx, model.Hold{ID: "h1", Project: projAlpha, Kind: model.HoldMerge, Reason: holdReason})
		return err
	}
	for _, tc := range []struct {
		name string
		seed func(context.Context, *store.Tx) error
		// list is "ready", "waiting" or "" for neither; reason is part of the entry's reason and question its question.
		list, reason, question string
	}{
		{name: "a_pr_ready_for_the_go_is_ready", seed: verdict(ready), list: listReady},
		{name: "a_red_guarded_path_verdict_waits_for_the_go", list: listWaiting, reason: "give the go for head h1",
			seed: verdict(model.GateVerdict{State: model.VerdictRed, Reason: model.ReasonGuardedPath})},
		{name: "a_green_verdict_with_a_go_question_for_its_head_waits_for_the_answer", list: listWaiting,
			seed: verdict(green, asked("h1")), reason: "answer question " + ownerGoQuestion, question: ownerGoQuestion},
		{name: "a_ready_pr_whose_go_ended_is_ready_again", list: listReady,
			seed: verdict(ready, event(model.EventOwnerGo, "h1"), event(model.EventGoEnded, "h1"))},
		{name: "a_ready_pr_whose_go_a_resume_dropped_is_ready_again", list: listReady,
			seed: verdict(ready, event(model.EventOwnerGo, ""), event(model.EventTaskResumed, ""))},
		{name: "a_needs_owner_task_waits_with_its_cause", list: listWaiting, reason: "asks the owner",
			seed: state(model.TaskNeedsOwner, "asks the owner")},
		{name: "a_ready_verdict_the_gate_left_behind_waits_under_its_head", list: listWaiting, reason: "give the go for head h1",
			seed: verdict(ready, func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateStarted, Project: projAlpha, TaskID: "a1",
					Detail: "#159 at h2"})
				return err
			})},
		{name: "pending_ci_is_on_no_owner_list"},
		{name: "a_red_verdict_a_fix_clears_is_on_no_owner_list",
			seed: verdict(model.GateVerdict{State: model.VerdictRed, Reason: model.ReasonChecksPending})},
		{name: "a_green_verdict_that_merges_by_itself_is_on_no_owner_list", seed: verdict(green)},
		{name: "a_go_question_for_another_head_is_on_no_owner_list", seed: verdict(green, asked("h0"))},
		{name: "a_given_go_is_on_no_owner_list", seed: verdict(ready, event(model.EventOwnerGo, "h1"))},
		{name: "a_go_that_stands_from_before_the_verdict_is_on_no_owner_list",
			seed: func(ctx context.Context, tx *store.Tx) error {
				if err := a1Event(ctx, tx, model.EventOwnerGo, model.Attrs{model.AttrHead: "h1"}); err != nil {
					return err
				}
				return a1Verdict(ctx, tx, ready)
			}},
		{name: "a_carried_go_is_on_no_owner_list",
			seed: verdict(ready, event(model.EventOwnerGo, "h0"), event(model.EventGoCarried, "h1"))},
		{name: "a_carried_go_after_a_go_without_a_head_is_on_no_owner_list",
			seed: func(ctx context.Context, tx *store.Tx) error {
				for _, f := range []func(context.Context, *store.Tx) error{event(model.EventOwnerGo, ""),
					event(model.EventGoCarried, "h1")} {
					if err := f(ctx, tx); err != nil {
						return err
					}
				}
				return a1Verdict(ctx, tx, ready)
			}},
		{name: "a_merge_behind_a_hold_is_on_no_owner_list", seed: verdict(green, mergeHold)},
		{name: "a_pr_ready_for_the_go_behind_a_hold_is_still_ready", list: listReady, seed: verdict(ready, mergeHold)},
	} {
		t.Run("BR-19_"+tc.name, func(t *testing.T) {
			e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = lanesInfo })
			seedWait(t, e, model.Task{ID: "a1", State: model.TaskGating, Lane: "ui"})
			if tc.seed != nil {
				e.tx(t, tc.seed)
			}
			awaits, err := model.AwaitsOwner(storedOwnerWait(t, e))
			if err != nil {
				t.Fatalf("model.AwaitsOwner: %v", err)
			}
			if awaits != (tc.list != "") {
				t.Fatalf("model.AwaitsOwner = %t, the case expects list %q", awaits, tc.list)
			}
			snap := snapshot(t, e)
			b := boardOf(t, snap, projAlpha)
			waiting, ready := ownerEntries(b, "a1")
			if listed := len(waiting)+len(ready) > 0; listed != awaits {
				t.Errorf("a1 on an owner list = %t, model.AwaitsOwner = %t: waiting %+v, ready %+v", listed, awaits, waiting, ready)
			}
			if !slices.ContainsFunc(snap.Tasks, func(x wire.Task) bool { return x.ID == "a1" }) {
				t.Error("a1 is not in the snapshot: its absence from the owner lists proves nothing")
			}
			var reason, question string
			switch {
			case tc.list == listReady && len(ready) == 1 && len(waiting) == 0:
				if !ready[0].GateVerdict.Ready || ready[0].GateVerdict.Head != "h1" {
					t.Errorf("ready a1 = %+v, want its verdict ready for head h1", ready[0])
				}
				return
			case tc.list == listWaiting && len(waiting) == 1 && len(ready) == 0:
				reason, question = waiting[0].Reason, waiting[0].QuestionID
			case tc.list == "":
				return
			default:
				t.Fatalf("a1 is not exactly once under %s: waiting %+v, ready %+v", tc.list, waiting, ready)
			}
			if !strings.Contains(reason, tc.reason) || question != tc.question {
				t.Errorf("a1 = reason %q question %q, want reason with %q and question %q", reason, question, tc.reason,
					tc.question)
			}
		})
	}
}

// see SCENARIOS BR-19, UI-7: a ready verdict newer than a go that names no head is ready again, with no carried go
// for its head.
func TestBoardReadyAgainAfterAGoWithoutAHead(t *testing.T) {
	e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = lanesInfo })
	seedWait(t, e, model.Task{ID: "a1", State: model.TaskGating, Lane: "ui"})
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := a1Event(ctx, tx, model.EventOwnerGo, model.Attrs{}); err != nil {
			return err
		}
		return a1Verdict(ctx, tx, model.GateVerdict{State: model.VerdictGreen, Ready: true})
	})
	waiting, ready := ownerEntries(boardOf(t, snapshot(t, e), projAlpha), "a1")
	if len(ready) != 1 || len(waiting) != 0 || ready[0].GateVerdict.Head != "h1" {
		t.Errorf("a1 = waiting %+v, ready %+v, want it once under ready for head h1", waiting, ready)
	}
}

// see SCENARIOS BR-19, CH-112: a task behind the reservation of a holder that waits for the owner is stuck, and that
// holder is on an owner list.
func TestBoardStuckBehindAnOwnerWaitingHolder(t *testing.T) {
	seed := func(t *testing.T, then func(context.Context, *store.Tx) error) wire.Snapshot {
		t.Helper()
		e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = lanesInfo })
		seedWait(t, e, model.Task{ID: "a1", State: model.TaskGating, Lane: "ui", AllowedPaths: []string{heldPaths}},
			model.Task{ID: "a2", Lane: "ui", AllowedPaths: []string{heldFile}})
		e.tx(t, then)
		return snapshot(t, e)
	}
	boardTask := func(t *testing.T, b wire.BoardProject, id string) wire.BoardTask {
		t.Helper()
		i := slices.IndexFunc(b.Next, func(x wire.BoardTask) bool { return x.ID == id })
		if i < 0 {
			t.Fatalf("next has no %s: %+v", id, b.Next)
		}
		return b.Next[i]
	}
	t.Run("BR-19_CH-112_a_task_behind_a_reservation_is_stuck_and_its_holder_is_ready_for_the_go", func(t *testing.T) {
		snap := seed(t, readyForGo)
		w := waitingOf(t, snap, "a2")
		if want := model.ReservedBy("a1", heldPaths); w == nil || w.Text != want || w.WaitKind != string(model.WaitStuck) {
			t.Errorf("a2 waiting = %+v, want class stuck and text %q", w, want)
		}
		b := boardOf(t, snap, projAlpha)
		if got := boardTask(t, b, "a2"); !got.Blocked || got.WaitKind != string(model.WaitStuck) ||
			got.WaitOn != "PR #159 of a1" {
			t.Errorf("board a2 = %+v, want it blocked and stuck behind PR #159 of a1", got)
		}
		if waiting, ready := ownerEntries(b, "a1"); len(ready) != 1 || len(waiting) != 0 {
			t.Errorf("a1 = waiting %+v, ready %+v, want it once under ready", waiting, ready)
		}
	})
	t.Run("BR-19_a_task_behind_a_holder_with_a_standing_go_stays_planned", func(t *testing.T) {
		snap := seed(t, func(ctx context.Context, tx *store.Tx) error {
			if err := a1Event(ctx, tx, model.EventOwnerGo, model.Attrs{model.AttrHead: "h1"}); err != nil {
				return err
			}
			return readyForGo(ctx, tx)
		})
		w := waitingOf(t, snap, "a2")
		if w == nil || w.Text != uiLaneBusy || w.WaitKind != string(model.WaitPlanned) {
			t.Errorf("a2 waiting = %+v, want it planned behind a1's lane", w)
		}
		b := boardOf(t, snap, projAlpha)
		if got := boardTask(t, b, "a2"); got.WaitKind != string(model.WaitPlanned) {
			t.Errorf("board a2 = %+v, want it planned", got)
		}
		if waiting, ready := ownerEntries(b, "a1"); len(ready)+len(waiting) != 0 {
			t.Errorf("a1 = waiting %+v, ready %+v, want it on no owner list: its go stands and it merges", waiting, ready)
		}
		if g := gateOf(t, b, "a1"); g.PR != 159 {
			t.Errorf("gating a1 = %+v, want it listed with PR #159", g)
		}
	})
}

// noQuestions is a Source whose question read of a task fails.
type noQuestions struct{ Source }

func (noQuestions) TaskQuestions(context.Context, model.TaskID) ([]model.OwnerQuestion, error) {
	return nil, errStore
}

// see SCENARIOS BR-19: a fact of a holder the board cannot read is an error that names the task or a listed reason,
// never "not waiting".
func TestBoardOwnerWaitFailsClosed(t *testing.T) {
	gating := wire.Task{ID: "a1", Project: projAlpha, State: string(model.TaskGating)}
	t.Run("BR-19_an_unreadable_question_fails_the_board_and_the_snapshot_naming_the_task", func(t *testing.T) {
		var src noQuestions
		e := newEnvConfig(t, func(c *Config) {
			c.ProjectInfo = lanesInfo
			src.Source = c.Source
			c.Source = src
		})
		seedWait(t, e, model.Task{ID: "a1", State: model.TaskGating, Lane: "ui"})
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if err := a1Verdict(ctx, tx, model.GateVerdict{State: model.VerdictGreen}); err != nil {
				return err
			}
			return a1Asked(ctx, tx, "h1")
		})
		if got := e.do(t, http.MethodGet, "/api/v1/snapshot", ownerToken, nil); got.StatusCode != http.StatusInternalServerError {
			t.Errorf("snapshot = %d, want 500: an unreadable question is never \"not waiting\"", got.StatusCode)
		}
		_, err := ownerStepOf(context.Background(), src, gating, nil, ownerGoQuestion)
		if err == nil || !strings.Contains(err.Error(), `"a1"`) {
			t.Errorf("ownerStepOf = %v, want an error that names a1", err)
		}
	})
	t.Run("BR-19_an_unreadable_go_event_fails_the_board_and_the_snapshot_naming_the_task", func(t *testing.T) {
		var src noEvents
		e := newEnvConfig(t, func(c *Config) {
			c.ProjectInfo = lanesInfo
			src.Source = c.Source
			c.Source = src
		})
		seedWait(t, e, model.Task{ID: "a1", State: model.TaskGating, Lane: "ui"})
		e.tx(t, readyForGo)
		if got := e.do(t, http.MethodGet, "/api/v1/snapshot", ownerToken, nil); got.StatusCode != http.StatusInternalServerError {
			t.Errorf("snapshot = %d, want 500: unreadable go events are never \"not waiting\"", got.StatusCode)
		}
		_, err := readGate(context.Background(), src, gating, wire.Run{}, "")
		if err == nil || !strings.Contains(err.Error(), `"a1"`) {
			t.Errorf("readGate = %v, want an error that names a1", err)
		}
	})
	t.Run("BR-19_an_unreadable_verdict_is_an_error_that_names_the_task", func(t *testing.T) {
		events := []model.Event{{Seq: 3, Type: model.EventGateVerdict, TaskID: "a1", Detail: badVerdict}}
		step, err := ownerStepOf(context.Background(), nil, gating, events, "")
		if err == nil || !strings.Contains(err.Error(), `"a1"`) || step.awaits {
			t.Errorf("ownerStepOf = %+v, %v, want an error that names a1", step, err)
		}
	})
	t.Run("BR-19_UI-11_a_gating_task_with_an_unreadable_verdict_is_listed_as_waiting", func(t *testing.T) {
		e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = lanesInfo })
		seedWait(t, e, model.Task{ID: "a1", State: model.TaskGating, Lane: "ui"})
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "a1",
				Detail: badVerdict})
			return err
		})
		waiting, ready := ownerEntries(boardOf(t, snapshot(t, e), projAlpha), "a1")
		if len(waiting) != 1 || len(ready) != 0 || !strings.HasPrefix(waiting[0].Reason, unparsedReason) {
			t.Errorf("a1 = waiting %+v, ready %+v, want it once under waiting as unparsed", waiting, ready)
		}
	})
}
