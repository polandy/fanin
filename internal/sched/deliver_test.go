package sched

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	pushProj   = "alpha"
	pushRunBr  = "feat/875-push"
	pushToken  = "run-secret"
	pushPRURL  = "https://github.com/acme/alpha/pull/12"
	pushBaseBr = "develop"
	pushSHA    = "c0ffee"
	pushWhy    = "why"
	pushOther  = "feat/other"
)

// fakePushRuns answers every token check with a run on branch, or err.
type fakePushRuns struct {
	branch string
	err    error
}

func (f fakePushRuns) Current(context.Context, model.RunID, string) (model.Run, model.Task, error) {
	return model.Run{ID: "r1", TaskID: "t1", Branch: f.branch}, model.Task{ID: "t1", Project: pushProj}, f.err
}

// fakeDeliverer records each delivery and answers res or err.
type fakeDeliverer struct {
	res faninmcp.PushAnswer
	err error
	got []PushRequest
}

func (f *fakeDeliverer) Deliver(_ context.Context, req PushRequest) (faninmcp.PushAnswer, error) {
	f.got = append(f.got, req)
	return f.res, f.err
}

func newPusher(t *testing.T, runs PushRuns, d Deliverer) *Pusher {
	t.Helper()
	p, err := NewPusher(PusherDeps{Runs: runs, Config: config.Config{Projects: []config.Project{
		{Name: pushProj, Base: pushBaseBr}}}, Deliverer: d})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func okDeliverer() *fakeDeliverer {
	return &fakeDeliverer{res: faninmcp.PushAnswer{Pushed: pushSHA, PR: 12, URL: pushPRURL, Opened: true}}
}

func TestRH37PushHandsTheRunBranchToTheDeliverer(t *testing.T) {
	d := okDeliverer()
	got, err := newPusher(t, fakePushRuns{branch: pushRunBr}, d).Push(t.Context(), "r1", pushToken,
		faninmcp.Push{Branch: pushRunBr, Title: "feat: x", Body: pushWhy})
	if err != nil {
		t.Fatalf("RH-37: Push = %v", err)
	}
	if d := cmp.Diff(okDeliverer().res, got); d != "" {
		t.Errorf("RH-37: answer (-want +got):\n%s", d)
	}
	want := []PushRequest{{Project: config.Project{Name: pushProj, Base: pushBaseBr},
		Task: model.Task{ID: "t1", Project: pushProj}, Run: model.Run{ID: "r1", TaskID: "t1", Branch: pushRunBr},
		Branch: pushRunBr, Title: "feat: x", Body: pushWhy}}
	if diff := cmp.Diff(want, d.got); diff != "" {
		t.Errorf("RH-37: delivery (-want +got):\n%s", diff)
	}
}

func TestRH35PushChecksTheRunTokenFirst(t *testing.T) {
	for name, runErr := range map[string]error{
		"wrong_token": report.ErrToken,
		"stale_run":   report.ErrStaleRun,
	} {
		t.Run(name, func(t *testing.T) {
			d := okDeliverer()
			_, err := newPusher(t, fakePushRuns{branch: pushRunBr, err: runErr}, d).Push(t.Context(), "r1", "bad",
				faninmcp.Push{Branch: pushRunBr})
			if !errors.Is(err, runErr) {
				t.Errorf("RH-35: Push = %v, want %v", err, runErr)
			}
			if len(d.got) != 0 {
				t.Errorf("RH-35: Deliverer called %d times, want none", len(d.got))
			}
		})
	}
}

func TestRH36PushRefusesEveryBranchButTheRunsOwn(t *testing.T) {
	cases := []struct {
		name, runBranch, branch string
		want                    []string
	}{
		{"other_branch", pushRunBr, pushOther, []string{pushOther, pushRunBr, "name your own branch"}},
		{"forced_refspec", pushRunBr, "+" + pushRunBr, []string{"+" + pushRunBr, pushRunBr}},
		{"refspec_to_main", pushRunBr, pushRunBr + ":main", []string{pushRunBr + ":main"}},
		{"full_ref", pushRunBr, "refs/heads/" + pushRunBr, []string{"refs/heads/" + pushRunBr}},
		{"empty", pushRunBr, "", []string{`""`, pushRunBr}},
		{"run_on_the_base", pushBaseBr, pushBaseBr, []string{pushBaseBr, "project's base", "a branch of its own"}},
		{"run_on_main", baseMain, baseMain, []string{`"main"`, "protected"}},
		{"run_on_master", "master", "master", []string{`"master"`, "protected"}},
		{"run_without_branch", "", "", []string{"no branch"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := okDeliverer()
			_, err := newPusher(t, fakePushRuns{branch: tc.runBranch}, d).Push(t.Context(), "r1", pushToken,
				faninmcp.Push{Branch: tc.branch})
			if !errors.Is(err, faninmcp.ErrPushRefused) {
				t.Fatalf("RH-36: Push(%q) = %v, want faninmcp.ErrPushRefused", tc.branch, err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("RH-36: message %q does not name %q", err, w)
				}
			}
			if len(d.got) != 0 {
				t.Errorf("RH-36: Deliverer called %d times, want none", len(d.got))
			}
		})
	}
	t.Run("unknown_project", func(t *testing.T) {
		d := okDeliverer()
		p, err := NewPusher(PusherDeps{Runs: fakePushRuns{branch: pushRunBr}, Config: config.Config{}, Deliverer: d})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Push(t.Context(), "r1", pushToken, faninmcp.Push{Branch: pushRunBr}); !errors.Is(err, faninmcp.ErrPushRefused) || len(d.got) != 0 {
			t.Errorf("RH-36: Push of an unconfigured project = %v (%d deliveries), want faninmcp.ErrPushRefused and none", err, len(d.got))
		}
	})
}

func TestRH37DelivererErrorIsNeverSuccess(t *testing.T) {
	cause := errors.New("non-fast-forward")
	cases := []struct {
		name string
		d    Deliverer
	}{
		{"deliverer_error", &fakeDeliverer{res: okDeliverer().res, err: cause}},
		{"answer_without_pr", &fakeDeliverer{res: faninmcp.PushAnswer{Pushed: pushSHA, URL: pushPRURL}}},
		{"answer_without_url", &fakeDeliverer{res: faninmcp.PushAnswer{Pushed: pushSHA, PR: 12}}},
		{"no_deliverer", NoDeliverer{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := newPusher(t, fakePushRuns{branch: pushRunBr}, tc.d).Push(t.Context(), "r1", pushToken,
				faninmcp.Push{Branch: pushRunBr})
			if !errors.Is(err, faninmcp.ErrPushNotDelivered) || got != (faninmcp.PushAnswer{}) {
				t.Errorf("RH-37: Push = %+v, %v; want faninmcp.ErrPushNotDelivered and no answer", got, err)
			}
			if err != nil && !strings.Contains(err.Error(), pushRunBr) {
				t.Errorf("RH-37: message %q does not name the branch", err)
			}
		})
	}
	t.Run("cause_stays_in_the_chain", func(t *testing.T) {
		_, err := newPusher(t, fakePushRuns{branch: pushRunBr}, &fakeDeliverer{err: cause}).Push(t.Context(), "r1",
			pushToken, faninmcp.Push{Branch: pushRunBr})
		if !errors.Is(err, cause) {
			t.Errorf("RH-37: Push = %v, want the Deliverer's cause in the chain", err)
		}
	})
}

func TestNewPusherNeedsEveryDep(t *testing.T) {
	cfg := config.Config{}
	for name, d := range map[string]PusherDeps{
		"no_runs":      {Config: cfg, Deliverer: NoDeliverer{}},
		"no_config":    {Runs: fakePushRuns{}, Deliverer: NoDeliverer{}},
		"no_deliverer": {Runs: fakePushRuns{}, Config: cfg},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := NewPusher(d); !errors.Is(err, ErrPusherDeps) {
				t.Errorf("NewPusher = %v, want ErrPusherDeps", err)
			}
		})
	}
}

