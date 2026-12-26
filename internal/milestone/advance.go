package milestone

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// The details of the advancer's milestone steps.
const (
	acceptingDetail  = "all %d tasks merged; acceptance task %s queued"
	passedDetail     = "acceptance task %s passed: %s"
	failedDetail     = "acceptance task %s failed (round %d); %d fix tasks queued"
	canceledDetail   = "acceptance task %s canceled; it runs again"
	releaseDetail    = "release task %s queued"
	releasedDetail   = "released by task %s"
	unreleasedDetail = "release task %s canceled; closed without a release"
	noReleaseDetail  = "accepted; the project has no release instructions"
	// NoVerdictReport is the report of an acceptance task that ended without a nothing or issue result.
	NoVerdictReport = "the acceptance task %s ended without a verdict (result %q)"
)

// errStill ends a step that found nothing to do once it re-read the milestone in its transaction.
var errStill = errors.New("milestone: nothing to do")

// Advance moves every open milestone of the projects with a milestones block on by its tasks: complete work queues
// the acceptance, its result asks the owner or queues fixes, an approval queues the release and its merge closes
// the milestone (SCENARIOS MS-5 to MS-8). It is idempotent; the scheduler calls it on every step.
func (s *Service) Advance(ctx context.Context) error {
	cfg := s.cfg.Current()
	for _, name := range cfg.ProjectNames() {
		p, ok := cfg.Project(name)
		if !ok || p.Milestones == nil {
			continue
		}
		ms, err := s.st.Milestones(ctx, name)
		if err != nil {
			return err
		}
		for _, m := range ms {
			if !m.State.Open() {
				continue
			}
			if err := s.advance(ctx, p, m); err != nil {
				return fmt.Errorf("milestone: advance %s: %w", m.ID, err)
			}
		}
	}
	return nil
}

func (s *Service) advance(ctx context.Context, p config.Project, m model.Milestone) error {
	if m.State == model.MilestoneAccepted {
		return s.release(ctx, p, m)
	}
	var pending owner.Pending
	err := s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		pending = owner.Pending{}
		cur, err := tx.Milestone(ctx, m.ID)
		if err != nil {
			return err
		}
		tasks, err := tx.MilestoneTasks(ctx, m.ID)
		if err != nil {
			return err
		}
		switch cur.State {
		case model.MilestoneActive:
			return acceptTx(ctx, tx, p, cur, tasks)
		case model.MilestoneAccepting:
			pending, err = judgeTx(ctx, tx, cur, tasks)
			return err
		}
		return errStill
	})
	if errors.Is(err, errStill) {
		return nil
	}
	if err != nil {
		return err
	}
	s.own.Notify(ctx, pending)
	return nil
}

// acceptTx queues the acceptance task once every member task of an active milestone is done (SCENARIOS MS-5).
func acceptTx(ctx context.Context, tx *store.Tx, p config.Project, m model.Milestone, tasks []model.Task) error {
	prog := model.Progress(tasks)
	if !prog.Complete() {
		return errStill
	}
	id, err := tx.NextTaskID(ctx, m.Project)
	if err != nil {
		return err
	}
	if err := tx.CreateTask(ctx, model.Task{ID: id, Project: m.Project, Title: "Acceptance test of milestone " +
		string(m.ID) + ": " + m.Title, Prompt: acceptancePrompt(p.Milestones.Acceptance, m, tasks),
		Shape: model.ShapeAnalysis, OwnerTask: true, Priority: model.PriorityHigh,
		Labels: []string{model.LabelMilestoneAcceptance}, Milestone: m.ID}); err != nil {
		return err
	}
	return tx.SetMilestoneState(ctx, m.ID, model.MilestoneAccepting, fmt.Sprintf(acceptingDetail, prog.Done, id))
}

// judgeTx reads the newest acceptance task of an accepting milestone: a pass or no verdict asks the owner, a
// failure queues fix tasks and a cancel runs it again (SCENARIOS MS-6, MS-7).
func judgeTx(ctx context.Context, tx *store.Tx, m model.Milestone, tasks []model.Task) (owner.Pending, error) {
	acc, at, ok := newest(tasks, model.LabelMilestoneAcceptance)
	if !ok {
		return owner.Pending{}, tx.SetMilestoneState(ctx, m.ID, model.MilestoneActive, "no acceptance task; it runs again")
	}
	if _, asked, ok := newest(tasks, model.LabelMilestoneAccept); ok && asked > at {
		return owner.Pending{}, errStill
	}
	switch acc.State {
	case model.TaskCanceled:
		return owner.Pending{}, tx.SetMilestoneState(ctx, m.ID, model.MilestoneActive,
			fmt.Sprintf(canceledDetail, acc.ID))
	case model.TaskDone:
	default:
		return owner.Pending{}, errStill
	}
	run, err := tx.LatestRun(ctx, acc.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return owner.Pending{}, err
	}
	var res model.Result
	if run.Result != nil {
		res = *run.Result
	}
	switch res.Kind {
	case model.ResultIssue:
		return owner.Pending{}, failTx(ctx, tx, m, acc, res)
	case model.ResultNothing:
		return askAcceptTx(ctx, tx, m, res.Text, true, acc.ID)
	}
	return askAcceptTx(ctx, tx, m, fmt.Sprintf(NoVerdictReport, acc.ID, res.Kind), false, acc.ID)
}

