package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/reserve"
	"github.com/polandy/fanin/internal/store"
)

const (
	// ReserveWaitDetail leads the task_resumed detail of a task parked after the lower holders of its gapless series
	// (SCENARIOS CH-71).
	ReserveWaitDetail = "reserve wait: "
	// ReserveRenumberDetail leads the clash_detected event of a holder whose number moved down (SCENARIOS CH-74).
	ReserveRenumberDetail = "reserve renumber: "
)

// errGapStale is a gap scan whose holders changed before its write; the next done or cancel scans again.
var errGapStale = errors.New("sched: reserved numbers changed since the gap scan read them")

// lowerHolder is a lower number of a gapless series that another open task holds.
type lowerHolder struct {
	series string
	number int
	task   model.TaskID
}

// lowerHolders lists, by series and number, the numbers of other tasks below the lowest one id holds in each gapless
// series of p; empty without reserve_numbers.
func (s *Scheduler) lowerHolders(ctx context.Context, p config.Project, id model.TaskID) ([]lowerHolder, []int, error) {
	if !p.ReserveNumbers {
		return nil, nil, nil
	}
	series, err := clashSeries(p)
	if err != nil {
		return nil, nil, err
	}
	held, err := s.d.Store.Reservations(ctx, id)
	if err != nil {
		return nil, nil, fmt.Errorf("sched: read the numbers %s holds: %w", id, err)
	}
	var out []lowerHolder
	var own []int
	for _, sr := range series {
		pat := sr.Pattern()
		if !clash.Gapless(series, pat) || len(held[pat]) == 0 {
			continue
		}
		lowest := slices.Min(held[pat])
		all, err := s.d.Store.SeriesReservations(ctx, p.Name, pat)
		if err != nil {
			return nil, nil, fmt.Errorf("sched: read the holders of %s: %w", pat, err)
		}
		before := len(out)
		for _, r := range all {
			if r.Number < lowest && r.Task != id {
				out = append(out, lowerHolder{series: pat, number: r.Number, task: r.Task})
			}
		}
		if len(out) > before {
			own = append(own, lowest)
		}
	}
	return out, own, nil
}

// parkOnReserve parks task after the open tasks that hold lower numbers of its gapless series: its red is a wait,
// so no question and no fix round; it reports whether it parked (SCENARIOS CH-71, CH-72).
func (s *Scheduler) parkOnReserve(ctx context.Context, p config.Project, task model.Task, run model.Run) (bool, error) {
	lower, own, err := s.lowerHolders(ctx, p, task.ID)
	if err != nil || len(lower) == 0 {
		return false, err
	}
	after := slices.Clone(task.After)
	names := make([]string, 0, len(lower))
	for _, h := range lower {
		if !slices.Contains(after, h.task) {
			after = append(after, h.task)
		}
		names = append(names, fmt.Sprintf("%0*d of task %s", reserve.DefaultWidth, h.number, h.task))
	}
	nums := make([]string, 0, len(own))
	for _, n := range own {
		nums = append(nums, fmt.Sprintf("%0*d", reserve.DefaultWidth, n))
	}
	detail := fmt.Sprintf("%s%s %s waits for %s to merge; once they merged, merge origin/%s, run verify and push",
		ReserveWaitDetail, lower[0].series, strings.Join(nums, ", "), strings.Join(names, ", "), p.Base)
	if err := s.parkAfter(ctx, p, task, run, after, detail); err != nil {
		return false, fmt.Errorf("sched: park %s on its reserved numbers: %w", task.ID, err)
	}
	return true, nil
}

// reserveParked marks the open PR o of a queued task that waits on lower holders of its gapless series as parked,
// so it takes no max_active_prs place from the holders it waits on (SCENARIOS CH-76).
func (s *Scheduler) reserveParked(ctx context.Context, p config.Project, t model.Task, o *model.OpenPR) error {
	if o.Class != model.ClassActive || t.State != model.TaskQueued || len(t.After) == 0 || !p.ReserveNumbers {
		return nil
	}
	lower, _, err := s.lowerHolders(ctx, p, t.ID)
	if err != nil || len(lower) == 0 {
		return err
	}
	names := make([]string, 0, len(lower))
	for _, h := range lower {
		names = append(names, string(h.task))
	}
	o.Class, o.Unpark = model.ClassParked, model.UnparkReserve
	o.Reason = ReserveWaitDetail + "lower numbers held by " + strings.Join(names, ", ")
	return nil
}

