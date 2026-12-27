package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	botPR    = 71
	botOther = 72
	botFixPR = 73

	botHoldReason = "main red"
)

var errBots = errors.New("forge refused")

// fakeBots is a forge with bot PRs whose auto-merge fanind switches.
type fakeBots struct {
	mu     sync.Mutex
	prs    map[int]forge.BotPR
	merged []string
	calls  []string
	// listErr, offErr, onErr and viewErr fail the four calls.
	listErr, offErr, onErr, viewErr error
	// listed, when set, runs in each BotPRs before it answers.
	listed func()
	// hide leaves the PRs out of the list, as a short answer does.
	hide bool
	// lists counts the BotPRs calls, one per pass.
	lists atomic.Int32
}

func auto(method forge.MergeMethod) *forge.AutoMerge {
	subject, body := "build: bump x", ""
	return &forge.AutoMerge{Method: method, Subject: &subject, Body: &body}
}

func newFakeBots(prs ...forge.BotPR) *fakeBots {
	f := &fakeBots{prs: map[int]forge.BotPR{}}
	for _, pr := range prs {
		f.prs[pr.Number] = pr
	}
	return f
}

func (f *fakeBots) BotPRs(context.Context, config.Project) ([]forge.BotPR, error) {
	offLoop("Bots.BotPRs")
	f.lists.Add(1)
	if f.listed != nil {
		f.listed()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []forge.BotPR
	for _, pr := range f.prs {
		if !f.hide {
			out = append(out, pr)
		}
	}
	slices.SortFunc(out, func(a, b forge.BotPR) int { return a.Number - b.Number })
	return out, nil
}

func (f *fakeBots) DisableAutoMerge(_ context.Context, _ config.Project, n int) error {
	offLoop("Bots.DisableAutoMerge")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf("off %d", n))
	if f.offErr != nil {
		return f.offErr
	}
	pr := f.prs[n]
	pr.Auto = nil
	f.prs[n] = pr
	return nil
}

func (f *fakeBots) RestoreAutoMerge(_ context.Context, _ config.Project, n int, am forge.AutoMerge) error {
	offLoop("Bots.RestoreAutoMerge")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf("on %d", n))
	if f.onErr != nil {
		return f.onErr
	}
	pr := f.prs[n]
	pr.Auto = &am
	f.prs[n] = pr
	return nil
}

func (f *fakeBots) PRView(_ context.Context, _ config.Project, n int) (forge.PR, error) {
	offLoop("Bots.PRView")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.viewErr != nil {
		return forge.PR{}, f.viewErr
	}
	if _, ok := f.prs[n]; ok {
		return forge.PR{Number: n, State: forge.StateOpen}, nil
	}
	return forge.PR{Number: n, State: forge.StateMerged}, nil
}

// checksGreen has the forge merge every PR whose auto-merge is on, as it does once the required checks pass.
func (f *fakeBots) checksGreen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for n, pr := range f.prs {
		if pr.Auto != nil {
			f.merged = append(f.merged, fmt.Sprintf("%d %s", n, pr.Auto.Method))
			delete(f.prs, n)
		}
	}
	slices.Sort(f.merged)
	return slices.Clone(f.merged)
}

func (f *fakeBots) edit(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

// auto returns the auto-merge setting of PR n.
func (f *fakeBots) auto(n int) *forge.AutoMerge {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.prs[n].Auto
}

func (f *fakeBots) made() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// botRig is a started merge rig on forge f with fix task f1, whose PR is botFixPR.
func botRig(t *testing.T, f *fakeBots) *mergeRig {
	t.Helper()
	r := newMergeRig(t, mergeConfig())
	r.bots = f
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		fix := ownerTask("f1")
		fix.Project, fix.Shape, fix.PR = projAlpha, model.ShapePR, botFixPR
		return tx.CreateTask(ctx, fix)
	})
	r.start()
	return r
}

// botRigInPass is a botRig with a ci hold whose first pass waits in BotPRs until release is called.
func botRigInPass(t *testing.T, f *fakeBots) (r *mergeRig, hold string, release func()) {
	t.Helper()
	in, out := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.listed = func() { once.Do(func() { close(in); <-out }) }
	r = botRig(t, f)
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		var err error
		hold, err = tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: botHoldReason, FixTask: "f1"})
		return err
	})
	r.await(in)
	release = sync.OnceFunc(func() { close(out) })
	t.Cleanup(release)
	return r, hold, release
}

func bot(n int, am *forge.AutoMerge) forge.BotPR {
	return forge.BotPR{Number: n, BaseBranch: baseMain, Auto: am}
}

