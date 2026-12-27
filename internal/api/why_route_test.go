package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
)

// noTypedEvents is a store whose reads of one event type fail.
type noTypedEvents struct{ *store.Store }

func (noTypedEvents) TaskEventsOfType(context.Context, model.TaskID, model.EventType) ([]model.Event, error) {
	return nil, errStore
}

// whyEnv serves the routes over a fresh store whose logs land in the returned sink.
func whyEnv(t *testing.T) (*env, *syncBuf) {
	t.Helper()
	logs := &syncBuf{}
	e := newEnvConfig(t, func(c *Config) { c.Logger = slog.New(slog.NewTextHandler(logs, nil)) })
	return e, logs
}

// whyTask stores task id of alpha in state.
func whyTask(t *testing.T, e *env, id model.TaskID, state model.TaskState) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: "why", Shape: model.ShapePR}); err != nil {
			return err
		}
		if state == model.TaskQueued {
			return nil
		}
		return tx.SetTaskState(ctx, id, state, "test")
	})
}

// TestWhyRoute answers GET /api/v1/tasks/{id}/why from the store (SCENARIOS ST-7).
func TestWhyRoute(t *testing.T) {
	ctx := context.Background()
	t.Run("ST-7_paused_project_is_the_reason", func(t *testing.T) {
		e, _ := whyEnv(t)
		whyTask(t, e, "w1", model.TaskQueued)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.RequestPause(ctx, projAlpha)
			return err
		})
		got, err := client.New(e.srv.URL, ownerToken, nil).Why(ctx, "w1")
		if err != nil {
			t.Fatalf("Why: %v", err)
		}
		if got.ReasonCode != string(WhyProjectPaused) || !strings.Contains(got.Sentence, projAlpha) ||
			got.Since.IsZero() {
			t.Errorf("why = %+v, want %q naming %s with a since", got, WhyProjectPaused, projAlpha)
		}
	})
	t.Run("ST-7_armed_timer_is_read_from_the_store", func(t *testing.T) {
		e, _ := whyEnv(t)
		whyTask(t, e, "w1", model.TaskRunning)
		due := t0.Add(time.Hour)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: "w1", Kind: whyTimerKind, DueAt: due})
			return err
		})
		got, err := client.New(e.srv.URL, ownerToken, nil).Why(ctx, "w1")
		if err != nil {
			t.Fatalf("Why: %v", err)
		}
		if got.ReasonCode != string(WhyTimer) || !strings.Contains(got.Sentence, due.Format(time.RFC3339)) {
			t.Errorf("why = %+v, want %q naming %s", got, WhyTimer, due.Format(time.RFC3339))
		}
	})
	t.Run("WD-41_a_failing_timer_is_named_whatever_holds_the_task", func(t *testing.T) {
		e, _ := whyEnv(t)
		whyTask(t, e, "w1", model.TaskRunning)
		retry := t0.Add(time.Hour)
		arm := func(ctx context.Context, tx *store.Tx, id string) error {
			_, err := tx.ArmTimer(ctx, store.Timer{ID: id, Project: projAlpha, TaskID: "w1", Kind: whyTimerKind, DueAt: retry})
			return err
		}
		failed := func(ctx context.Context, tx *store.Tx, id, cause string) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: "timer_failed", Project: projAlpha, TaskID: "w1", Detail: cause,
				Attrs: model.Attrs{"timer": whyTimerKind, "timer_id": id}})
			return err
		}
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if err := failed(ctx, tx, "gone", "old cause"); err != nil {
				return err
			}
			if err := failed(ctx, tx, "tm1", whyTimerKind+" timer failed: probe exploded"); err != nil {
				return err
			}
			if err := arm(ctx, tx, "tm1"); err != nil {
				return err
			}
			_, err := tx.AskQuestion(ctx, model.OwnerQuestion{TaskID: "w1", Kind: model.QuestionStuck, Cause: model.StopOther,
				Question: "why?", Options: []model.Option{{Label: "a"}, {Label: "b"}}})
			return err
		})
		got, err := client.New(e.srv.URL, ownerToken, nil).Why(ctx, "w1")
		if err != nil {
			t.Fatalf("Why: %v", err)
		}
		for _, w := range []string{"owner's answer", whyTimerKind, "probe exploded", retry.Format(time.RFC3339)} {
			if !strings.Contains(got.Sentence, w) {
				t.Errorf("sentence %q lacks %q", got.Sentence, w)
			}
		}
		if got.ReasonCode != string(WhyOwnerQuestion) || strings.Contains(got.Sentence, "old cause") {
			t.Errorf("why = %+v, want %q without the timer that is gone", got, WhyOwnerQuestion)
		}
	})
	t.Run("ST-7_unknown_task_is_404", func(t *testing.T) {
		e, _ := whyEnv(t)
		_, err := client.New(e.srv.URL, ownerToken, nil).Why(ctx, "nope")
		var apiErr *client.Error
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound {
			t.Errorf("err = %v, want a 404", err)
		}
	})
	t.Run("ST-7_store_error_is_500_never_a_guessed_reason", func(t *testing.T) {
		e, _ := whyEnv(t)
		whyTask(t, e, "w1", model.TaskQueued)
		_, err := serveSource(t, failingSource{Source: e.st}).Why(ctx, "w1")
		var apiErr *client.Error
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusInternalServerError {
			t.Errorf("err = %v, want a 500", err)
		}
	})
	t.Run("WD-41_unreadable_timer_failures_are_500", func(t *testing.T) {
		e, _ := whyEnv(t)
		whyTask(t, e, "w1", model.TaskRunning)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: "w1", Kind: whyTimerKind, DueAt: t0.Add(time.Hour)})
			return err
		})
		_, err := serveSource(t, noTypedEvents{e.st}).Why(ctx, "w1")
		var apiErr *client.Error
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusInternalServerError {
			t.Errorf("err = %v, want a 500", err)
		}
	})
}

