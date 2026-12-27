package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/scope"
)

// The words of a done_pr on a head whose red is still open (SCENARIOS GH-109, GH-110).
const (
	// UnmovedDetail names PR %d and the head %s it is still at.
	UnmovedDetail = "#%d is still at %s, the head that was red"
	// UnmovedAskDetail follows UnmovedDetail in the owner's question.
	UnmovedAskDetail = "; done_pr came twice without a push"
	// OpenChecksLead leads the failed checks, OpenReviewLead the findings, LastOutputLead the worker's last words.
	OpenChecksLead = "; failed checks: "
	OpenReviewLead = "; the review is not ready: "
	LastOutputLead = "; last output: "
	// lastOutputCap is how many characters of the last output the question keeps, so the failing tests still fit.
	lastOutputCap = 120
)

// openRed is what still keeps an unmoved PR head red: the failed checks and whether its newest review is not ready.
type openRed struct {
	checks []string
	review bool
}

// noteText keeps the fingerprint of the PR text tap read for the red verdict of task id, none when it read no PR.
func (s *Scheduler) noteText(id model.TaskID, tap *ciTap) {
	delete(s.heads.text, id)
	if tap.ok {
		s.heads.text[id] = review.Fingerprint(tap.pr)
	}
}

// unmovedReport answers a done_pr that a run sent back to work gives on the gated head pr still shows red: the gate
// could only repeat itself. The first one of a run on a head sends the worker back with what is open, the second asks
// the owner. handled is false when the gate may still find something new (SCENARIOS GH-109 to GH-111).
func (s *Scheduler) unmovedReport(ctx context.Context, p config.Project, run model.Run, pr int,
	head forge.PR) (handled bool, err error) {
	if run.State != model.RunReported || run.Result == nil || run.Result.Kind != model.ResultDonePR ||
		head.State != forge.StateOpen || head.HeadSHA == "" || head.HeadSHA != s.heads.gated[run.TaskID] {
		return false, nil
	}
	sent, answered, err := s.sentToWork(ctx, run, head.HeadSHA)
	if err != nil || sent == 0 {
		return false, err
	}
	var open openRed
	if open.checks, err = s.openChecks(ctx, p, run, head); err != nil {
		return false, err
	}
	if open.review, err = s.openReview(ctx, p, run, pr, head, sent); err != nil {
		return false, err
	}
	if len(open.checks) == 0 && !open.review {
		return false, nil
	}
	if answered {
		ask := func(ctx context.Context) error { return s.askUnmoved(ctx, p, run, pr, head.HeadSHA, open) }
		if len(open.checks) == 0 {
			return true, ask(ctx)
		}
		return true, s.withCIDigest(ctx, p, run, pr, ask)
	}
	return true, s.answerUnmoved(ctx, p, run, pr, head.HeadSHA, open)
}

// sentToWork is the seq of the event that last put run to work, 0 when a gate turn or the owner's gate retry followed
// it, so the report was judged already; answered says run got nudge-no-push on sha before.
func (s *Scheduler) sentToWork(ctx context.Context, run model.Run, sha string) (sent int64, answered bool, err error) {
	var judged int64
	for _, typ := range []model.EventType{model.EventRunState, model.EventWorkerNudged, model.EventGateStarted,
		model.EventGateRetried} {
		evs, err := s.d.Store.TaskEventsOfType(ctx, run.TaskID, typ)
		if err != nil {
			return 0, false, fmt.Errorf("sched: read the %s events of %s: %w", typ, run.TaskID, err)
		}
		for _, ev := range evs {
			switch {
			case typ == model.EventGateStarted || typ == model.EventGateRetried:
				judged = max(judged, ev.Seq)
			case ev.RunID != run.ID:
			case typ == model.EventWorkerNudged:
				sent = max(sent, ev.Seq)
				answered = answered || ev.Detail == string(prompt.NudgeNoPush) && ev.Attrs[model.AttrHead] == sha
			case ev.Attrs[model.AttrRunState] == string(model.RunWorking):
				sent = max(sent, ev.Seq)
			}
		}
	}
	if sent < judged {
		return 0, answered, nil
	}
	return sent, answered, nil
}

// openChecks is the checks of the newest red CI verdict on head that head still shows finished and red. It names none
// when the PR text changed since, as a check may run on it, or when a ci hold or the base explains the red.
func (s *Scheduler) openChecks(ctx context.Context, p config.Project, run model.Run, head forge.PR) ([]string, error) {
	evs, err := s.d.Store.TaskEventsOfType(ctx, run.TaskID, model.EventGateVerdict)
	if err != nil {
		return nil, fmt.Errorf("sched: read the verdicts of %s: %w", run.TaskID, err)
	}
	if len(evs) == 0 {
		return nil, nil
	}
	v, err := model.GateVerdictOf(evs[len(evs)-1])
	if err != nil {
		return nil, fmt.Errorf("sched: read the newest verdict of %s: %w", run.TaskID, err)
	}
	if v.State != model.VerdictRed || v.Reason != model.ReasonCIRed || v.Head != head.HeadSHA ||
		v.Description != review.Fingerprint(head) {
		return nil, nil
	}
	var open []string
	for _, c := range gate.OwnChecks(forge.LatestPerCheck(head.Checks)) {
		if c.Name != gate.VerifyContext && c.Name != scope.Context && slices.Contains(v.Red, c.Name) &&
			(c.State == forge.CheckFailure || c.State == forge.CheckCancelled) {
			open = append(open, c.Name)
		}
	}
	if len(open) == 0 {
		return nil, nil
	}
	if elsewhere, err := s.redElsewhere(ctx, p, run, v); err != nil || elsewhere {
		return nil, err
	}
	return open, nil
}

