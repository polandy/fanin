package gate_test

import (
	"testing"
	"time"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS WD-33
// TestWD33ReadingBacklog: a head whose pending check runs all wait for a runner is a runner backlog; one started
// run is none.
func TestWD33ReadingBacklog(t *testing.T) {
	started := phaseNow.Add(-5 * time.Minute)
	queued := func(n string) forge.Check { return forge.Check{Name: n, State: forge.CheckPending, Queued: true} }
	running := func(n string) forge.Check {
		return forge.Check{Name: n, State: forge.CheckPending, UpdatedAt: started, StartedAt: started}
	}
	cases := []struct {
		name             string
		checks           []forge.Check
		queued, runCount int
		backlog          bool
	}{
		{"WD-33_all_queued_is_a_backlog", []forge.Check{{Name: chkLint, State: forge.CheckSuccess}, queued(chkTest),
			queued(chkE2E)}, 2, 0, true},
		{"WD-33_mixed_queued_and_in_progress_is_no_backlog", []forge.Check{queued(chkTest), running(chkE2E)}, 1, 1, false},
		{"WD-33_in_progress_only_is_no_backlog", []forge.Check{running(chkTest), running(chkE2E)}, 0, 2, false},
		{"WD-33_a_pending_commit_status_runs", []forge.Check{queued(chkTest),
			{Name: gate.VerifyContext, State: forge.CheckPending}}, 1, 1, false},
		{"WD-33_an_unposted_required_check_is_neither", []forge.Check{queued(chkTest),
			{Name: chkRender, State: forge.CheckPending, Expected: true}}, 1, 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pr := forge.PR{HeadSHA: headSHA, Mergeable: forge.MergeableYes, Checks: c.checks}
			r := gate.NewReading(pr, gate.Result{Verdict: gate.Pending}, base, false, false)
			if r.Queued != c.queued || r.Running != c.runCount || r.Backlog() != c.backlog {
				t.Errorf("reading queued %d, running %d, backlog %v; want %d, %d, %v", r.Queued, r.Running, r.Backlog(),
					c.queued, c.runCount, c.backlog)
			}
		})
	}
	t.Run("WD-33_an_unreadable_reading_is_no_backlog", func(t *testing.T) {
		r := model.GateReading{CI: model.GateCIRunning, Queued: 1, Unreadable: true}
		if r.Backlog() {
			t.Error("an unreadable reading is a backlog")
		}
	})
	t.Run("WD-33_queued_and_running_counts_are_part_of_the_reading", func(t *testing.T) {
		a := model.GateReading{CI: model.GateCIRunning, Queued: 2}
		b := a
		b.Queued, b.Running = 1, 1
		if a.SameAs(b) {
			t.Error("a run that started reads the same as before")
		}
		b = a
		b.QueuedSince = phaseNow
		if !a.SameAs(b) {
			t.Error("queued_since alone makes a new reading")
		}
	})
}

// see SCENARIOS WD-33
// TestWD33BacklogSentence: a backlog shows as waiting for runners since the time it began.
func TestWD33BacklogSentence(t *testing.T) {
	f := mergingFacts()
	f.Reading.CI, f.Reading.Green, f.Reading.Total = model.GateCIRunning, 1, 3
	f.Reading.Open, f.Reading.Queued = []string{chkTest, chkE2E}, 2
	f.Reading.QueuedSince = time.Date(2026, 12, 14, 8, 5, 0, 0, time.UTC)
	v := gate.ViewOf(f)
	want := "CI on abc123d waits for runners since 08:05 UTC: test and e2e queued, 1 of 3 green."
	if v.Phase != model.GatePhaseCI || v.Sentence != want {
		t.Errorf("view = %s %q, want %s %q", v.Phase, v.Sentence, model.GatePhaseCI, want)
	}
}