// TestWhyNoDriverIsLogged: a task nothing drives answers no_driver and logs it as a bug (SCENARIOS BR-13).
func TestWhyNoDriverIsLogged(t *testing.T) {
	t.Run("BR-13_no_driver_is_logged", func(t *testing.T) {
		e, logs := whyEnv(t)
		whyTask(t, e, "w1", model.TaskRunning)
		got, err := client.New(e.srv.URL, ownerToken, nil).Why(context.Background(), "w1")
		if err != nil {
			t.Fatalf("Why: %v", err)
		}
		if got.ReasonCode != string(WhyNoDriver) {
			t.Errorf("reason = %q, want %q", got.ReasonCode, WhyNoDriver)
		}
		if l := logs.String(); !strings.Contains(l, "level=ERROR") || !strings.Contains(l, "task_id=w1") ||
			!strings.Contains(l, whyNoDriverLog) {
			t.Errorf("log = %q, want an error naming task w1", l)
		}
	})
}

// TestWhyRouteVerifiedAfter: a verified after edge keeps naming the merged predecessor until its hook passed (CH-67).
func TestWhyRouteVerifiedAfter(t *testing.T) {
	cases := []struct {
		name     string
		verified bool
		hook     model.EventType
		reason   WhyCode
		words    string
	}{
		{"CH-67_a_failed_hook_names_the_predecessor_and_the_failure", true, model.EventHookFailed, WhyAfterTasks, "post-merge hook failed"},
		{"CH-67_a_missing_hook_end_is_not_a_pass", true, "", WhyAfterTasks, "has not passed"},
		{"CH-67_a_passed_hook_frees_the_dependent", true, model.EventHookFinished, WhyReady, ""},
		{"CH-68_plain_after_ignores_a_failed_hook", false, model.EventHookFailed, WhyReady, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, _ := whyEnv(t)
			e.tx(t, func(ctx context.Context, tx *store.Tx) error {
				dep := model.Task{ID: "w2", Project: projAlpha, Title: "dep", Shape: model.ShapePR, After: []model.TaskID{"w1"}}
				if c.verified {
					dep.AfterVerified = []model.TaskID{"w1"}
				}
				for _, tk := range []model.Task{{ID: "w1", Project: projAlpha, Title: "pred", Shape: model.ShapePR}, dep} {
					if err := tx.CreateTask(ctx, tk); err != nil {
						return err
					}
				}
				for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskPostMerge} {
					if err := tx.SetTaskState(ctx, "w1", st, "test"); err != nil {
						return err
					}
				}
				for _, typ := range []model.EventType{model.EventMerged, c.hook} {
					if typ == "" {
						continue
					}
					if _, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: projAlpha, TaskID: "w1"}); err != nil {
						return err
					}
				}
				return tx.SetTaskState(ctx, "w1", model.TaskDone, "test")
			})
			got, err := client.New(e.srv.URL, ownerToken, nil).Why(context.Background(), "w2")
			if err != nil {
				t.Fatalf("Why: %v", err)
			}
			if got.ReasonCode != string(c.reason) || !strings.Contains(got.Sentence, c.words) {
				t.Errorf("why = %+v; want %q containing %q", got, c.reason, c.words)
			}
		})
	}
}

