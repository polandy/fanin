package sched

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// MergeQueue is the serial merge, the owner's go and the CI hold of a red base (spec: docs/dev/spec/sched.md,
// Components; SCENARIOS MG). It owns the merge state below and calls the rest of fanind through host.
type MergeQueue struct {
	d    *Deps
	host mergeHost
	// goAgain is a standing go that the next green gate merges on.
	goAgain map[model.TaskID]bool
	// readyHead is the head of a task's last green verdict, the head its merge binds to (SCENARIOS MG-20); goHead
	// the head the owner's go was given for: only that head merges on the go (SCENARIOS MG-12).
	readyHead map[model.TaskID]string
	goHead    map[model.TaskID]string
	// mergeErr: the last merge attempt errored.
	mergeErr map[model.TaskID]bool
	// policyRefused is the head whose merge the base branch policy refused once; a second refusal of it asks the owner.
	policyRefused map[model.TaskID]string
	movedRounds   map[model.TaskID]int // consecutive merges the forge refused for a moved head (MG-36)
	// syncs is each task's base sync that the forge accepted and whose new head is not judged yet (MG-37).
	syncs map[model.TaskID]ownSync
	// made is the base merge commits of each task fanind made, caughtUp the head it last updated before asking for the go (MG-43).
	made     map[model.TaskID][]string
	caughtUp map[model.TaskID]string
	// turnWake is when the merge turn of a project runs out while another PR waits; zero without one (MG-47).
	turnWake time.Time
}

// mergeHost is what MergeQueue calls outside itself: leases, store transitions, the gate, runs, notes and the
// loop state it reads.
type mergeHost interface {
	admitFixLane(ctx context.Context, j mergeJob, h model.Hold) (admitted bool, end mergeEnd)
	askBlocked(ctx context.Context, p config.Project, run model.Run) error
	askOwner(ctx context.Context, p config.Project, run model.Run, cause model.StopCause, detail string) error
	syncPending(ctx context.Context, j mergeJob, end mergeEnd) error
	awaitSlot(ctx context.Context, p config.Project, run model.Run) (bool, error)
	backToWork(ctx context.Context, p config.Project, run model.Run, detail string) error
	busyTurns() map[model.TaskID]turnState
	blockAnalysis(ctx context.Context, p config.Project, run model.Run, cause model.StopCause, why string) error
	catchingUpOn(id model.TaskID) bool
	clashTell(ctx context.Context, p config.Project, notes []clashNote, force bool) error
	closeAnalysis(ctx context.Context, p config.Project, run model.Run, detail string) error
	closeGated(ctx context.Context, id model.TaskID) error
	conflictRun(ctx context.Context, j mergeJob, ownerDetail string) error
	endLease(ctx context.Context, l store.Lease) bool
	fail(ctx context.Context, err error)
	failRun(ctx context.Context, project string, run model.Run, err error)
	fixNothingRead(ctx context.Context, p config.Project, run model.Run, h model.Hold,
		text string) error
	flushLoop(ctx context.Context) error
	freezeOnGo(ctx context.Context, p config.Project, task model.Task) error
	project(name string) (config.Project, bool)
	draftEnd(ctx context.Context, j mergeJob) error
	gateStates() map[model.TaskID]gate.State
	gateTurn(ctx context.Context, p config.Project, run model.Run, pr int) error
	giveUpMerge(ctx context.Context, p config.Project, run model.Run, cause model.StopCause, detail string) error
	goBackground(ctx context.Context, j mergeJob, res gate.Result) error
	goCounted(ctx context.Context, log *slog.Logger, fn func(context.Context))
	gone(ctx context.Context, id model.TaskID) bool
	hasLease(ctx context.Context, id model.TaskID, kind model.LeaseKind) (bool, error)
	headMoved(ctx context.Context, j mergeJob, end mergeEnd) error
	inFlight(id model.TaskID, kind model.LeaseKind) bool
	learnFrom(ctx context.Context, j mergeJob)
	liftGreen(ctx context.Context, p config.Project, h model.Hold, head forge.BranchHead) (bool, error)
	markClosed(ctx context.Context, run model.Run, stopErr error) error
	mergeDropped(ctx context.Context, j mergeJob) (mergeEnd, bool)
	mergeExpired(ctx context.Context, j mergeJob) error
	mergeStoreError(ctx context.Context, j mergeJob, end mergeEnd) error
	mergedBefore(ctx context.Context, j mergeJob, fixFor string) (mergeEnd, bool)
	movedEnd(ctx context.Context, j mergeJob, head string) mergeEnd
	note(ctx context.Context, log *slog.Logger, run model.Run, n notify.Note)
	nudgeWith(ctx context.Context, p config.Project, run model.Run, name prompt.Name, v prompt.Vars,
		failLog logReader, count func(*model.Budget), opts ...nudgeOpt) error
	observeMerge(ctx context.Context, p string, run model.Run)
	openCIHold(ctx context.Context, p config.Project, log *slog.Logger, head forge.BranchHead,
		red []string) (lookErr, err error)
	openFixCandidates(ctx context.Context, project string) ([]model.Task, error)
	post(ctx context.Context, fn func(context.Context)) bool
	preGoExpired(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict) error
	preMerge(ctx context.Context, j mergeJob, head string) (mergeEnd, bool)
	readGate(ctx context.Context, j mergeJob) (gate.Result, error)
	recordAgain(ctx context.Context, j mergeJob) mergeEnd
	redPR(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) error
	retryDone(id model.TaskID, kind model.LeaseKind)
	reviewable(id model.TaskID, res gate.Result) bool
	syncMoved(ctx context.Context, j mergeJob) bool
	stickyRed(ctx context.Context, id model.TaskID, res gate.Result) (gate.Result, error)
	takeLease(ctx context.Context, p config.Project, id model.TaskID, kind model.LeaseKind,
		subject string, expired func(context.Context) error) (store.Lease, context.Context, error)
	takeLeaseAt(ctx context.Context, p config.Project, id model.TaskID, kind model.LeaseKind,
		subject, result string, expired func(context.Context) error) (store.Lease, context.Context, error)
	transition(ctx context.Context, fn func(ctx context.Context, tx *store.Tx) error) error
	unwatch(id model.RunID)
	verdict(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict) error
	verifiable(id model.TaskID, res gate.Result) bool
	waiting(id model.TaskID, kind model.LeaseKind) bool
	withDiffLines(ctx context.Context, j mergeJob) mergeJob
	logFor(project string, task model.TaskID, run model.RunID) *slog.Logger
	checkedHead(ctx context.Context, run model.Run) (string, error)
	gatedHead(id model.TaskID) string
	gateOutran(ctx context.Context, p config.Project, run model.Run, pr int, head string) error
	reviewedHead(id model.TaskID) string
	reviewOutran(id model.TaskID, reviewed string, res gate.Result) bool
	heldMerges() map[model.TaskID]mergeJob
	setClosing(id model.RunID, on bool)
}

