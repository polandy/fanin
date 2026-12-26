package sched

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/reserve"
	"github.com/polandy/fanin/internal/store"
)

const (
	// ReserveGapNudges is how often a task whose branch has a gap is sent to merge its base before the pause (CH-116).
	ReserveGapNudges = 1
	// ReserveGapDetail leads the paused detail of a task whose branch kept the gap below its number (CH-116).
	ReserveGapDetail = "reserve gap: the branch still lacks the number below its own: "
	// ReserveGapUnreadLog is the warning of a gap read that failed.
	ReserveGapUnreadLog = "sched: reserve gap unread; the red is judged without it"
)

// reserveGap is a number of a gapless series whose predecessor the task's branch may lack.
type reserveGap struct {
	series clash.Series
	below  int
}

// gapsBelow lists, for each gapless series the task holds a number in, the number right below its lowest one.
func (s *Scheduler) gapsBelow(ctx context.Context, p config.Project, id model.TaskID) ([]reserveGap, error) {
	series, err := clashSeries(p)
	if err != nil {
		return nil, err
	}
	held, err := s.d.Store.Reservations(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("sched: read the numbers %s holds: %w", id, err)
	}
	var out []reserveGap
	for _, sr := range series {
		pat := sr.Pattern()
		if clash.Gapless(series, pat) && len(held[pat]) > 0 && slices.Min(held[pat]) > 1 {
			out = append(out, reserveGap{series: sr, below: slices.Min(held[pat]) - 1})
		}
	}
	return out, nil
}

// gapRed reads off the loop whether the run's branch lacks a number below the task's own, which turns the series
// check red whatever the base does, and takes the report until the answer is in (SCENARIOS CH-116).
func (s *Scheduler) gapRed(ctx context.Context, p config.Project, task model.Task, run model.Run,
	res model.Result) (bool, error) {
	tf, ok := s.d.Branches.(TrackedFiles)
	if !ok || !p.ReserveNumbers || s.d.Clashes == nil || task.Shape != model.ShapePR {
		return false, nil
	}
	gaps, err := s.gapsBelow(ctx, p, task.ID)
	if err != nil || len(gaps) == 0 {
		return false, err
	}
	tree, has, err := s.treeFor(ctx, p, task, run.Hint)
	if err != nil || !has {
		return false, err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.reserveGaps[run.ID] = res
	s.goCounted(ctx, log, func(ctx context.Context) {
		missing, err := missingBelow(ctx, s.d.Clashes, tf, p, tree.Path, gaps)
		s.post(ctx, func(ctx context.Context) {
			if err != nil {
				log.WarnContext(ctx, ReserveGapUnreadLog, "err", err)
			}
			if err := s.gapAnswered(ctx, p, run.ID, res, missing); err != nil {
				s.failWith(ctx, log, err)
			}
		})
	})
	return true, nil
}

// missingBelow names the numbers of gaps that no base file tracked in the worktree at path carries.
func missingBelow(ctx context.Context, checks ClashChecks, tf TrackedFiles, p config.Project, path string,
	gaps []reserveGap) (string, error) {
	base, err := checks.BaseFiles(ctx, p)
	if err != nil {
		return "", fmt.Errorf("sched: read the files of %s %s: %w", p.Name, p.Base, err)
	}
	var missing []string
	for _, g := range gaps {
		found := false
		for _, f := range base {
			num, ok := g.series.Number(f)
			if n, err := strconv.Atoi(num); !ok || err != nil || n != g.below {
				continue
			}
			if found, err = tf.Tracked(ctx, path, f); err != nil {
				return "", fmt.Errorf("sched: is %s tracked in %s: %w", f, path, err)
			}
			if found {
				break
			}
		}
		if !found {
			missing = append(missing, fmt.Sprintf("%0*d", reserve.DefaultWidth, g.below))
		}
	}
	return strings.Join(missing, ", "), nil
}

// gapAnswered applies the gap read of report res, unless the task or the report moved on meanwhile.
func (s *Scheduler) gapAnswered(ctx context.Context, p config.Project, id model.RunID, res model.Result,
	missing string) error {
	defer delete(s.reserveGaps, id)
	run, err := s.d.Store.Run(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read run %s: %w", id, err)
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	if task.State != model.TaskRunning || run.State != model.RunReported || run.Result == nil || !run.Result.Same(res) {
		return nil
	}
	if missing == "" {
		return s.suspectRed(ctx, p, task, run, res)
	}
	n, err := s.nudgesOf(ctx, task.ID, prompt.NudgeReserveGap)
	if err != nil {
		return err
	}
	if n >= ReserveGapNudges {
		detail := PausedDetail + run.Worker.Agent + ": " + ReserveGapDetail + missing + ": " + res.Text
		return s.toOwner(ctx, p, run, model.TaskPaused, model.StopOther, model.CapField(detail))
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunWorking, string(prompt.NudgeReserveGap)); err != nil {
			return err
		}
		return armTimers(ctx, tx, p, run.TaskID, s.d.Clock.Now(), TimerStall, TimerTimeout)
	})
	if err != nil {
		return fmt.Errorf("sched: send %s to merge its base: %w", run.TaskID, err)
	}
	run.State = model.RunWorking
	return s.nudgeWith(ctx, p, run, prompt.NudgeReserveGap, prompt.Vars{Hint: missing}, nil, nil)
}
