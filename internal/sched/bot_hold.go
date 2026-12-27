package sched

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// TimerBotHold looks at the bot PRs of a held project again; it has no task (SCENARIOS MG-38).
const TimerBotHold = "bot_hold"

// BotHoldRecheck is how often a held project reads its bot PRs, and how soon a failed restore is tried again.
const BotHoldRecheck = 2 * time.Minute

// The log lines of the bot hold (SCENARIOS MG-38).
const (
	// BotHeldLog is logged when fanind switched the auto-merge of a bot PR off.
	BotHeldLog = "sched: auto-merge of a bot PR switched off for the hold"
	// BotRestoredLog is logged when fanind set the auto-merge of a bot PR again.
	BotRestoredLog = "sched: auto-merge of a bot PR restored"
	// BotHoldFailedLog is logged when the forge refused a read or a switch; the next pass tries again.
	BotHoldFailedLog = "sched: the bot PRs of the project are not all switched; trying again"
	// BotHoldUnsupportedLog is logged when the project's forge has no auto-merge setting fanind can restore.
	BotHoldUnsupportedLog = "sched: the forge has no auto-merge fanind can restore; bot PRs are left alone"
	// BotHoldDoneLog is logged when a pass over the bot PRs ended.
	BotHoldDoneLog = "sched: bot hold pass done"
)

// BotMerges switches the auto-merge of a project's bot PRs (SCENARIOS MG-38).
type BotMerges interface {
	// BotPRs lists the open PRs a bot opened; forge.ErrNoAutoMerges for a forge without a setting to restore.
	BotPRs(ctx context.Context, p config.Project) ([]forge.BotPR, error)
	DisableAutoMerge(ctx context.Context, p config.Project, pr int) error
	RestoreAutoMerge(ctx context.Context, p config.Project, pr int, am forge.AutoMerge) error
	// PRView reads one PR, whatever its state.
	PRView(ctx context.Context, p config.Project, pr int) (forge.PR, error)
}

// botHoldState is the loop's view of the bot passes, by project; the zero value is ready.
type botHoldState struct {
	// running marks a pass off the loop, again one that must follow it, noted a project whose failure the owner knows.
	running, again, noted map[string]bool
}

func mark(m *map[string]bool, project string) {
	if *m == nil {
		*m = map[string]bool{}
	}
	(*m)[project] = true
}

// holdBots brings the auto-merge of the project's bot PRs in line with its holds: it arms the timer and starts a
// pass off the loop while a ci or release hold stands or a setting is still owed.
func (s *Scheduler) holdBots(ctx context.Context, p config.Project) error {
	if s.bots.running[p.Name] {
		mark(&s.bots.again, p.Name) // it may have read the holds before this change and store a setting yet
	}
	needed, err := s.botsNeeded(ctx, p.Name)
	if err != nil || !needed {
		return err
	}
	armed, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the armed timers: %w", err)
	}
	found := false
	for _, t := range armed {
		found = found || t.Project == p.Name && t.Kind == TimerBotHold
	}
	if !found {
		err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, Kind: TimerBotHold,
				DueAt: s.d.Clock.Now().Add(BotHoldRecheck)})
			return err
		})
		if err != nil {
			return fmt.Errorf("sched: arm the bot hold timer of %s: %w", p.Name, err)
		}
	}
	s.startBotPass(ctx, p)
	return nil
}

// fireBotHold runs another pass, or disarms the timer once no hold stands, no setting is owed and no pass runs.
func (s *Scheduler) fireBotHold(ctx context.Context, p config.Project, t store.Timer) error {
	needed, err := s.botsNeeded(ctx, p.Name)
	if err != nil {
		return err
	}
	if !needed && !s.bots.running[p.Name] {
		return s.rearm(ctx, t, time.Time{}, nil)
	}
	if err := s.rearm(ctx, t, s.d.Clock.Now().Add(BotHoldRecheck), nil); err != nil {
		return err
	}
	s.startBotPass(ctx, p)
	return nil
}

func (s *Scheduler) botsNeeded(ctx context.Context, project string) (bool, error) {
	if s.d.Bots == nil {
		return false, nil
	}
	holds, err := s.d.Store.Holds(ctx, project)
	if err != nil {
		return false, fmt.Errorf("sched: read the holds of %s: %w", project, err)
	}
	for _, h := range holds {
		if holdsBots(h) {
			return true, nil
		}
	}
	owed, err := s.d.Store.BotHolds(ctx, project)
	if err != nil {
		return false, fmt.Errorf("sched: %w", err)
	}
	return len(owed) > 0, nil
}

// holdsBots reports whether h is of a kind that stops the auto-merge of bot PRs.
func holdsBots(h model.Hold) bool { return h.Kind == model.HoldCI || h.Kind == model.HoldRelease }

// startBotPass runs one pass off the loop; a call while one runs makes another follow it.
func (s *Scheduler) startBotPass(ctx context.Context, p config.Project) {
	if s.bots.running[p.Name] {
		mark(&s.bots.again, p.Name)
		return
	}
	mark(&s.bots.running, p.Name)
	log := s.logFor(p.Name, "", "")
	s.goCounted(ctx, log, func(ctx context.Context) {
		forgeErr, err := s.botPass(ctx, p)
		s.post(ctx, func(ctx context.Context) {
			delete(s.bots.running, p.Name)
			switch {
			case err != nil:
				s.failWith(ctx, log, fmt.Errorf("sched: bot hold of %s: %w", p.Name, err))
			case errors.Is(forgeErr, forge.ErrNoAutoMerges):
				log.InfoContext(ctx, BotHoldUnsupportedLog, "err", forgeErr)
			case forgeErr != nil:
				s.botsFailed(ctx, p, forgeErr)
			default:
				delete(s.bots.noted, p.Name)
			}
			log.DebugContext(ctx, BotHoldDoneLog)
			if s.bots.again[p.Name] {
				delete(s.bots.again, p.Name)
				s.startBotPass(ctx, p)
			}
		})
	})
}