func TestRH21PushToolNameIsTheMCPTool(t *testing.T) {
	if PushToolName != faninmcp.ToolPush || !strings.Contains(RemotePromptNote, "branch") {
		t.Errorf("RH-21: PushToolName %q, note %q; want %q with the branch argument", PushToolName, RemotePromptNote,
			faninmcp.ToolPush)
	}
}

// fakePushStacks answers one relation or err.
type fakePushStacks struct {
	st  model.RunStack
	err error
}

func (f fakePushStacks) RunStack(context.Context, model.RunID) (model.RunStack, bool, error) {
	return f.st, f.st.On != "", f.err
}

// see SCENARIOS CH-84
func TestPushOfAStackedRun(t *testing.T) {
	landed := model.RunStack{On: "t0", PR: 9, Ended: model.StackLanded}
	for name, c := range map[string]struct {
		stacks  fakePushStacks
		refused bool
		pushes  int
	}{
		"CH-84_a_stacked_run_is_refused":        {fakePushStacks{st: model.RunStack{On: "t0", PR: 9}}, true, 0},
		"CH-84_a_landed_run_is_pushed":          {fakePushStacks{st: landed}, false, 1},
		"CH-84_an_unreadable_stack_pushes_none": {fakePushStacks{err: errStackGit}, false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			d := okDeliverer()
			p := newPusher(t, fakePushRuns{branch: pushRunBr}, d)
			p.d.Stacks = c.stacks
			_, err := p.Push(t.Context(), "r1", pushToken, faninmcp.Push{Branch: pushRunBr})
			if errors.Is(err, faninmcp.ErrPushRefused) != c.refused || (c.stacks.err != nil && !errors.Is(err, errStackGit)) {
				t.Errorf("Push = %v, want refused %v", err, c.refused)
			}
			if len(d.got) != c.pushes {
				t.Errorf("deliveries = %d, want %d", len(d.got), c.pushes)
			}
		})
	}
}
