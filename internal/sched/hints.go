package sched

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

// failLog is the digest of the failed CI log for the fix nudge; it feeds the failing tests to the suspect-test table
// (GH-21). It may read the forge: never call it on the loop.
func (s *Scheduler) failLog(ctx context.Context, p config.Project, run model.Run, pr int) failText {
	d := s.readCIDigest(ctx, p, run, pr)
	if d.Unreadable != "" {
		return failText{Log: d.Render(digest.MaxBytes)}
	}
	notes, err := s.recordFailingTests(ctx, p, run, d)
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: failing tests not recorded as suspects", "pr", pr, "err", err)
	}
	return failText{Log: notes + d.Render(digest.MaxBytes), Lint: d.Lint(cmp.Or(p.FixLintLines, digest.DefaultLintLines))}
}

// baseFailLog reads the failed run of the red base head sha into a digest; it is empty when the forge cannot read
// a commit's log, and an unreadable log is warned about and the digest says so.
func (s *Scheduler) baseFailLog(ctx context.Context, p config.Project, sha string) (digest.Digest, error) {
	fl, ok := s.d.FailLog.(BaseFailLogs)
	if !ok {
		return digest.Digest{}, nil
	}
	d, err := readDigest(ctx, func(ctx context.Context) (string, error) { return fl.FailedLogOn(ctx, p, sha) })
	if errors.Is(err, forge.ErrRunPending) {
		return digest.Digest{}, err
	}
	if err != nil {
		if log := s.logFor(p.Name, "", "").With("sha", sha); !loggedPanic(ctx, log, err) {
			log.WarnContext(ctx, "sched: failed log of the base head unreadable; the fix task says so", "err", err)
		}
		return digest.Unreadable(err), nil
	}
	return d, nil
}

// ciTitleTests is how many test names the title of a ci fix task carries.
const ciTitleTests = 3

// ciFixTask is the title and prompt of the fix task of a red base head: title, the names of the failing tests
// and the digest d of the head's failed run, then the fix guide; the cause is the digest's key and test names (empty
// key when no test is named, so a check name alone never matches, SCENARIOS CH-39).
func ciFixTask(title string, d digest.Digest) (string, string, model.FixCause) {
	cause := model.FixCause{}.WithTests(d.Tests()...)
	if len(cause.Tests) > 0 {
		cause.Key = d.Cause().Key()
	}
	if tests := d.Tests(); len(tests) > 0 {
		title += " (" + strings.Join(tests[:min(len(tests), ciTitleTests)], ", ") + ")"
	}
	text := title
	if d.Jobs != nil || d.Unreadable != "" {
		text += "\n\n" + d.Render(digest.MaxBytes)
	}
	return title, text + CIFixGuide, cause
}

// recordFailingTests reports each failing test of d once per task to the suspect-test table, which queues a fix
// task carrying the digest when unrelated tasks name the same test (BR-2, GH-21). A test that passes on main is the
// branch's own red: it is not recorded, no task is queued and the returned note for the fix nudge says so (GH-58).
func (s *Scheduler) recordFailingTests(ctx context.Context, p config.Project, run model.Run, d digest.Digest) (string, error) {
	tests := d.Tests()
	if len(tests) == 0 {
		return "", nil
	}
	text := d.Render(digest.MaxBytes)
	mains := s.mainResults(ctx, p, run, tests)
	var notes strings.Builder
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		notes.Reset()
		for _, test := range tests {
			key := model.SuspectKey(test)
			rows, err := tx.SuspectTests(ctx, p.Name, key)
			if err != nil {
				return err
			}
			if slices.ContainsFunc(rows, func(r model.SuspectTest) bool { return r.TaskID == run.TaskID }) {
				continue
			}
			main, known := mains[key]
			if known && main.Passed {
				fmt.Fprintf(&notes, MainGreenNote+"\n\n", key, main.Head)
				if err := suspectEvent(ctx, tx, p, run, fmt.Sprintf(MainGreenDetail, key, main.Head)); err != nil {
					return err
				}
				continue
			}
			fix, err := s.queueSuspectFix(ctx, tx, p, run, key, text, d.Cause().Key())
			if err != nil {
				return err
			}
			if known && fix != "" {
				if err := suspectEvent(ctx, tx, p, run, fmt.Sprintf(MainRedDetail, key, main.Head)); err != nil {
					return err
				}
			}
			if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: p.Name, Test: key, TaskID: run.TaskID,
				RunID: run.ID, FixTask: fix}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return notes.String(), nil
}

