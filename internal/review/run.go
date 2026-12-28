package review

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
)

// run is the review of pr's head by the skill. When its tries end in an error while a not ready answer stands, the
// result is not ready, so no later review of the head can pass it (SCENARIOS OC-85).
func (r *Reviewer) run(ctx context.Context, req Request, pr forge.PR, wt string, before []forge.Comment,
	ev evidence, rd reading) (Result, error) {
	res, first, err := r.tries(ctx, req, pr, wt, before, ev, rd)
	if err == nil || !first.holds() || ctx.Err() != nil {
		return res, err
	}
	return r.hold(ctx, req, res, first, err)
}

// scope sets how the run builds on req.Since. A whole reading told to review only the diff since it is recorded as a
// fix diff of it, so it counts toward NewPartRun and sets no new-part baseline (SCENARIOS OC-87, OC-88).
func (r *Reviewer) scope(req Request, head string, rd reading) (Request, reading) {
	req.full = r.texts.unfinished(req, rd.kind == model.ReviewNewPart)
	req.ownScope = rd.kind == model.ReviewNewPart || rd.fallback != ""
	if diffOnly(req, head) {
		rd.kind, rd.since = model.ReviewFixDiff, req.Since
	}
	return req, rd
}

// diffOnly reports whether the run is told to review only `git diff <req.Since>..<head>` against the ledger (OC-24).
func diffOnly(req Request, head string) bool {
	return openLedger(req.Ledger) && !req.full && !req.ownScope && shaPattern.MatchString(req.Since) &&
		req.Since != head
}

// tries runs the skill and reads its comment, once more with CorrectionNote and a new marker when there is no comment
// of its own or it has no verdict (SCENARIOS OC-82).
func (r *Reviewer) tries(ctx context.Context, req Request, pr forge.PR, wt string, before []forge.Comment,
	ev evidence, rd reading) (Result, firstAnswer, error) {
	res := Result{HeadSHA: pr.HeadSHA, Files: ev.files, Screenshots: ev.shots, Description: Fingerprint(pr),
		Facts: ev.facts, Kind: rd.kind, Since: rd.since, Fallback: rd.fallback, Decisions: DecisionsKey(pr.Body),
		Base: pr.BaseBranch, MergeBase: ev.mergeBase}
	base := Prompt(r.cfg.Skill, pr) + ev.text + rd.note
	base += deltaNote(req, pr.HeadSHA) + blockersOnly(req.Round)
	login, first, err := r.recall(ctx, req, pr.HeadSHA, before)
	if err != nil {
		return res, first, err
	}
	note := first.note()
	var unread error
	last := before
	for try := 1; ; try++ {
		mark := newMarker()
		prompt := base + mark.note() + note
		out, err := r.rt.Run(ctx, headless.Spec{
			Model: r.cfg.Model, Prompt: prompt, Dir: wt, AllowedTools: AllowedTools, Timeout: r.cfg.Timeout, Env: req.env(),
		})
		res.Usage = addUsage(res.Usage, out.Usage)
		if err != nil {
			return res, first, runError(req, mark.redact(err))
		}
		after, err := r.readAfter(ctx, req, pr.HeadSHA, last, login)
		if err != nil {
			return res, first, err
		}
		first = holdUnmarked(ctx, req, pr.HeadSHA, first, unmarkedComments(last, after, login, mark))
		last = after
		posted := ownComments(before, after, login, mark)
		if len(posted) == 0 && try == MaxTries {
			if unread == nil {
				unread = fmt.Errorf("%w: %s %d on %s posted or edited no comment as %s with the marker of its run; check "+
					"that gh is authenticated for the review run", ErrNoComment, r.cfg.Skill, req.Number, req.Repo, login)
			}
			return res, first, triesError(req, try, unread)
		}
		if len(posted) == 0 {
			note = noCommentCorrection() + first.note()
			continue
		}
		err = r.accept(ctx, req, posted, ev, first, &res)
		if err == nil {
			return res, first, nil
		}
		first = readFirsts(ctx, req, pr.HeadSHA, first, posted)
		var ue unreadableError
		if try == MaxTries || !errors.As(err, &ue) {
			return res, first, triesError(req, try, err)
		}
		unread = err
		note = correction(ue.reason) + first.note()
	}
}

func triesError(req Request, try int, err error) error {
	return fmt.Errorf("review of %s#%d after %d tries: %w", req.Repo, req.Number, try, err)
}

// accept reads the verdict from the run's one comment into res and keeps its text; an unreadableError gets a retry.
func (r *Reviewer) accept(ctx context.Context, req Request, posted []forge.Comment, ev evidence, first firstAnswer,
	res *Result) error {
	if len(posted) > 1 {
		return unreadableError{reason: fmt.Sprintf(reasonManyComments, len(posted))}
	}
	body := posted[0].Body
	verdict, text, err := Parse(body)
	if err != nil {
		return err
	}
	logPreamble(ctx, req, body)
	if res.Findings, err = ParseFindings(body); err != nil {
		return err
	}
	if res.Blockers, err = readBlockers(ctx, req, body, verdict, first); err != nil {
		return err
	}
	if verdict == NotReady && first.unparsed {
		own := heldIDs([]model.Blocker{noBlockerNamed(cmp.Or(first.url, posted[0].URL))}, req.Ledger, res.HeadSHA,
			first.url, first.text)
		res.Blockers = append(res.Blockers, own...)
	}
	if req.full {
		inFixDiff(res.Blockers)
	}
	if err := uninspected(body, ev.files); err != nil {
		return err
	}
	if err := unreported(body, ev.shots); err != nil {
		return err
	}
	if v, bl := unspecified(verdict, res.Blockers, ev.undocumented); v != verdict {
		verdict, res.Blockers = v, bl
		own := bl[len(bl)-1]
		res.Own, res.OwnMissing = &own, ev.undocumented
		res.StatusText = oneLine(own.Summary, DescriptionLimit)
		add := " " + oneLine(blockerLine(own), TextLimit/2)
		text = oneLine(text, TextLimit-len([]rune(add))) + add
		body = BlockerComment(own, ev.undocumented)
	}
	if err := r.texts.keep(req.Project, req.Number, kept{Head: res.HeadSHA, Body: body}); err != nil {
		return err
	}
	res.Verdict, res.CommentURL, res.Text = verdict, posted[0].URL, oneLine(text, TextLimit)
	return nil
}

func runError(req Request, err error) error {
	var exit *runtime.ExitError
	if errors.As(err, &exit) && strings.Contains(exit.StderrTail, sudoMarker) {
		return fmt.Errorf("%w: review of %s#%d: reviews run without a password; remove the sudo call from the "+
			"review skill or give it a NOPASSWD sudoers line: %w", ErrSudoPassword, req.Repo, req.Number, err)
	}
	return fmt.Errorf("review of %s#%d: %w", req.Repo, req.Number, err)
}