// redElsewhere reports whether the gate has more to do with red CI verdict v than to repeat it: a ci hold names its
// checks (SCENARIOS GH-49), or a fresh run repeats an earlier run's red and the base is not known to pass the checks
// (SCENARIOS GH-32).
func (s *Scheduler) redElsewhere(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict) (bool, error) {
	h, held, err := s.activeCIHold(ctx, p.Name, "")
	if err != nil {
		return false, fmt.Errorf("sched: read the ci hold of %s: %w", p.Name, err)
	}
	if held && h.FixTask != run.TaskID && containsAll(holdChecks(p, h), v.Red) {
		return true, nil
	}
	seen, again, err := s.redHistory(ctx, run, gate.Result{Head: v.Head, Failed: v.Red})
	if err != nil || !seen || again {
		return false, err
	}
	if s.d.BaseCI == nil {
		return true, nil
	}
	base, err := s.d.BaseCI.BaseChecks(ctx, p)
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: base CI unreadable; the gate decides the repeated red",
			"head", v.Head, "err", err)
		return true, nil
	}
	verdict, red := baseVerdict(base.Checks)
	return verdict == ciRed && containsAll(red, v.Red), nil
}

// openReview reports whether the newest review of head is not ready, came before the run was sent to work at seq
// sent, and nothing a gate turn looks at changed since: the PR text, a computed fact, an owner's accept or a dispute.
func (s *Scheduler) openReview(ctx context.Context, p config.Project, run model.Run, pr int, head forge.PR,
	sent int64) (bool, error) {
	evs, err := s.reviewEvents(ctx, run.TaskID)
	if err != nil {
		return false, err
	}
	hr := reviewsOf(evs, head.HeadSHA)
	if !hr.notReady() || hr.result.Seq > sent || hr.asked && hr.requested.Seq > hr.result.Seq {
		return false, nil
	}
	if seen, err := s.descriptionSeen(ctx, p, run, pr); err != nil || seen != "" && seen != review.Fingerprint(head) {
		return false, err
	}
	list, _, err := s.d.Store.BlockerLedger(ctx, p.Name, pr)
	if err != nil {
		return false, fmt.Errorf("sched: read the blocker ledger of %s#%d: %w", p.Name, pr, err)
	}
	if len(list) > 0 && blockerChecklist(list, head.HeadSHA) == "" {
		return false, nil
	}
	if disputed, err := s.disputed(ctx, run, list); err != nil || disputed {
		return false, err
	}
	return !s.factPasses(ctx, p, run, pr, hr), nil
}

// answerUnmoved sends run back to work on sha with what is still open. It counts no fix round and no review nudge.
func (s *Scheduler) answerUnmoved(ctx context.Context, p config.Project, run model.Run, pr int, sha string,
	open openRed) error {
	still := fmt.Sprintf(UnmovedDetail, pr, sha)
	hint := still
	if len(open.checks) > 0 {
		hint += OpenChecksLead + strings.Join(open.checks, ", ")
	}
	if open.review {
		hint += OpenReviewLead + s.reviewHint(ctx, p, run, pr, sha, "read the newest review comment of the PR") +
			s.descriptionSuffix(ctx, p, run, pr)
	}
	if err := s.backToWork(ctx, p, run, still); err != nil {
		return err
	}
	s.sentBackOn(run.TaskID, sha)
	run.State = model.RunWorking
	w := s.watchOf(run.ID)
	if w != nil {
		w.unanswered.Store(true)
	}
	// The log read is the last step before the text goes out.
	log := func(ctx context.Context) (text failText) {
		if len(open.checks) > 0 && s.d.FailLog != nil {
			text = s.failLog(ctx, p, run, pr)
		}
		if w != nil {
			w.unanswered.Store(false)
		}
		return text
	}
	return s.nudgeWith(ctx, p, run, prompt.NudgeNoPush, prompt.Vars{Hint: hint}, log, nil, withHead(sha),
		withGoneHandover())
}

// askUnmoved asks the owner about the second done_pr of run on sha, with what is open and the worker's last output.
func (s *Scheduler) askUnmoved(ctx context.Context, p config.Project, run model.Run, pr int, sha string,
	open openRed) error {
	detail := BlockedDetail + run.Worker.Agent + ": " + fmt.Sprintf(UnmovedDetail, pr, sha) + UnmovedAskDetail
	if len(open.checks) > 0 {
		detail += OpenChecksLead + strings.Join(open.checks, ", ")
	}
	if open.review {
		list, _, err := s.d.Store.BlockerLedger(ctx, p.Name, pr)
		if err != nil {
			return fmt.Errorf("sched: read the blocker ledger of %s#%d: %w", p.Name, pr, err)
		}
		ids := openIDs(list)
		if ids == "" {
			ids = "see the review comment"
		}
		detail += OpenReviewLead + ids
	}
	if words := model.CapText(s.lastWords(ctx, run), lastOutputCap); words != "" {
		detail += LastOutputLead + words
	}
	if len(open.checks) > 0 {
		return s.askRepeatedRed(ctx, p, run, pr, detail, false)
	}
	return s.askOwnerAttrs(ctx, p, run, model.StopOther, model.Attrs{model.AttrResume: model.AttrTrue},
		fixedDetail(model.CapField(detail)))
}