func newMergeQueue(d *Deps, host mergeHost) MergeQueue {
	return MergeQueue{d: d, host: host, goAgain: map[model.TaskID]bool{}, readyHead: map[model.TaskID]string{},
		goHead: map[model.TaskID]string{}, mergeErr: map[model.TaskID]bool{}, policyRefused: map[model.TaskID]string{},
		movedRounds: map[model.TaskID]int{}, syncs: map[model.TaskID]ownSync{},
		made: map[model.TaskID][]string{}, caughtUp: map[model.TaskID]string{}}
}

// logFor is the scheduler's logger of a project, task and run.
func (s *MergeQueue) logFor(project string, task model.TaskID, run model.RunID) *slog.Logger {
	return s.host.logFor(project, task, run)
}

// goAgains is the live map of the standing goes that the next green gate merges on.
func (s *MergeQueue) goAgains() map[model.TaskID]bool { return s.goAgain }

// mergeErrs is the live map of the tasks whose last merge attempt errored.
func (s *MergeQueue) mergeErrs() map[model.TaskID]bool { return s.mergeErr }

// readyHeads is the live map of the head of each task's last green verdict (SCENARIOS MG-20).
func (s *MergeQueue) readyHeads() map[model.TaskID]string { return s.readyHead }

// MergeTurnLimit is how long a PR keeps the merge turn without merging while another PR waits for it (SCENARIOS MG-47).
const MergeTurnLimit = time.Hour