// holdCI opens a ci hold on f1 and waits until the bot pass ended.
func (r *mergeRig) holdCI() string {
	r.t.Helper()
	var id string
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		var err error
		id, err = tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: botHoldReason, FixTask: "f1"})
		return err
	})
	r.settled()
	return id
}

func (r *mergeRig) lift(id string) {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.LiftHold(ctx, id) })
	r.settled()
}

// settled waits until the loop read every event and no pass is left.
func (r *mergeRig) settled() {
	r.t.Helper()
	r.quiet()
	r.noBackground()
}

func (r *mergeRig) recheckBots() {
	r.t.Helper()
	r.clk.Advance(BotHoldRecheck)
	r.settled()
}

func (r *mergeRig) owed() []int {
	r.t.Helper()
	hs, err := r.st.BotHolds(r.t.Context(), projAlpha)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []int
	for _, h := range hs {
		out = append(out, h.PR)
	}
	return out
}

func (r *mergeRig) botNotes() int {
	n := 0
	for _, note := range r.nt.sent() {
		if strings.Contains(note.Text, "automatic merge of bot pull requests") {
			n++
		}
	}
	return n
}

func wantCalls(t *testing.T, f *fakeBots, want ...string) {
	t.Helper()
	if diff := cmp.Diff(want, f.made()); diff != "" {
		t.Errorf("forge calls (-want +got):\n%s", diff)
	}
}