// mainResults reads the tests' results on main, keyed by SuspectKey, once per verdict of run's task: the one check
// the suspect-test path and the flaky triage share. Without a reader, or when the read fails (warned), a test is left
// out, so it queues.
func (s *Scheduler) mainResults(ctx context.Context, p config.Project, run model.Run, tests []string) map[string]MainTest {
	if s.d.MainTests == nil {
		return nil
	}
	v := s.logs.current(run.TaskID)
	v.reading.Lock()
	defer v.reading.Unlock()
	var keys, ask []string
	for _, test := range tests {
		key := model.SuspectKey(test)
		if slices.Contains(keys, key) {
			continue
		}
		keys = append(keys, key)
		if _, asked := v.mains[key]; !asked {
			ask = append(ask, key)
		}
	}
	if len(ask) > 0 {
		res := s.askMain(ctx, p, run, ask)
		if v.mains == nil {
			v.mains = map[string]*MainTest{}
		}
		for _, key := range ask {
			v.mains[key] = nil
			if r, ok := res[key]; ok {
				v.mains[key] = &r
			}
		}
	}
	out := make(map[string]MainTest, len(keys))
	for _, key := range keys {
		if r := v.mains[key]; r != nil {
			out[key] = *r
		}
	}
	return out
}

// askMain reads the results of tests on main, none when the read fails (warned) or panics (SCENARIOS GH-116).
func (s *Scheduler) askMain(ctx context.Context, p config.Project, run model.Run, tests []string) map[string]MainTest {
	var res map[string]MainTest
	err := safego.Call(ctx, func(ctx context.Context) (err error) {
		res, err = s.d.MainTests.TestsOnMain(ctx, p, tests)
		return err
	})
	if err == nil {
		return res
	}
	if log := s.logFor(p.Name, run.TaskID, run.ID).With("tests", tests); !loggedPanic(ctx, log, err) {
		log.WarnContext(ctx, MainUnreadDetail, "err", err)
	}
	return nil
}

// suspectEvent appends a suspect_test event of run's task with detail.
func suspectEvent(ctx context.Context, tx *store.Tx, p config.Project, run model.Run, detail string) error {
	_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventSuspectTest, Project: p.Name, TaskID: run.TaskID,
		RunID: run.ID, Detail: detail})
	return err
}

// alsoReview is the review comment's text for a RED that names a review besides its cause, else "" (GH-17).
func (s *Scheduler) alsoReview(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) string {
	if !slices.Contains(res.Also, gate.CauseReview) {
		return ""
	}
	return s.reviewHint(ctx, p, run, pr, res.Head, "")
}

// reviewHint is the review comment's text for the review nudge on head with the checklist of the open blockers; an
// unreadable review is warned about and the gate's reasons stand in.
func (s *Scheduler) reviewHint(ctx context.Context, p config.Project, run model.Run, pr int, head, why string) string {
	text := s.reviewText(ctx, p, run, pr, why)
	list, _, err := s.d.Store.BlockerLedger(ctx, p.Name, pr)
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: blocker ledger unreadable; nudging without the checklist",
			"pr", pr, "err", err)
		return text
	}
	checklist := blockerChecklist(list, head)
	if checklist == "" {
		return text
	}
	return checklist + "\n\nLatest review comment: " + text
}

// reviewText is the latest review comment, or the gate reasons why when it is unreadable.
func (s *Scheduler) reviewText(ctx context.Context, p config.Project, run model.Run, pr int, why string) string {
	if s.d.ReviewText == nil {
		return why
	}
	text, err := s.d.ReviewText.ReviewText(ctx, p, pr)
	if err != nil || text == "" {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: review text unreadable; nudging with the gate reasons",
			"pr", pr, "err", err)
		return why
	}
	return text
}

// StaleEvidence stands in a blocker checklist for evidence given on another head; %s is the current head (OC-66).
const StaleEvidence = "given on an earlier head, check it on head %s"

// blockerChecklist lists every open blocking blocker of every round of the ledger as one checklist, with the open
// owner decisions the owner sent back to fix (OC-50); a follow-up has its own task, so it is left out. "" when none is
// open. Evidence given on a head other than head is left out: the worker rechecks the blocker on head (OC-66).
func blockerChecklist(list []model.Blocker, head string) string {
	var b strings.Builder
	for _, bl := range list {
		if !bl.Open() || !bl.Class.Blocking() && bl.Class != model.BlockerOwnerDecision {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("Open findings of every review round, fix them all in one go:")
		}
		evidence := bl.Evidence
		if bl.Head != head || head == "" {
			evidence = fmt.Sprintf(StaleEvidence, head)
		}
		fmt.Fprintf(&b, "\n- [ ] %s (%s): %s (evidence: %s; done when: %s)", bl.ID, bl.Class, bl.Summary, evidence,
			bl.Acceptance)
	}
	return b.String()
}

// openBlockers is the Blockers section of the latest review for the owner's pause detail, "" when unreadable or absent.
func (s *Scheduler) openBlockers(ctx context.Context, p config.Project, run model.Run, pr int) string {
	if s.d.ReviewText == nil {
		return ""
	}
	text, err := s.d.ReviewText.ReviewText(ctx, p, pr)
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: review text unreadable; pausing without the blockers",
			"pr", pr, "err", err)
		return ""
	}
	return review.OpenBlockers(text)
}