// parkRedOnReserve is parkOnReserve for the task of a red gate.
func (s *Scheduler) parkRedOnReserve(ctx context.Context, p config.Project, run model.Run) (bool, error) {
	if !p.ReserveNumbers {
		return false, nil
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	return s.parkOnReserve(ctx, p, task, run)
}

// reserveMove gives task the number to in place of from.
type reserveMove struct {
	task     model.TaskID
	from, to int
}

// reserveMoves closes the gaps among holders above highest, the base's highest number: the k-th holder above it gets
// highest+k; a number on the base or below stays.
func reserveMoves(holders []store.Reservation, highest int) []reserveMove {
	var out []reserveMove
	next := highest + 1
	for _, h := range holders {
		if h.Number <= highest {
			continue
		}
		if h.Number != next {
			out = append(out, reserveMove{task: h.Task, from: h.Number, to: next})
		}
		next++
	}
	return out
}

// gapPlan is the renumbering of one gapless series, read against the holders it was computed from.
type gapPlan struct {
	series  string
	width   int
	holders []store.Reservation
	moves   []reserveMove
}

// gapState is what the loop keeps of the reserve gap scans: the scans in flight per project, and the holders of
// each project's gapless series at its last scan or dispatch.
type gapState struct {
	scans map[string]int
	seen  map[string]map[string][]store.Reservation
}

// fillGapped is fill unless a reserve gap scan holds the project's dispatch.
func (s *Scheduler) fillGapped(ctx context.Context, p config.Project) error {
	if held, err := s.gapHeld(ctx, p); held || err != nil {
		return err
	}
	return s.fill(ctx, p)
}

// gapHeld reports whether dispatch of p waits for a reserve gap scan: one is in flight, or a number of a gapless
// series was given back since the last scan (or none ran yet), which starts one. fill asks before it picks and each
// continuation again after the pick, so the holders are read after the ready tasks: a waiter that a cancel released
// never starts before its renumber (SCENARIOS CH-74).
func (s *Scheduler) gapHeld(ctx context.Context, p config.Project) (bool, error) {
	if !p.ReserveNumbers || s.d.Clashes == nil {
		return false, nil
	}
	if s.gaps.scans == nil {
		s.gaps = gapState{scans: map[string]int{}, seen: map[string]map[string][]store.Reservation{}}
	}
	if s.gaps.scans[p.Name] > 0 {
		return true, nil
	}
	cur, err := s.gaplessHolders(ctx, p)
	if err != nil {
		return false, err
	}
	last, seen := s.gaps.seen[p.Name]
	if !gapReleased(last, cur, seen) {
		s.gaps.seen[p.Name] = cur
		return false, nil
	}
	s.gapScan(ctx, p, cur)
	return true, nil
}

// gapReleased reports whether a holder of last is gone from cur; before any scan, whether cur holds anything.
func gapReleased(last, cur map[string][]store.Reservation, seen bool) bool {
	if !seen {
		for _, hs := range cur {
			if len(hs) > 0 {
				return true
			}
		}
		return false
	}
	for series, hs := range last {
		for _, h := range hs {
			if !slices.Contains(cur[series], h) {
				return true
			}
		}
	}
	return false
}

// gaplessHolders reads the holders of every gapless series of p.
func (s *Scheduler) gaplessHolders(ctx context.Context, p config.Project) (map[string][]store.Reservation, error) {
	series, err := clashSeries(p)
	if err != nil {
		return nil, err
	}
	out := map[string][]store.Reservation{}
	for _, sr := range series {
		if !clash.Gapless(series, sr.Pattern()) {
			continue
		}
		hs, err := s.d.Store.SeriesReservations(ctx, p.Name, sr.Pattern())
		if err != nil {
			return nil, fmt.Errorf("sched: read the holders of %s: %w", sr.Pattern(), err)
		}
		out[sr.Pattern()] = hs
	}
	return out, nil
}

// gapScan closes, in the background, the gaps a given-back number left in the gapless series of p, so the holders
// above renumber down; snap is what the holders were when it started.
func (s *Scheduler) gapScan(ctx context.Context, p config.Project, snap map[string][]store.Reservation) {
	log := s.logFor(p.Name, "", "")
	s.gaps.scans[p.Name]++
	s.goCounted(ctx, log, func(ctx context.Context) {
		plans, err := s.gapRead(ctx, p)
		s.post(ctx, func(ctx context.Context) {
			s.gaps.scans[p.Name]--
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				s.gaps.seen[p.Name] = snap
				log.WarnContext(ctx, "sched: reserve gap scan failed; the next given-back number scans again", "err", err)
				return
			}
			for _, pl := range plans {
				if err := s.gapClose(ctx, p, pl); errors.Is(err, errGapStale) {
					log.InfoContext(ctx, "sched: reserve gap scan stale; the next step scans again", "series", pl.series)
					return
				} else if err != nil {
					s.fail(ctx, fmt.Errorf("sched: renumber %s series %s: %w", p.Name, pl.series, err))
					return
				}
			}
			cur, err := s.gaplessHolders(ctx, p)
			if err != nil {
				s.fail(ctx, err)
				return
			}
			s.gaps.seen[p.Name] = cur
		})
	})
}