// see SCENARIOS MG-38
func TestBotHold(t *testing.T) {
	parallel(t)
	t.Run("MG-38_a_bot_PR_does_not_merge_during_a_ci_hold_and_merges_after_the_lift", func(t *testing.T) {
		f := newFakeBots(bot(botPR, auto(forge.MethodRebase)), bot(botOther, nil))
		r := botRig(t, f)
		id := r.holdCI()
		wantCalls(t, f, "off 71")
		if got := f.checksGreen(); len(got) != 0 {
			t.Fatalf("merged during the hold = %v, want none", got)
		}
		r.lift(id)
		wantCalls(t, f, "off 71", "on 71")
		if diff := cmp.Diff(auto(forge.MethodRebase), f.auto(botPR)); diff != "" {
			t.Errorf("restored setting (-want +got):\n%s", diff)
		}
		if got := f.checksGreen(); !slices.Equal(got, []string{"71 REBASE"}) {
			t.Errorf("merged after the lift = %v, want 71 by rebase", got)
		}
		if got := r.owed(); len(got) != 0 {
			t.Errorf("owed settings = %v, want none", got)
		}
		r.recheckBots()
		if r.armedKind(TimerBotHold) {
			t.Error("the bot hold timer is still armed after the restore")
		}
	})
	t.Run("MG-38_a_release_hold_spares_its_own_PR_and_holds_the_others", func(t *testing.T) {
		f := newFakeBots(bot(releasePR, auto(forge.MethodSquash)), bot(botPR, auto(forge.MethodSquash)))
		r := botRig(t, f)
		id, err := r.owner().AddReleaseHold(t.Context(), projAlpha, releasePR, "")
		if err != nil {
			t.Fatal(err)
		}
		r.settled()
		wantCalls(t, f, "off 71")
		r.lift(id)
		wantCalls(t, f, "off 71", "on 71")
	})
	t.Run("MG-38_a_ci_hold_spares_the_PR_of_its_fix_task_and_a_PR_into_another_branch", func(t *testing.T) {
		f := newFakeBots(bot(botFixPR, auto(forge.MethodSquash)),
			forge.BotPR{Number: botOther, BaseBranch: "next", Auto: auto(forge.MethodSquash)}, bot(botPR, auto(forge.MethodSquash)))
		r := botRig(t, f)
		r.holdCI()
		wantCalls(t, f, "off 71")
	})
	t.Run("MG-38_the_setting_comes_back_only_with_the_last_of_two_holds", func(t *testing.T) {
		f := newFakeBots(bot(botPR, auto(forge.MethodSquash)))
		r := botRig(t, f)
		ci := r.holdCI()
		release, err := r.owner().AddReleaseHold(t.Context(), projAlpha, releasePR, "")
		if err != nil {
			t.Fatal(err)
		}
		r.settled()
		r.lift(ci)
		wantCalls(t, f, "off 71")
		r.lift(release)
		wantCalls(t, f, "off 71", "on 71")
	})
	t.Run("MG-38_a_merge_hold_leaves_bot_PRs_alone", func(t *testing.T) {
		f := newFakeBots(bot(botPR, auto(forge.MethodSquash)))
		r := botRig(t, f)
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldMerge, Reason: botHoldReason})
			return err
		})
		r.settled()
		wantCalls(t, f)
	})
	t.Run("MG-38_a_PR_opened_or_switched_on_again_during_the_hold_is_held_on_the_recheck", func(t *testing.T) {
		f := newFakeBots(bot(botPR, auto(forge.MethodSquash)))
		r := botRig(t, f)
		id := r.holdCI()
		f.edit(func() {
			f.prs[botPR] = bot(botPR, auto(forge.MethodMerge))
			f.prs[botOther] = bot(botOther, auto(forge.MethodSquash))
		})
		r.recheckBots()
		wantCalls(t, f, "off 71", "off 71", "off 72")
		r.lift(id)
		if got := f.auto(botPR); got == nil || got.Method != forge.MethodMerge {
			t.Errorf("restored setting of 71 = %+v, want the newest one, by merge", got)
		}
	})
	t.Run("MG-38_a_restart_during_the_hold_still_restores_after_the_lift", func(t *testing.T) {
		f := newFakeBots(bot(botPR, auto(forge.MethodRebase)))
		r := botRig(t, f)
		id := r.holdCI()
		r.stop()
		r.reopen()
		r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.LiftHold(ctx, id) })
		r.start()
		r.settled()
		wantCalls(t, f, "off 71", "on 71")
		if diff := cmp.Diff(auto(forge.MethodRebase), f.auto(botPR)); diff != "" {
			t.Errorf("restored setting (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-38_a_lift_while_a_pass_runs_is_followed_by_another_pass", func(t *testing.T) {
		f := newFakeBots(bot(botPR, auto(forge.MethodSquash)))
		r, id, release := botRigInPass(t, f)
		// An owed setting keeps the second pass needed after the lift.
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SaveBotHold(ctx, store.BotHold{Project: projAlpha, PR: botOther, Method: "SQUASH"}); err != nil {
				return err
			}
			return tx.LiftHold(ctx, id)
		})
		f.edit(func() { f.prs[botOther] = bot(botOther, nil) })
		r.quiet()
		release()
		r.settled()
		wantCalls(t, f, "on 72")
		if n := len(r.owed()); n != 0 {
			t.Errorf("owed settings = %d, want none", n)
		}
	})
	t.Run("MG-38_a_lift_while_a_pass_runs_is_followed_by_another_pass_with_no_setting_owed_yet", func(t *testing.T) {
		f := newFakeBots(bot(botPR, auto(forge.MethodSquash)))
		r, id, release := botRigInPass(t, f)
		r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.LiftHold(ctx, id) })
		r.quiet()
		release()
		r.settled()
		if got := f.lists.Load(); got != 2 {
			t.Errorf("passes = %d, want 2: the running one and one after the lift", got)
		}
		wantCalls(t, f)
	})
	t.Run("MG-38_the_timer_stays_armed_while_a_pass_runs_and_disarms_after_it", func(t *testing.T) {
		f := newFakeBots(bot(botPR, auto(forge.MethodSquash)))
		r, id, release := botRigInPass(t, f)
		r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.LiftHold(ctx, id) })
		r.quiet()
		before := r.timers("")[TimerBotHold]
		r.clk.Advance(BotHoldRecheck)
		r.untilOff(func() bool { return !r.timers("")[TimerBotHold].Equal(before) })
		if !r.armedKind(TimerBotHold) {
			t.Error("the timer is disarmed while a pass that may still store a setting runs")
		}
		release()
		r.settled()
		r.recheckBots()
		if r.armedKind(TimerBotHold) {
			t.Error("the timer is still armed with no hold and no setting owed")
		}
	})
}

