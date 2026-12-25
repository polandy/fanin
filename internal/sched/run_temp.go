package sched

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/runtmp"
	"github.com/polandy/fanin/internal/store"
)

// TempSweepEvery is how often every host's run temp root is swept; the first sweep runs at fanind's start.
const TempSweepEvery = 24 * time.Hour

// The log lines of the run temp directories (SCENARIOS SW-22, SW-23).
const (
	tempRemoved      = "sched: removed the temp directory of an ended run"
	tempRemoveFailed = "sched: cannot remove the temp directory of an ended run, the next sweep tries again"
	tempLeftAlone    = "sched: left alone below the run temp root: no run directory of fanin"
	tempListFailed   = "sched: cannot list the run temp directories, the next sweep tries again"
	tempHostsFailed  = "sched: cannot read the hosts the tasks keep, the next sweep tries again"
	tempUndecided    = "sched: cannot tell whether a run still needs its temp directory, it stays"
)

// RunTemp makes, lists and removes the runs' temp directories; runtmp.Dirs is the real one.
type RunTemp interface {
	Make(ctx context.Context, host string, run model.RunID, sub string) (string, error)
	List(ctx context.Context, host string) ([]runtmp.Entry, error)
	Remove(ctx context.Context, host string, run model.RunID) error
}

var _ RunTemp = runtmp.Dirs{}

// tempDir is the temp directory of one run on one host.
type tempDir struct {
	host string
	run  model.RunID
}

// tempState is what the loop knows about the run temp directories.
type tempState struct {
	// open are the directories that may still exist; the sweep fills it after a restart.
	open map[tempDir]bool
	// odd are the paths already logged as left alone.
	odd map[string]bool
	// busy marks a listing or removal in flight.
	busy    bool
	sweepAt time.Time
}

// makeTemp creates the temp directory of a claude run and returns it; an opencode worker runs as another user, who
// cannot enter it, and gets none.
func (s *Scheduler) makeTemp(ctx context.Context, p config.Project, spec runtime.RunSpec) (string, error) {
	if s.d.Temp == nil || spec.Kind == runtime.KindOpencode {
		return "", nil
	}
	dir, err := s.d.Temp.Make(ctx, p.Host, spec.RunID, "")
	if err != nil {
		return "", fmt.Errorf("sched: temp directory of run %s: %w", spec.RunID, err)
	}
	return dir, nil
}

// trackTemp has the reaper remove the temp directory of run once it ended.
func (s *Scheduler) trackTemp(p config.Project, run model.RunID) {
	if s.temp.open == nil {
		s.temp.open = map[tempDir]bool{}
	}
	s.temp.open[tempDir{host: p.Host, run: run}] = true
}

// cleanTemp removes the temp directory of each ended run, and at the start and every TempSweepEvery lists every
// host's root first, so a directory of an unknown run or a failed removal goes too. No removal runs on the loop.
func (s *Scheduler) cleanTemp(ctx context.Context) {
	if s.d.Temp == nil || s.temp.busy || s.d.Drain.On() {
		return
	}
	if now := s.d.Clock.Now(); !now.Before(s.temp.sweepAt) {
		s.temp.sweepAt = now.Add(TempSweepEvery)
		s.sweepTemp(ctx)
		return
	}
	s.removeEndedTemp(ctx)
}

// tempHosts are the hosts the scheduled projects list and those a task keeps, this one always among them.
func (s *Scheduler) tempHosts(ctx context.Context) []string {
	hosts := map[string]bool{config.HostLocal: true}
	for _, p := range s.projects {
		for _, h := range p.HostNames() {
			hosts[h] = true
		}
	}
	kept, err := s.d.Store.TaskHosts(ctx)
	if err != nil {
		s.d.Log.WarnContext(ctx, tempHostsFailed, "err", err)
	}
	for _, h := range kept {
		hosts[h] = true
	}
	return slices.Sorted(maps.Keys(hosts))
}