// failTx queues one fix task per failure of a failed acceptance into m and moves it back to active (MS-6).
func failTx(ctx context.Context, tx *store.Tx, m model.Milestone, acc model.Task, res model.Result) error {
	ref := fmt.Sprintf("acceptance issue #%d", res.Issue)
	if res.IssueURL != "" {
		ref = "acceptance issue " + res.IssueURL
	}
	items := failures(res.Text)
	if len(items) == 0 {
		items = []string{"Fix the failures that " + ref + " of milestone " + string(m.ID) + " lists"}
	}
	for _, item := range items {
		if err := queueFixTx(ctx, tx, m, item, ref); err != nil {
			return err
		}
	}
	rounds := m.Rounds + 1
	if err := tx.SetMilestoneReport(ctx, m.ID, ref, rounds); err != nil {
		return err
	}
	return tx.SetMilestoneState(ctx, m.ID, model.MilestoneActive, fmt.Sprintf(failedDetail, acc.ID, rounds, len(items)))
}

// askAcceptTx records report and asks the owner to approve it and the release (SCENARIOS MS-7).
func askAcceptTx(ctx context.Context, tx *store.Tx, m model.Milestone, report string, passed bool,
	acc model.TaskID) (owner.Pending, error) {
	if err := tx.SetMilestoneReport(ctx, m.ID, report, m.Rounds); err != nil {
		return owner.Pending{}, err
	}
	m.Report = report
	id, err := tx.NextTaskID(ctx, m.Project)
	if err != nil {
		return owner.Pending{}, err
	}
	text := acceptQuestion(m, report, passed)
	if err := tx.CreateTask(ctx, model.Task{ID: id, Project: m.Project, Title: "Accept milestone " + string(m.ID) +
		": " + m.Title, Prompt: text, Shape: model.ShapeDecision, State: model.TaskNeedsOwner,
		Priority: model.PriorityHigh, Labels: []string{model.LabelMilestoneAccept}, Milestone: m.ID}); err != nil {
		return owner.Pending{}, err
	}
	rec := 0
	if !passed {
		rec = 1
	}
	pending, err := owner.AskTx(ctx, tx, model.OwnerQuestion{ID: rand.Text(), TaskID: id, Project: m.Project,
		Kind: model.QuestionMilestone, Cause: model.StopRelease, Question: text, Recommended: rec, Options: []model.Option{
			{Label: AnswerApprove, Description: "accept the report and release the milestone"},
			{Label: AnswerChanges, Description: "queue the change you type as a fix task of the milestone",
				FreeText: true},
		}})
	if err != nil {
		return owner.Pending{}, err
	}
	if passed {
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventMilestoneState, Project: m.Project, TaskID: acc,
			Detail: fmt.Sprintf("milestone %s: "+passedDetail, m.ID, acc, report),
			Attrs:  model.Attrs{model.AttrMilestone: string(m.ID), model.AttrMilestoneState: string(m.State)}})
	}
	return pending, err
}

// release queues the release task of an accepted milestone and closes it once that task is merged (MS-8).
func (s *Service) release(ctx context.Context, p config.Project, m model.Milestone) error {
	if p.Milestones.Release == "" {
		return s.close(ctx, m, noReleaseDetail, false)
	}
	tasks, err := s.st.MilestoneTasks(ctx, m.ID)
	if err != nil {
		return err
	}
	rel, _, ok := newest(tasks, model.LabelMilestoneRelease)
	switch {
	case ok && rel.State == model.TaskDone:
		return s.close(ctx, m, fmt.Sprintf(releasedDetail, rel.ID), false)
	case ok && rel.State == model.TaskCanceled:
		return s.close(ctx, m, fmt.Sprintf(unreleasedDetail, rel.ID), false)
	case ok:
		return nil
	}
	return s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		id, err := tx.NextTaskID(ctx, m.Project)
		if err != nil {
			return err
		}
		if err := tx.CreateTask(ctx, model.Task{ID: id, Project: m.Project, Title: "release: " + m.Title,
			Prompt: releasePrompt(p.Milestones.Release, m), Shape: model.ShapePR, OwnerTask: true,
			Priority: model.PriorityHigh, Labels: []string{model.LabelMilestoneRelease}, Milestone: m.ID}); err != nil {
			return err
		}
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventMilestoneState, Project: m.Project, TaskID: id,
			Detail: fmt.Sprintf("milestone %s: "+releaseDetail, m.ID, id),
			Attrs:  model.Attrs{model.AttrMilestone: string(m.ID), model.AttrMilestoneState: string(m.State)}})
		return err
	})
}