// see SCENARIOS MG-38
func TestBotHoldFailures(t *testing.T) {
	parallel(t)
	t.Run("MG-38_a_refused_restore_is_owed_tried_again_and_told_to_the_owner_once", func(t *testing.T) {
		f := newFakeBots(bot(botPR, auto(forge.MethodSquash)))
		r := botRig(t, f)
		id := r.holdCI()
		f.edit(func() { f.onErr = errBots })
		r.lift(id)
		r.recheckBots()
		if got := r.owed(); !slices.Equal(got, []int{botPR}) {
			t.Fatalf("owed settings = %v, want 71", got)
		}
		if n := r.botNotes(); n != 1 {
			t.Errorf("owner notes = %d, want 1", n)
		}
		f.edit(func() { f.onErr = nil })
		r.recheckBots()
		wantCalls(t, f, "off 71", "on 71", "on 71", "on 71")
		if got := r.owed(); len(got) != 0 {
			t.Errorf("owed settings = %v, want none", got)
		}
	})
	t.Run("UT-19_the_bot_note_says_pull_requests_and_merge_stops", func(t *testing.T) {
		f := newFakeBots(bot(botPR, auto(forge.MethodSquash)))
		f.offErr = errBots
		r := botRig(t, f)
		r.holdCI()
		r.until(func() bool { return r.botNotes() == 1 })
		r.wantNote("the automatic merge of bot pull requests of alpha does not follow its merge stops: ",
			"; fanind tries again every "+BotHoldRecheck.String()+", or set it by hand on the pull request")
	})
	t.Run("MG-38_a_refused_switch_off_is_tried_again_and_never_restores_what_stayed_on", func(t *testing.T) {
		f := newFakeBots(bot(botPR, auto(forge.MethodSquash)))
		f.offErr = errBots
		r := botRig(t, f)
		id := r.holdCI()
		r.recheckBots()
		r.lift(id)
		wantCalls(t, f, "off 71", "off 71")
		if got := r.owed(); len(got) != 0 {
			t.Errorf("owed settings = %v, want none: the auto-merge never went off", got)
		}
	})
	t.Run("MG-38_a_network_failure_is_retried_without_a_note", func(t *testing.T) {
		f := newFakeBots(bot(botPR, auto(forge.MethodSquash)))
		f.listErr = fmt.Errorf("list: %w", forge.ErrNetwork)
		r := botRig(t, f)
		r.holdCI()
		r.until(r.loggedN(BotHoldFailedLog, 1))
		if n := r.botNotes(); n != 0 {
			t.Errorf("owner notes = %d, want none", n)
		}
		f.edit(func() { f.listErr = nil })
		r.recheckBots()
		wantCalls(t, f, "off 71")
	})
	t.Run("MG-38_a_forge_without_auto_merge_settings_is_left_alone", func(t *testing.T) {
		f := newFakeBots()
		f.listErr = forge.ErrNoAutoMerges
		r := botRig(t, f)
		r.holdCI()
		r.until(r.loggedN(BotHoldUnsupportedLog, 1))
		if n := r.botNotes(); n != 0 {
			t.Errorf("owner notes = %d, want none", n)
		}
	})
	t.Run("MG-38_a_PR_missing_from_the_list_is_read_before_its_setting_is_dropped", func(t *testing.T) {
		f := newFakeBots(bot(botPR, auto(forge.MethodSquash)), bot(botOther, auto(forge.MethodSquash)))
		r := botRig(t, f)
		id := r.holdCI()
		f.edit(func() {
			delete(f.prs, botOther) // merged by hand
			f.hide, f.viewErr = true, errBots
		})
		r.lift(id)
		if got := r.owed(); !slices.Equal(got, []int{botPR, botOther}) {
			t.Fatalf("owed settings with an unreadable PR = %v, want both", got)
		}
		f.edit(func() { f.viewErr = nil })
		r.recheckBots()
		wantCalls(t, f, "off 71", "off 72", "on 71")
		if got := r.owed(); len(got) != 0 {
			t.Errorf("owed settings = %v, want none", got)
		}
	})
	t.Run("MG-38_an_unreadable_store_is_an_error_and_switches_nothing", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		f := newFakeBots(bot(botPR, auto(forge.MethodSquash)))
		s := wired(&Scheduler{d: Deps{Store: closedStore(t, h.clk), Clock: h.clk, Bots: f}})
		p := h.cfg.Projects[0]
		refusedPass, passErr := s.botPass(t.Context(), p)
		refusedOff, holdErr := s.holdBot(t.Context(), p, f.prs[botPR])
		refusedOn, restoreErr := s.restoreBot(t.Context(), p, store.BotHold{PR: botPR}, true, true)
		if err := errors.Join(refusedPass, refusedOff, refusedOn); err != nil {
			t.Errorf("forge errors = %v, want none: the store failed", err)
		}
		for name, err := range map[string]error{"holdBots": s.holdBots(t.Context(), p),
			"fireBotHold": s.fireBotHold(t.Context(), p, store.Timer{}), "botPass": passErr, "holdBot": holdErr,
			"restoreBot": restoreErr} {
			if err == nil {
				t.Errorf("%s on a closed store = nil, want an error", name)
			}
		}
		wantCalls(t, f)
	})
	t.Run("MG-38_a_failed_store_write_in_a_pass_is_reported_and_switches_nothing", func(t *testing.T) {
		f := newFakeBots(bot(botPR, &forge.AutoMerge{})) // no method: the store refuses it
		r := botRig(t, f)
		r.unchecked.Store(true)
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: botHoldReason, FixTask: "f1"})
			return err
		})
		r.until(func() bool { return strings.Contains(r.logs.String(), "bot hold of "+projAlpha) })
		wantCalls(t, f)
	})
}