// see SCENARIOS ST-9
func TestWhyRouteGateST9(t *testing.T) {
	ctx := context.Background()
	running := func() *model.GateRecord {
		return &model.GateRecord{Phase: model.GatePhaseCI, Since: t0, ReadAt: t0,
			Reading: model.GateReading{Head: gateHead, Base: model.GateBaseUpToDate, CI: model.GateCIRunning, Total: 1,
				Open: []string{gateCheck}, Review: model.GateReviewReady}}
	}
	t.Run("ST-9_a_gating_task_carries_the_snapshot_gate", func(t *testing.T) {
		e, _ := whyEnv(t)
		gatingTask(t, e, "g1", 11, running())
		got, err := client.New(e.srv.URL, ownerToken, nil).Why(ctx, "g1")
		if err != nil {
			t.Fatalf("Why: %v", err)
		}
		want := gatesOf(snapshot(t, e))["g1"]
		if diff := cmp.Diff(want, got.Gate); diff != "" {
			t.Errorf("gate (-snapshot +why):\n%s", diff)
		}
		if got.ReasonCode != string(WhyGate) || got.Sentence != want.Sentence || want.Word == "" {
			t.Errorf("why = %+v, want code %q with the gate sentence %q", got, WhyGate, want.Sentence)
		}
	})
	t.Run("ST-9_a_queued_task_has_no_gate_field", func(t *testing.T) {
		e, _ := whyEnv(t)
		whyTask(t, e, "w1", model.TaskQueued)
		resp := e.do(t, http.MethodGet, "/api/v1/tasks/w1/why", ownerToken, nil)
		var body map[string]any
		if err := json.Unmarshal(resp.Body, &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if _, ok := body["gate"]; ok || body["reason_code"] == nil {
			t.Errorf("why = %v, want a reason without a gate", body)
		}
	})
	t.Run("ST-9_done_since_is_not_read", func(t *testing.T) {
		e, _ := whyEnv(t)
		gatingTask(t, e, "g1", 11, running())
		resp := e.do(t, http.MethodGet, "/api/v1/tasks/g1/why?done_since=x", ownerToken, nil)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("status = %d, want 200", resp.StatusCode)
		}
	})
	t.Run("ST-9_next_look_is_the_earliest_armed_gate_timer", func(t *testing.T) {
		e, _ := whyEnv(t)
		gatingTask(t, e, "g1", 11, running())
		c := client.New(e.srv.URL, ownerToken, nil)
		nextLook := func() *time.Time {
			t.Helper()
			got, err := c.Why(ctx, "g1")
			if err != nil {
				t.Fatalf("Why: %v", err)
			}
			return got.NextLook
		}
		arm := func(kind string, due time.Time) {
			t.Helper()
			e.tx(t, func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: "g1", Kind: kind, DueAt: due})
				return err
			})
		}
		arm(whyTimerKind, t0.Add(time.Second))
		if got := nextLook(); got != nil {
			t.Errorf("next_look = %v without a gate timer, want none", got)
		}
		arm(gate.TimerRetry, t0.Add(8*time.Minute))
		arm(gate.TimerPoll, t0.Add(time.Minute))
		if got := nextLook(); got == nil || !got.Equal(t0.Add(time.Minute)) {
			t.Errorf("next_look = %v, want %v", got, t0.Add(time.Minute))
		}
	})
	t.Run("ST-9_an_unreadable_ci_history_is_an_error", func(t *testing.T) {
		e := newEnvConfig(t, func(c *Config) { c.Source = failingSpans{c.Source.(*store.Store)} })
		gatingTask(t, e, "g1", 11, running())
		if resp := e.do(t, http.MethodGet, "/api/v1/tasks/g1/why", ownerToken, nil); resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("status = %d, want 500", resp.StatusCode)
		}
	})
}

