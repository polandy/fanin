package sched

import (
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

const rerunWait = 5 * time.Minute

// rerunRig is a PR rig whose build check ran before the first red verdict, then went through one fix round.
func rerunRig(t *testing.T) (*mergeRig, model.Run) {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Gate = config.Gate{GitHub: config.GitHubGate{WatchTimeout: config.Duration(30 * time.Minute),
		MaxWaits: 1, RequiredWait: config.Duration(rerunWait)}}
	pr := buildRedPR("h1")
	pr.Checks[0].UpdatedAt = epoch.Add(-time.Hour)
	r := prRig(t, cfg, pr)
	r.start()
	run := r.startPR("a1", "")
	r.redRound(run, 1)
	return r, run
}

// see SCENARIOS GH-91
func TestRerunAfterFixRound(t *testing.T) {
	parallel(t)
	t.Run("GH-91_the_old_red_run_of_an_edited_description_is_awaited_without_a_question", func(t *testing.T) {
		r, run := rerunRig(t)
		r.report(run, donePR)
		r.until(func() bool { _, ok := r.timers("a1")[gate.TimerWait]; return ok })
		if got := r.questionsOf("a1"); got != 0 {
			t.Errorf("open questions = %d, want none while the re-run is awaited", got)
		}
	})

	t.Run("GH-91_a_newer_green_run_of_the_same_head_merges", func(t *testing.T) {
		r, run := rerunRig(t)
		r.report(run, donePR)
		r.until(func() bool { _, ok := r.timers("a1")[gate.TimerWait]; return ok })
		green := headed(greenPR(), "h1")
		green.Checks[0].Name, green.Checks[0].UpdatedAt = checkBuild, epoch.Add(time.Hour)
		r.f.answer(green)
		r.advance(gate.WatchInterval)
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("GH-91_no_newer_run_before_the_deadline_nudges_again_as_before", func(t *testing.T) {
		r, run := rerunRig(t)
		r.report(run, donePR)
		r.until(func() bool { _, ok := r.timers("a1")[gate.TimerWait]; return ok })
		r.advance(rerunWait)
		r.nudgedWith(run, 2)
	})
}
