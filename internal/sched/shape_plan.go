package sched

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/plan"
	"github.com/polandy/fanin/internal/store"
)

// The option labels of a plan question; any other answer is the owner's feedback for a revision (SCENARIOS PL-4).
const (
	PlanApprove = "approve"
	PlanDrop    = "drop"
)

// The details of a plan task's ends and steps.
const (
	// PlanFailedDetail leads the detail of a plan task whose run gave no valid plan (SCENARIOS PL-2).
	PlanFailedDetail = "plan failed: "
	planAskedDetail  = "plan revision %d ready for the owner"
	planWaitDetail   = "plan revision %d waits for its open question %s"
	// PlanApprovedDetail is the detail of an approved plan task: its revision and the tasks it queued.
	PlanApprovedDetail = "plan revision %d approved: queued %d tasks"
	// PlanDroppedDetail is the detail of a plan task the owner dropped.
	PlanDroppedDetail  = "plan revision %d dropped by the owner"
	planUsageWhat      = "plan"
	planLeftDetail     = "plan task left queued during its plan run; plan dropped"
	planRequeueDetail  = "plan run for revision %d ended by fanind's stop (%v); task stays queued"
	planRepairedDetail = "plan task %q: scope path %q does not exist on the base branch; repaired to %q"
)

// ErrNoPlanner is a plan task on a scheduler without a planner or owner channel; it fails closed (SCENARIOS PL-2).
var ErrNoPlanner = errors.New("sched: no planner")

// Planner runs one plan run; *plan.Planner is the real one.
type Planner interface {
	Plan(ctx context.Context, req plan.Request) (plan.Result, error)
}

// beginPlan moves a queued plan task on by its latest revision: no plan or feedback runs the planner, approve
// queues the plan's tasks, drop ends it (SCENARIOS PL-3, PL-4).
func (s *Scheduler) beginPlan(ctx context.Context, p config.Project, task model.Task, slot int) error {
	if s.d.Planner == nil || s.d.Owner == nil {
		s.endPlan(ctx, p, task, PlanFailedDetail+fmt.Sprintf("%v: task %s needs Deps.Planner and Deps.Owner", ErrNoPlanner,
			task.ID))
		return nil
	}
	latest, err := s.d.Store.LatestPlan(ctx, task.ID)
	if errors.Is(err, store.ErrNotFound) {
		return s.runPlan(ctx, p, task, slot, store.Plan{}, "")
	}
	if err != nil {
		return fmt.Errorf("sched: read the plan of task %s: %w", task.ID, err)
	}
	q, err := s.d.Store.Question(ctx, latest.QuestionID)
	if err != nil {
		return fmt.Errorf("sched: read question %s of plan revision %d of task %s: %w", latest.QuestionID,
			latest.Revision, task.ID, err)
	}
	switch {
	case q.AnsweredAt.IsZero():
		return s.waitPlan(ctx, task, latest)
	case q.Answer == PlanApprove:
		return s.approvePlan(ctx, p, task, latest)
	case q.Answer == PlanDrop:
		s.end(ctx, task, fmt.Sprintf(PlanDroppedDetail, latest.Revision), false)
		return nil
	}
	return s.runPlan(ctx, p, task, slot, latest, q.Answer)
}

// waitPlan puts a queued plan task back to needs_owner while its question is open.
func (s *Scheduler) waitPlan(ctx context.Context, task model.Task, latest store.Plan) error {
	detail := fmt.Sprintf(planWaitDetail, latest.Revision, latest.QuestionID)
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskStateAt(ctx, task.ID, task.Revision, model.TaskRunning, detail); err != nil {
			return err
		}
		return tx.SetTaskStateCause(ctx, task.ID, model.TaskNeedsOwner, model.StopApproval, detail)
	})
	if err != nil {
		return fmt.Errorf("sched: put plan task %s back to its question: %w", task.ID, err)
	}
	return nil
}