// gapRead reads the base of p and the holders of each gapless series and plans the moves that close their gaps.
func (s *Scheduler) gapRead(ctx context.Context, p config.Project) ([]gapPlan, error) {
	series, err := clashSeries(p)
	if err != nil {
		return nil, err
	}
	base, err := s.d.Clashes.BaseFiles(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("sched: read the files of %s %s: %w", p.Name, p.Base, err)
	}
	var out []gapPlan
	for _, sr := range series {
		pat := sr.Pattern()
		if !clash.Gapless(series, pat) {
			continue
		}
		holders, err := s.d.Store.SeriesReservations(ctx, p.Name, pat)
		if err != nil {
			return nil, fmt.Errorf("sched: read the holders of %s: %w", pat, err)
		}
		highest, width := reserve.Highest(sr, base)
		if moves := reserveMoves(holders, highest); len(moves) > 0 {
			out = append(out, gapPlan{series: pat, width: width, holders: holders, moves: moves})
		}
	}
	return out, nil
}

// gapClose applies pl when the holders are still the ones it read, records one clash_detected per moved holder with
// the note to rename, and tells each live worker; a parked task reads the note in its next prompt.
func (s *Scheduler) gapClose(ctx context.Context, p config.Project, pl gapPlan) error {
	notes := make(map[model.TaskID]string, len(pl.moves))
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		cur, err := tx.SeriesReservations(ctx, p.Name, pl.series)
		if err != nil {
			return err
		}
		if !slices.Equal(cur, pl.holders) {
			return errGapStale
		}
		for _, m := range pl.moves {
			if err := tx.MoveReservation(ctx, p.Name, pl.series, m.from, m.to); err != nil {
				return err
			}
			from, to := fmt.Sprintf("%0*d", pl.width, m.from), fmt.Sprintf("%0*d", pl.width, m.to)
			note := fmt.Sprintf("your reserved number %s of series %s is now %s: a lower holder gave its number "+
				"back and the series stays gapless; merge origin/%s, rename your file to %s and push; do not call "+
				"fanin_reserve again", from, pl.series, to, p.Base, to)
			notes[m.task] = note
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventClashDetected, Project: p.Name,
				TaskID: m.task, Detail: ReserveRenumberDetail + pl.series + " " + from + " to " + to,
				Attrs: model.Attrs{model.AttrNote: note}}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, m := range pl.moves {
		s.logFor(p.Name, m.task, "").InfoContext(ctx, "sched: reserved number moved down", "series", pl.series,
			"from", m.from, "to", m.to)
		task, err := s.d.Store.Task(ctx, m.task)
		if err != nil {
			return fmt.Errorf("sched: read task %s: %w", m.task, err)
		}
		if task.State == model.TaskQueued {
			continue
		}
		if err := s.clashNudgeText(ctx, p, m.task, notes[m.task]); err != nil {
			return err
		}
	}
	return nil
}