// TestWhyRouteWaits: the drain, a verify in flight and a slot wait are read from fanind (SCENARIOS WD-34 to WD-36).
func TestWhyRouteWaits(t *testing.T) {
	ctx := context.Background()
	reported := func(t *testing.T, e *env) {
		t.Helper()
		whyTask(t, e, "w1", model.TaskRunning)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateRun(ctx, model.Run{ID: "w1-r1", TaskID: "w1", Number: 1, Slot: 1, Token: "t"}); err != nil {
				return err
			}
			for _, st := range []model.RunState{model.RunWorking, model.RunReported} {
				if err := tx.SetRunState(ctx, "w1-r1", st, ""); err != nil {
					return err
				}
			}
			return nil
		})
	}
	why := func(t *testing.T, e *env, id string) wire.Why {
		t.Helper()
		got, err := client.New(e.srv.URL, ownerToken, nil).Why(ctx, id)
		if err != nil {
			t.Fatalf("Why: %v", err)
		}
		return got
	}

	t.Run("LD-17_a_task_no_host_takes_is_told_per_host", func(t *testing.T) {
		wait := model.Waiting{Short: "host A is full"}
		e := newEnvConfig(t, func(c *Config) {
			c.Queue = func() []model.ProjectQueue {
				w := wait
				return []model.ProjectQueue{{Project: projAlpha, Entries: []model.QueueEntry{{Task: model.Task{ID: "w0"}},
					{Task: model.Task{ID: "w1"}, Wait: &w}}}}
			}
		})
		whyTask(t, e, "w1", model.TaskQueued)
		for _, c := range []struct {
			kind model.WaitKind
			text string
		}{
			{model.WaitHostFull, "waits: host A is full (6 of 6 workers)"},
			{model.WaitHost, "waits: its worktree is on host A, which is unreachable. A started task never moves"},
		} {
			wait.Kind, wait.Text = c.kind, c.text
			if got := why(t, e, "w1"); got.ReasonCode != string(WhyTimer) || got.Sentence != "task w1 "+c.text+"." {
				t.Errorf("why = %+v, want %s: task w1 %s.", got, WhyTimer, c.text)
			}
		}
	})
	t.Run("WD-34_the_process_drain_is_named", func(t *testing.T) {
		sw := drain.New()
		e := newEnvConfig(t, func(c *Config) { c.Drain = sw })
		reported(t, e)
		sw.Start()
		if got := why(t, e, "w1"); got.ReasonCode != string(WhyHold) || !strings.Contains(got.Sentence, "deploy") {
			t.Errorf("why = %+v, want %q", got, WhyHold)
		}
	})
	t.Run("DP-25_the_deploy_drain_holds_a_queued_task", func(t *testing.T) {
		e := newEnv(t)
		whyTask(t, e, "w1", model.TaskQueued)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.StartDeployDrain(ctx, 24*365*100*time.Hour)
			return err
		})
		if got := why(t, e, "w1"); got.ReasonCode != string(WhyHold) || !strings.Contains(got.Sentence, "deploy") {
			t.Errorf("why = %+v, want %q", got, WhyHold)
		}
	})
	t.Run("WD-35_a_verify_in_flight_is_named", func(t *testing.T) {
		sw := drain.New()
		e := newEnvConfig(t, func(c *Config) { c.Drain = sw })
		reported(t, e)
		end, err := sw.BeginVerify("w1-r1")
		if err != nil {
			t.Fatal(err)
		}
		defer end()
		if got := why(t, e, "w1"); got.ReasonCode != string(WhyLease) || !strings.Contains(got.Sentence, "verify") {
			t.Errorf("why = %+v, want %q", got, WhyLease)
		}
	})
	t.Run("WD-36_a_slot_wait_names_the_task_that_holds_the_slot", func(t *testing.T) {
		e := newEnv(t)
		whyTask(t, e, "w1", model.TaskRunning)
		whyTask(t, e, "holder", model.TaskRunning)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "w1", model.TaskGating, "test"); err != nil {
				return err
			}
			v := model.GateVerdict{Gate: forgeGH, PR: 7, Head: whyHead, State: model.VerdictRed, Reason: model.ReasonCIRed, At: t0}
			detail, attrs, err := v.Record()
			if err != nil {
				return err
			}
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "w1",
				Detail: detail, Attrs: attrs}); err != nil {
				return err
			}
			_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventSlotWaitStarted, Project: projAlpha, TaskID: "w1",
				Detail: "waits"})
			return err
		})
		got := why(t, e, "w1")
		if got.ReasonCode != string(WhyNoSlot) || !strings.Contains(got.Sentence, "holder") {
			t.Errorf("why = %+v, want %q naming holder", got, WhyNoSlot)
		}
	})
}