// runPlan holds the slot and runs the planner in the background under a lease; prev and feedback make it a revision.
// A run that outlives its lease fails the task (SCENARIOS WD-9).
func (s *Scheduler) runPlan(ctx context.Context, p config.Project, task model.Task, slot int, prev store.Plan,
	feedback string) error {
	wp := p
	wp.WorkerKind, wp.Model = cmp.Or(task.WorkerKind, p.WorkerKind), cmp.Or(task.ProjectModel, p.Model)
	choice, err := s.chooseModel(wp, task, "")
	if err != nil {
		s.endPlan(ctx, p, task, PlanFailedDetail+err.Error())
		return nil //nolint:nilerr // a refused plan task is ended failed, not a failed step
	}
	mdl := cmp.Or(p.Roles.Planner.Model, choice.Model)
	s.beforeSpawn(task.ID)
	l, actx, err := s.takeLease(ctx, p, task.ID, model.LeasePlan, "", func(ctx context.Context) error {
		delete(s.picking, task.ID)
		t, err := s.d.Store.Task(ctx, task.ID)
		if err != nil {
			return fmt.Errorf("sched: read task %s: %w", task.ID, err)
		}
		if t.State == model.TaskQueued {
			s.endPlan(ctx, p, t, PlanFailedDetail+ErrLeaseExpired.Error())
		}
		return nil
	})
	if err != nil {
		return err
	}
	cur, err := s.d.Store.Task(ctx, task.ID)
	if err != nil {
		s.endLease(ctx, l)
		return fmt.Errorf("sched: re-read task %s after its plan lease: %w", task.ID, err)
	}
	if len(task.Text().Changed(cur.Text())) > 0 {
		s.endLease(ctx, l)
		editedSinceRead(ctx, s.logFor(p.Name, task.ID, ""), errEdited)
		return nil
	}
	s.picking[task.ID] = reservation{project: p.Name, slot: slot}
	req := plan.Request{Project: p.Name, Dir: p.Path, Base: p.Base, Model: mdl, Text: task.Prompt,
		Previous: prev.JSON, Feedback: feedback, Endpoint: endpointOf(s.d.Config, wp.WorkerKind, mdl)}
	rev := prev.Revision + 1
	log := s.logFor(p.Name, task.ID, "")
	s.goCounted(actx, log, func(ctx context.Context) {
		res, err := s.d.Planner.Plan(ctx, req)
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || !s.endLease(ctx, l) {
				return
			}
			s.planned(ctx, p, task.ID, rev, feedback, mdl, res, err)
		})
	})
	return nil
}