func (s *Scheduler) sweepTemp(ctx context.Context) {
	s.temp.busy = true
	hosts := s.tempHosts(ctx)
	s.goCounted(ctx, s.d.Log, func(ctx context.Context) {
		found := map[string][]runtmp.Entry{}
		for _, host := range hosts {
			ents, err := s.d.Temp.List(ctx, host)
			if err != nil {
				s.d.Log.WarnContext(ctx, tempListFailed, "host", host, "err", err)
				continue
			}
			found[host] = ents
		}
		s.post(ctx, func(ctx context.Context) {
			s.temp.busy = false
			for host, ents := range found {
				s.takeTemp(ctx, host, ents)
			}
			s.removeEndedTemp(ctx)
		})
	})
}

// takeTemp tracks the run directories of a listing and logs anything else once.
func (s *Scheduler) takeTemp(ctx context.Context, host string, ents []runtmp.Entry) {
	for _, e := range ents {
		if e.Odd == "" {
			s.trackTemp(config.Project{Host: host}, model.RunID(e.Name))
			continue
		}
		key := host + ":" + e.Path
		if s.temp.odd[key] {
			continue
		}
		if s.temp.odd == nil {
			s.temp.odd = map[string]bool{}
		}
		s.temp.odd[key] = true
		s.d.Log.WarnContext(ctx, tempLeftAlone, "host", host, "path", e.Path, "reason", e.Odd)
	}
}

// removeEndedTemp removes the tracked directories whose run ended, off the loop; a failed one waits for the sweep.
func (s *Scheduler) removeEndedTemp(ctx context.Context) {
	if len(s.temp.open) == 0 {
		return
	}
	unclosed, err := s.unclosedRuns()
	if err != nil {
		s.d.Log.WarnContext(ctx, tempUndecided, "err", err)
		return
	}
	var due []tempDir
	tasks := map[model.TaskID]reapTask{}
	for d := range s.temp.open {
		if _, down := s.d.hostDown(d.host); down {
			continue
		}
		over, err := s.tempDue(ctx, d.run, unclosed, tasks)
		if err != nil {
			s.d.Log.WarnContext(ctx, tempUndecided, "run_id", string(d.run), "err", err)
			continue
		}
		if over {
			due = append(due, d)
			delete(s.temp.open, d)
		}
	}
	if len(due) == 0 {
		return
	}
	slices.SortFunc(due, func(a, b tempDir) int { return cmp.Or(cmp.Compare(a.host, b.host), cmp.Compare(a.run, b.run)) })
	s.temp.busy = true
	s.goCounted(ctx, s.d.Log, func(ctx context.Context) {
		for _, d := range due {
			log := s.d.Log.With("host", d.host, "run_id", string(d.run))
			if err := s.d.Temp.Remove(ctx, d.host, d.run); err != nil {
				log.WarnContext(ctx, tempRemoveFailed, "err", err)
				continue
			}
			log.InfoContext(ctx, tempRemoved)
		}
		s.post(ctx, func(context.Context) { s.temp.busy = false })
	})
}

// tempDue says whether run ended for good: its worker is closed, no review or verify runs for it, and its task ended
// or a newer run replaced it. A run the store does not know is over.
func (s *Scheduler) tempDue(ctx context.Context, id model.RunID, unclosed map[model.RunID]bool,
	tasks map[model.TaskID]reapTask) (bool, error) {
	run, err := s.d.Store.Run(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if unclosed[id] || s.closing[id] || s.spawning[id] != nil {
		return false, nil
	}
	for _, kind := range []model.LeaseKind{model.LeaseReview, model.LeaseVerify} {
		if held, err := s.hasLease(ctx, run.TaskID, kind); err != nil || held {
			return false, err
		}
	}
	rt, err := s.reapTaskOf(ctx, tasks, run.TaskID)
	if err != nil {
		return false, err
	}
	if rt.task.State.Terminal() || rt.task.State == model.TaskFailed {
		return true, nil
	}
	return run.State.Terminal() && run.ID != rt.last, nil
}