// failingMilestone is a store whose milestones cannot be read.
type failingMilestone struct{ *store.Store }

func (failingMilestone) Milestone(context.Context, model.MilestoneID) (model.Milestone, error) {
	return model.Milestone{}, errors.New("disk gone")
}

// TestWhyRouteBacklogMilestone: a backlog task names its milestone's start only while that can still come (SCENARIOS BR-12).
func TestWhyRouteBacklogMilestone(t *testing.T) {
	const start = "milestone " + msID + " starts"
	parked := func(t *testing.T, e *env, states ...model.MilestoneState) {
		t.Helper()
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if _, err := tx.CreateMilestone(ctx, model.Milestone{Project: projAlpha, Title: msTitle, Goal: "g"}); err != nil {
				return err
			}
			for _, s := range states {
				if err := tx.SetMilestoneState(ctx, msID, s, "test"); err != nil {
					return err
				}
			}
			return tx.CreateTask(ctx, model.Task{ID: "w1", Project: projAlpha, Title: "why", Shape: model.ShapePR,
				State: model.TaskBacklog, Milestone: msID})
		})
	}
	cases := []struct {
		name   string
		states []model.MilestoneState
		starts bool
	}{
		{"BR-12_a_planned_milestone_names_its_start", nil, true},
		{"BR-12_an_active_milestone_names_only_the_promote", []model.MilestoneState{model.MilestoneActive}, false},
		{"BR-12_a_closed_milestone_names_only_the_promote", []model.MilestoneState{model.MilestoneClosed}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, _ := whyEnv(t)
			parked(t, e, c.states...)
			got, err := client.New(e.srv.URL, ownerToken, nil).Why(context.Background(), "w1")
			if err != nil {
				t.Fatalf("Why: %v", err)
			}
			if got.ReasonCode != string(WhyOwnerAction) || !strings.Contains(got.Sentence, "promotes it") ||
				strings.Contains(got.Sentence, start) != c.starts {
				t.Errorf("why = %+v; want %q with the promote, naming the start: %t", got, WhyOwnerAction, c.starts)
			}
		})
	}
	t.Run("BR-12_an_unreadable_milestone_is_an_error", func(t *testing.T) {
		e := newEnvConfig(t, func(c *Config) { c.Source = failingMilestone{c.Source.(*store.Store)} })
		parked(t, e)
		if resp := e.do(t, http.MethodGet, "/api/v1/tasks/w1/why", ownerToken, nil); resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("status = %d, want 500", resp.StatusCode)
		}
	})
}