// takeTurn puts j's task into its project's merge line and reports whether it has the turn; a task that must wait is
// kept as a held merge until advanceTurns starts it (SCENARIOS MG-44, MG-45).
func (s *MergeQueue) takeTurn(ctx context.Context, j mergeJob) (bool, error) {
	id := j.run.TaskID
	turns, err := s.d.Store.MergeTurns(ctx)
	if err != nil {
		return false, fmt.Errorf("sched: read the merge line for %s: %w", id, err)
	}
	mine := turnFree(turns, j.p.Name, id)
	before, had := s.host.heldMerges()[id]
	if !mine {
		s.host.heldMerges()[id] = j
	}
	err = s.host.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.EnterMergeLine(ctx, j.p.Name, id); err != nil {
			return err
		}
		if j.decided {
			if err := s.recordConfig(ctx, tx, j); err != nil {
				return err
			}
		}
		if !mine {
			return nil
		}
		return tx.TakeMergeTurn(ctx, id)
	})
	if err != nil {
		delete(s.host.heldMerges(), id)
		if had {
			s.host.heldMerges()[id] = before
		}
		return false, fmt.Errorf("sched: enter %s into the merge line: %w", id, err)
	}
	if !mine && !had {
		s.logFor(j.p.Name, id, j.run.ID).InfoContext(ctx, "sched: merge waits for its turn", "pr", j.ref())
	}
	return mine, nil
}

// turnFree reports whether task id of project may take the merge turn: it has it, or nobody has it and no task waits
// at a lower position.
func turnFree(turns []model.MergeTurn, project string, id model.TaskID) bool {
	line := model.MergeLineOf(turns, project)
	if h, ok := line.Holder(); ok {
		return h.TaskID == id
	}
	if len(line) == 0 {
		return true
	}
	i := slices.IndexFunc(turns, func(t model.MergeTurn) bool { return t.TaskID == id })
	return i >= 0 && turns[i].Position <= line[0].Position
}

// advanceTurns starts the next waiting merge of each project whose turn is free, or whose holder gives it up: nothing
// moves it on, a hold stops it alone, or its turn ran out (SCENARIOS MG-45 to MG-47). It costs one read, and none
// while no merge waits or fanind drains.
func (s *MergeQueue) advanceTurns(ctx context.Context) error {
	s.turnWake = time.Time{}
	if s.d.Drain.On() {
		return nil
	}
	projects := map[string]bool{}
	for _, j := range s.host.heldMerges() {
		projects[j.p.Name] = true
	}
	if len(projects) == 0 {
		return nil
	}
	turns, err := s.d.Store.MergeTurns(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the merge lines: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(projects)) {
		if err := s.advanceLine(ctx, model.MergeLineOf(turns, name)); err != nil {
			return fmt.Errorf("sched: advance the merge line of %s: %w", name, err)
		}
	}
	return nil
}

// advanceLine gives the turn of one project's line to its next waiting merge when it is free or given up. A merge that
// has the turn but failed to begin is started again (SCENARIOS MG-46).
func (s *MergeQueue) advanceLine(ctx context.Context, line model.MergeLine) error {
	holder, taken := line.Holder()
	if j, unbegun := s.host.heldMerges()[holder.TaskID]; taken && unbegun {
		return s.startMerge(ctx, j.p, holder.TaskID, true)
	}
	var next *mergeJob
	for _, t := range line {
		if j, waits := s.host.heldMerges()[t.TaskID]; waits && !t.HasTurn() {
			next = &j
			break
		}
	}
	if next == nil {
		return nil
	}
	if taken {
		var err error
		if next, err = s.giveUpTurn(ctx, holder, line, next); err != nil || next == nil {
			return err
		}
	}
	return s.startMerge(ctx, next.p, next.run.TaskID, true)
}

// giveUpTurn ends the turn of holder when it must pass it on and returns the merge that follows, next or the first
// one no hold stops; nil keeps the turn.
func (s *MergeQueue) giveUpTurn(ctx context.Context, holder model.MergeTurn, line model.MergeLine,
	next *mergeJob) (*mergeJob, error) {
	id := holder.TaskID
	merging, err := s.host.hasLease(ctx, id, model.LeaseMerge)
	if err != nil || merging || s.host.waiting(id, model.LeaseMerge) {
		return nil, err
	}
	moves, err := s.turnMoves(ctx, id)
	if err != nil {
		return nil, err
	}
	var free *mergeJob
	var stopped []model.TaskID
	if moves {
		if free, stopped, err = s.pastHold(ctx, holder, line); err != nil {
			return nil, err
		}
	}
	end, why := (*store.Tx).ParkMergeTurn, ""
	until := holder.Since.Add(MergeTurnLimit)
	switch {
	case !moves:
		why = "nothing moves its merge on"
	case free != nil:
		next, why = free, "a hold stops it"
		end = func(tx *store.Tx, ctx context.Context, id model.TaskID) error {
			for _, t := range append(stopped, id) {
				if err := tx.ParkMergeTurn(ctx, t); err != nil {
					return err
				}
			}
			return nil
		}
	case !s.d.Clock.Now().Before(until):
		end, why = (*store.Tx).RequeueMergeTurn, "its turn took over "+MergeTurnLimit.String()
	default:
		s.turnWake = earliest(s.turnWake, until)
		return nil, nil
	}
	err = s.host.transition(ctx, func(ctx context.Context, tx *store.Tx) error { return end(tx, ctx, id) })
	if err != nil {
		return nil, err
	}
	s.logFor(holder.Project, id, "").InfoContext(ctx, "sched: merge turn passes on", "why", why,
		"next", next.run.TaskID)
	return next, nil
}