// botsFailed logs a pass the forge refused and tells the owner once until a pass succeeds; a network failure or a
// rate limit is only logged.
func (s *Scheduler) botsFailed(ctx context.Context, p config.Project, err error) {
	log := s.logFor(p.Name, "", "")
	log.WarnContext(ctx, BotHoldFailedLog, "err", err)
	if s.bots.noted[p.Name] || forge.Transient(err) || errors.Is(err, forge.ErrRateLimited) {
		return
	}
	mark(&s.bots.noted, p.Name)
	note := notify.Note{Project: p.Name, Text: fmt.Sprintf("the automatic merge of bot pull requests of %s "+
		"does not follow its merge stops: %v; fanind tries again every %s, or set it by hand on the pull request",
		p.Name, err, BotHoldRecheck)}
	s.goCounted(ctx, log, func(ctx context.Context) { s.note(ctx, log, model.Run{}, note) })
}

// botPass switches auto-merge off on each bot PR a hold stops and restores each owed setting no hold stops. The
// setting is stored before it is switched off, so a crash in between loses none. forgeErr joins what the forge
// refused; err is a store failure.
func (s *Scheduler) botPass(ctx context.Context, p config.Project) (forgeErr, err error) {
	prs, err := s.d.Bots.BotPRs(ctx, p)
	if err != nil {
		return fmt.Errorf("read the bot PRs: %w", err), nil
	}
	open := map[int]forge.BotPR{}
	for _, pr := range prs {
		open[pr.Number] = pr
		if pr.Auto == nil {
			continue
		}
		stopped, err := s.botStopped(ctx, p, pr.Number, pr.BaseBranch)
		if err != nil {
			return forgeErr, err
		}
		if !stopped {
			continue
		}
		refused, err := s.holdBot(ctx, p, pr)
		if err != nil {
			return forgeErr, err
		}
		forgeErr = errors.Join(forgeErr, refused)
	}
	owed, err := s.d.Store.BotHolds(ctx, p.Name)
	if err != nil {
		return forgeErr, err
	}
	for _, h := range owed {
		pr, listed := open[h.PR]
		base := p.Base
		if listed {
			base = pr.BaseBranch
		}
		stopped, err := s.botStopped(ctx, p, h.PR, base)
		if err != nil {
			return forgeErr, err
		}
		if stopped {
			continue
		}
		refused, err := s.restoreBot(ctx, p, h, listed, pr.Auto != nil)
		if err != nil {
			return forgeErr, err
		}
		forgeErr = errors.Join(forgeErr, refused)
	}
	return forgeErr, nil
}

// botStopped reports whether a ci or release hold that stands now stops PR pr into base; a hold spares the PR it
// waits for, as Hold.StopsMerge does.
func (s *Scheduler) botStopped(ctx context.Context, p config.Project, pr int, base string) (bool, error) {
	if base != p.Base {
		return false, nil
	}
	holds, err := s.d.Store.Holds(ctx, p.Name)
	if err != nil {
		return false, err
	}
	for _, h := range holds {
		if !holdsBots(h) {
			continue
		}
		own := h.PR
		if h.Kind == model.HoldCI {
			fix, err := s.d.Store.Task(ctx, h.FixTask)
			if err != nil {
				return false, fmt.Errorf("read the fix task %s: %w", h.FixTask, err)
			}
			if own, err = s.taskPR(ctx, fix); err != nil {
				return false, err
			}
		}
		if own != pr {
			return true, nil
		}
	}
	return false, nil
}

// holdBot stores the setting of pr and switches it off.
func (s *Scheduler) holdBot(ctx context.Context, p config.Project, pr forge.BotPR) (refused, err error) {
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.SaveBotHold(ctx, store.BotHold{Project: p.Name, PR: pr.Number, Method: string(pr.Auto.Method),
			Subject: pr.Auto.Subject, Body: pr.Auto.Body})
	})
	if err != nil {
		return nil, err
	}
	if err := s.d.Bots.DisableAutoMerge(ctx, p, pr.Number); err != nil {
		return fmt.Errorf("switch off the auto-merge of #%d: %w", pr.Number, err), nil
	}
	s.logFor(p.Name, "", "").InfoContext(ctx, BotHeldLog, "pr", pr.Number)
	return nil, nil
}

// restoreBot sets the stored setting h again and drops it; a PR that is no longer open, or whose auto-merge is on
// already, only drops it. An unlisted PR is read first, so a short list never loses a setting.
func (s *Scheduler) restoreBot(ctx context.Context, p config.Project, h store.BotHold, listed, on bool) (refused,
	err error) {
	restore := !on
	if !listed {
		pr, err := s.d.Bots.PRView(ctx, p, h.PR)
		if err != nil {
			return fmt.Errorf("read bot PR #%d: %w", h.PR, err), nil
		}
		restore = pr.State == forge.StateOpen
	}
	if restore {
		am := forge.AutoMerge{Method: forge.MergeMethod(h.Method), Subject: h.Subject, Body: h.Body}
		if err := s.d.Bots.RestoreAutoMerge(ctx, p, h.PR, am); err != nil {
			return fmt.Errorf("restore the auto-merge of #%d: %w", h.PR, err), nil
		}
		s.logFor(p.Name, "", "").InfoContext(ctx, BotRestoredLog, "pr", h.PR)
	}
	return nil, s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.DropBotHold(ctx, p.Name, h.PR)
	})
}