// failingTaskStates is a store whose latest events cannot be read.
type failingTaskStates struct{ *store.Store }

func (failingTaskStates) LatestEventsOf(context.Context, model.EventType, []model.TaskID) (map[model.TaskID]model.Event,
	error) {
	return nil, errors.New("disk gone")
}

// TestWhyRouteBacklogPull: the route names the backlog pull from the config and the task's events (SCENARIOS CH-123).
func TestWhyRouteBacklogPull(t *testing.T) {
	fixes := func(c *Config) { c.BacklogPulls = func(t model.Task) bool { return strings.HasPrefix(t.Title, "fix") } }
	park := func(t *testing.T, e *env, id model.TaskID, title string) {
		t.Helper()
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: title, Shape: model.ShapePR,
				State: model.TaskBacklog})
		})
	}
	why := func(t *testing.T, e *env, id string) string {
		t.Helper()
		got, err := client.New(e.srv.URL, ownerToken, nil).Why(context.Background(), id)
		if err != nil {
			t.Fatalf("Why: %v", err)
		}
		return got.Sentence
	}
	t.Run("CH-123_a_parked_fix_names_the_pull_only_where_the_project_pulls", func(t *testing.T) {
		e := newEnvConfig(t, fixes)
		park(t, e, "f1", "fix: a")
		park(t, e, "d1", "docs: b")
		if got := why(t, e, "f1"); !strings.Contains(got, whyPullable) || !strings.Contains(got, "promotes it") {
			t.Errorf("why f1 = %q, want the promote and the pull", got)
		}
		if got := why(t, e, "d1"); strings.Contains(got, whyPullable) || !strings.Contains(got, "promotes it") {
			t.Errorf("why d1 = %q, want only the promote", got)
		}
		off := newEnv(t)
		park(t, off, "f1", "fix: a")
		if got := why(t, off, "f1"); strings.Contains(got, whyPullable) || !strings.Contains(got, "promotes it") {
			t.Errorf("why f1 without the pull = %q, want only the promote", got)
		}
	})
	t.Run("CH-123_a_pulled_task_says_so_and_a_promoted_one_does_not", func(t *testing.T) {
		e := newEnvConfig(t, fixes)
		park(t, e, "f1", "fix: a")
		park(t, e, "f2", "fix: b")
		if moved, err := e.st.PullBacklog(context.Background(), "f1", sched.PullsTask); err != nil || !moved {
			t.Fatalf("PullBacklog = %t, %v, want moved", moved, err)
		}
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "f2", model.TaskQueued, "promoted from the backlog by the owner")
		})
		if got := why(t, e, "f1"); !strings.Contains(got, whyPulled) {
			t.Errorf("why f1 = %q, want %q", got, whyPulled)
		}
		if got := why(t, e, "f2"); strings.Contains(got, whyPulled) || got == "" {
			t.Errorf("why f2 = %q, want no pull", got)
		}
	})
	t.Run("CH-123_an_unreadable_task_state_is_an_error", func(t *testing.T) {
		e := newEnvConfig(t, func(c *Config) { c.Source = failingTaskStates{c.Source.(*store.Store)} })
		whyTask(t, e, "w1", model.TaskQueued)
		if resp := e.do(t, http.MethodGet, "/api/v1/tasks/w1/why", ownerToken, nil); resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("status = %d, want 500", resp.StatusCode)
		}
	})
}