// turnMoves reports whether something will still move gating task id toward its merge: a gate read or wait, a catch-up,
// a check, a review or an armed gate timer.
func (s *MergeQueue) turnMoves(ctx context.Context, id model.TaskID) (bool, error) {
	if _, waits := s.host.gateStates()[id]; waits || s.host.busyTurns()[id] != turnIdle || s.host.catchingUpOn(id) {
		return true, nil
	}
	for _, k := range []model.LeaseKind{model.LeasePreGo, model.LeaseVerify, model.LeaseReview} {
		if has, err := s.host.hasLease(ctx, id, k); err != nil || has {
			return has, err
		}
	}
	timers, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return false, fmt.Errorf("read the armed timers: %w", err)
	}
	return slices.ContainsFunc(timers, func(t store.Timer) bool { return t.TaskID == id && gateTimer(t.Kind) }), nil
}

// pastHold is the first waiting merge no hold stops while a hold stops holder, and the stopped ones before it; nil when
// the holder is free or every waiting merge is stopped too (SCENARIOS MG-46).
func (s *MergeQueue) pastHold(ctx context.Context, holder model.MergeTurn, line model.MergeLine) (free *mergeJob,
	before []model.TaskID, err error) {
	stopped := func(id model.TaskID) (bool, error) {
		task, err := s.d.Store.Task(ctx, id)
		if err != nil {
			return false, fmt.Errorf("read task %s for its holds: %w", id, err)
		}
		_, held, err := s.d.Store.MergeHoldThrough(ctx, holder.Project, id, task.PR, task.FixLane)
		if err != nil {
			return false, fmt.Errorf("read the holds of %s: %w", id, err)
		}
		return held, nil
	}
	if held, err := stopped(holder.TaskID); err != nil || !held {
		return nil, nil, err
	}
	for _, t := range line[1:] {
		j, waits := s.host.heldMerges()[t.TaskID]
		if !waits {
			continue
		}
		if held, err := stopped(t.TaskID); err != nil {
			return nil, nil, err
		} else if !held {
			return &j, before, nil
		}
		before = append(before, t.TaskID)
	}
	return nil, nil, nil
}

// parkTurn takes the turn from task id, whose merge a hold paused; it keeps its position for the lift (SCENARIOS MG-46).
func (s *MergeQueue) parkTurn(ctx context.Context, id model.TaskID) error {
	err := s.host.transition(ctx, func(ctx context.Context, tx *store.Tx) error { return tx.ParkMergeTurn(ctx, id) })
	if err != nil {
		return fmt.Errorf("sched: park the held merge of %s: %w", id, err)
	}
	return nil
}

// retryHeld starts again every merge of project a hold paused, with a re-gate and in line order (SCENARIOS MG-4, MG-8,
// MG-46).
func (s *MergeQueue) retryHeld(ctx context.Context, project string) error {
	jobs, err := s.heldInOrder(ctx, project)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if err := s.startMerge(ctx, j.p, j.run.TaskID, true); err != nil {
			return err
		}
	}
	return nil
}

// heldInOrder are the held merges of project by their position in the merge line; one without a place comes last.
func (s *MergeQueue) heldInOrder(ctx context.Context, project string) ([]mergeJob, error) {
	turns, err := s.d.Store.MergeTurns(ctx)
	if err != nil {
		return nil, fmt.Errorf("sched: read the merge line of %s: %w", project, err)
	}
	pos := map[model.TaskID]int64{}
	for _, t := range turns {
		pos[t.TaskID] = t.Position
	}
	place := func(j mergeJob) int64 {
		if p, ok := pos[j.run.TaskID]; ok {
			return p
		}
		return math.MaxInt64
	}
	var out []mergeJob
	for _, j := range s.host.heldMerges() {
		if j.p.Name == project {
			out = append(out, j)
		}
	}
	slices.SortFunc(out, func(a, b mergeJob) int {
		return cmp.Or(cmp.Compare(place(a), place(b)), cmp.Compare(a.run.TaskID, b.run.TaskID))
	})
	return out, nil
}