// planned asks the owner to approve revision rev, or ends the task failed when the run gave no valid plan.
func (s *Scheduler) planned(ctx context.Context, p config.Project, id model.TaskID, rev int, feedback, planModel string,
	res plan.Result, perr error) {
	delete(s.picking, id)
	if ctx.Err() != nil {
		return
	}
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: read task %s after its plan run: %w", id, err))
		return
	}
	if task.State != model.TaskQueued {
		s.logFor(p.Name, id, "").InfoContext(ctx, "sched: "+planLeftDetail, "state", task.State)
		return
	}
	if err := s.recordUsage(ctx, p, id, model.PhasePlan, planUsageWhat, planModel, res.Usage); err != nil {
		s.fail(ctx, err)
		return
	}
	if perr != nil && s.requeuePlan(ctx, p, id, rev, perr) {
		return
	}
	if perr == nil {
		_, perr = s.planRequests(p, task, res.Plan, nil)
	}
	var done []string
	if perr == nil {
		done, perr = checkExternalAfter(ctx, s.d.Store.Task, p.Name, res.Plan)
	}
	var raw string
	if perr == nil {
		raw, perr = res.Plan.Encode()
	}
	if perr != nil {
		s.endPlan(ctx, p, task, PlanFailedDetail+perr.Error())
		return
	}
	q := model.OwnerQuestion{ID: rand.Text(), TaskID: id, Kind: model.QuestionPlan, Cause: model.StopApproval, AllowText: true,
		Question: plan.Question(p.Name, string(id), rev, res.Plan) + doneAfterNote(done),
		Options: []model.Option{
			{Label: PlanApprove, Description: fmt.Sprintf("queue the %d tasks of this revision", len(res.Plan.Tasks))},
			{Label: PlanDrop, Description: "end the plan and queue nothing"},
		}}
	_, err = s.d.Owner.AskWith(ctx, q, func(ctx context.Context, tx *store.Tx) error {
		for _, r := range res.Repairs {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventPlanPathRepaired, Project: p.Name, TaskID: id,
				Detail: fmt.Sprintf(planRepairedDetail, r.Task, r.From, r.To)}); err != nil {
				return err
			}
		}
		if err := tx.SetTaskStateAt(ctx, id, task.Revision, model.TaskRunning, fmt.Sprintf(planAskedDetail, rev)); err != nil {
			return err
		}
		return tx.AddPlan(ctx, store.Plan{TaskID: id, Revision: rev, JSON: raw, Feedback: feedback, QuestionID: q.ID})
	})
	if errors.Is(err, store.ErrStaleRevision) {
		s.logFor(p.Name, id, "").WarnContext(ctx, "sched: "+planLeftDetail, "err", err)
		return
	}
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: ask the owner about plan revision %d of task %s: %w", rev, id, err))
	}
}

// requeuePlan records that a plan run ended because fanind stops and reports whether it did; the task is still
// queued, so the next start runs revision rev again with the owner's answer. A refused write is logged and the
// run fails the task as any other (SCENARIOS PL-6).
func (s *Scheduler) requeuePlan(ctx context.Context, p config.Project, id model.TaskID, rev int, perr error) bool {
	select {
	case <-s.d.Drain.Stopping():
	default:
		return false
	}
	detail := fmt.Sprintf(planRequeueDetail, rev, perr)
	err := s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventPlanRequeued, Project: p.Name, TaskID: id,
			Detail: detail})
		return err
	})
	log := s.logFor(p.Name, id, "")
	if err != nil {
		log.ErrorContext(ctx, "sched: cannot requeue a plan task after its stopped run", "err", err)
		return false
	}
	log.InfoContext(ctx, "sched: "+detail)
	return true
}

// planRequests turns the plan's tasks into owner tasks "<plan task>-<key>" of the plan task's project and worker
// kind, each checked against the config (SCENARIOS PL-4). An after on an ID of done is already met and dropped (PL-7).
func (s *Scheduler) planRequests(p config.Project, task model.Task, pl plan.Plan, done []string) ([]intake.TaskRequest, error) {
	reqs := make([]intake.TaskRequest, 0, len(pl.Tasks))
	for _, t := range pl.Tasks {
		ext := pl.External(t)
		after := make([]model.TaskID, 0, len(t.After))
		for _, a := range t.After {
			if slices.Contains(ext, a) {
				if slices.Contains(done, a) {
					continue
				}
				after = append(after, model.TaskID(a))
				continue
			}
			after = append(after, planTaskID(task.ID, a))
		}
		r := intake.TaskRequest{ID: planTaskID(task.ID, t.Key), Project: p.Name, Task: t.Title + "\n\n" + t.TaskPrompt(),
			Model: t.Model, Worker: task.WorkerKind, After: after, AllowedPaths: t.AllowedPaths, Priority: task.Priority}
		if _, err := r.Validate(s.d.Config); err != nil {
			return nil, fmt.Errorf("plan task %q: %w", t.Key, err)
		}
		reqs = append(reqs, r)
	}
	return reqs, nil
}

// doneAfterNote is the line of the plan question that names the dropped after edges on done tasks.
func doneAfterNote(done []string) string {
	if len(done) == 0 {
		return ""
	}
	var b strings.Builder
	for _, id := range done {
		fmt.Fprintf(&b, "\nNote: existing task %q is done, so waiting on it is dropped.", id)
	}
	return b.String()
}

// checkExternalAfter refuses a plan whose After names an existing task that is unknown, of another project, failed
// or canceled (SCENARIOS PL-7) and returns the IDs of done ones, which are met; get reads a task, in the
// transaction on approve.
func checkExternalAfter(ctx context.Context, get func(context.Context, model.TaskID) (model.Task, error), project string,
	pl plan.Plan) ([]string, error) {
	var done []string
	for _, t := range pl.Tasks {
		for _, a := range pl.External(t) {
			d, err := get(ctx, model.TaskID(a))
			switch {
			case errors.Is(err, store.ErrNotFound):
				return nil, fmt.Errorf("%w: task %q is after %q, which is no earlier task of the plan and no existing task; "+
					"name a plan key or the ID of an open task", plan.ErrBadPlan, t.Key, a)
			case err != nil:
				return nil, fmt.Errorf("sched: read task %s named by plan task %q: %w", a, t.Key, err)
			case d.Project != project:
				return nil, fmt.Errorf("%w: task %q is after %q, which belongs to project %s, not %s; a plan waits only on "+
					"its own project", plan.ErrBadPlan, t.Key, a, d.Project, project)
			case d.State == model.TaskDone:
				if !slices.Contains(done, a) {
					done = append(done, a)
				}
			case d.State.Terminal(), d.State == model.TaskFailed:
				return nil, fmt.Errorf("%w: task %q is after %q, which is %s; wait only on an open task or ask for a revision",
					plan.ErrBadPlan, t.Key, a, d.State)
			}
		}
	}
	return done, nil
}

func planTaskID(plan model.TaskID, key string) model.TaskID {
	return model.TaskID(string(plan) + "-" + key)
}

// approvePlan queues the approved revision's tasks and ends the plan task done, in one transition; a plan that
// cannot be queued ends the task failed and queues nothing.
func (s *Scheduler) approvePlan(ctx context.Context, p config.Project, task model.Task, latest store.Plan) error {
	pl, err := plan.Decode(latest.JSON)
	var reqs []intake.TaskRequest
	var detail string
	if err == nil {
		err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			done, err := checkExternalAfter(ctx, tx.Task, p.Name, pl)
			if err != nil {
				return err
			}
			if reqs, err = s.planRequests(p, task, pl, done); err != nil {
				return err
			}
			detail = fmt.Sprintf(PlanApprovedDetail, latest.Revision, len(reqs))
			for _, r := range reqs {
				if _, err := intake.Queue(ctx, tx, s.d.Config, r); err != nil {
					return err
				}
			}
			if err := tx.SetTaskStateAt(ctx, task.ID, task.Revision, model.TaskRunning, detail); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, task.ID, model.TaskDone, detail)
		})
	}
	switch {
	case err == nil:
		return nil
	case errors.Is(err, intake.ErrInvalid), errors.Is(err, intake.ErrExists), errors.Is(err, plan.ErrBadPlan):
		s.endPlan(ctx, p, task, fmt.Sprintf("%splan revision %d not queued: %v", PlanFailedDetail, latest.Revision, err))
		return nil
	}
	return fmt.Errorf("sched: queue plan revision %d of task %s: %w", latest.Revision, task.ID, err)
}

// endPlan ends the plan task failed with detail and tells the owner.
func (s *Scheduler) endPlan(ctx context.Context, p config.Project, task model.Task, detail string) {
	log := s.logFor(p.Name, task.ID, "")
	log.WarnContext(ctx, "sched: plan task failed", "detail", detail)
	s.end(ctx, task, detail, true)
	note := notify.Note{Project: p.Name, TaskID: task.ID, Text: detail}
	s.goCounted(ctx, log, func(ctx context.Context) { s.note(ctx, log, model.Run{TaskID: task.ID}, note) })
}
