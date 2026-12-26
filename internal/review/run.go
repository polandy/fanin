package review

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
)

// run runs the skill and reads its comment, once more with CorrectionNote and a new marker when there is no comment
// of its own or it has no verdict (SCENARIOS OC-82).
func (r *Reviewer) run(ctx context.Context, req Request, pr forge.PR, wt string, before []forge.Comment,
	ev evidence, inc *earlier) (Result, error) {
	res := Result{HeadSHA: pr.HeadSHA, Files: ev.files, Screenshots: ev.shots, Description: Fingerprint(pr),
		Facts: ev.facts}
	base := Prompt(r.cfg.Skill, pr) + ev.text
	if inc != nil {
		res.Since, base = inc.head, base+incrementalNote(inc, pr.HeadSHA)
	}
	base += deltaNote(req.Ledger, req.Since, pr.HeadSHA) + blockersOnly(req.Round)
	login, err := r.login(ctx, req)
	if err != nil {
		return res, err
	}
	var first firstAnswer
	var note string
	var unread error
	for try := 1; ; try++ {
		mark := newMarker()
		prompt := base + mark.note() + note
		out, err := r.rt.Run(ctx, headless.Spec{
			Model: r.cfg.Model, Prompt: prompt, Dir: wt, AllowedTools: AllowedTools, Timeout: r.cfg.Timeout, Env: req.env(),
		})
		res.Usage = addUsage(res.Usage, out.Usage)
		if err != nil {
			return res, runError(req, mark.redact(err))
		}
		after, err := r.commentsAfter(ctx, req)
		if err != nil {
			return res, fmt.Errorf("review: comments of %s#%d after the run: %w", req.Repo, req.Number, err)
		}
		posted := ownComments(before, after, login, mark)
		if len(posted) == 0 && try == MaxTries {
			if unread != nil {
				return res, fmt.Errorf("review of %s#%d after %d tries: %w", req.Repo, req.Number, try, unread)
			}
			return res, fmt.Errorf("%w: %s %d on %s posted or edited no comment as %s with the marker of its run in %d "+
				"tries; check that gh is authenticated for the review run", ErrNoComment, r.cfg.Skill, req.Number,
				req.Repo, login, try)
		}
		if len(posted) == 0 {
			note = noCommentCorrection()
			continue
		}
		body := posted[0].Body
		verdict, text, err := Parse(body)
		if len(posted) > 1 {
			err = unreadableError{reason: fmt.Sprintf(reasonManyComments, len(posted))}
		}
		if err == nil {
			logPreamble(ctx, req, body)
			res.Findings, err = ParseFindings(body)
		}
		if err == nil {
			res.Blockers, err = readBlockers(ctx, req, body, verdict, first)
		}
		if err == nil {
			err = uninspected(body, ev.files)
		}
		if err == nil {
			err = unreported(body, ev.shots)
		}
		if err == nil {
			if v, bl := unspecified(verdict, res.Blockers, ev.undocumented); v != verdict {
				verdict, res.Blockers = v, bl
				raised := bl[len(bl)-1]
				res.Own, res.OwnMissing = &raised, ev.undocumented
				res.StatusText = oneLine(raised.Summary, DescriptionLimit)
				add := " " + oneLine(blockerLine(raised), TextLimit/2)
				text = oneLine(text, TextLimit-len([]rune(add))) + add
			}
		}
		if err == nil {
			own := body
			if res.Own != nil {
				own = BlockerComment(*res.Own, res.OwnMissing)
			}
			err = r.texts.keep(req.Project, req.Number, pr.HeadSHA, own)
		}
		if err == nil {
			res.Verdict, res.CommentURL, res.Text = verdict, posted[0].URL, oneLine(text, TextLimit)
			return res, nil
		}
		var ue unreadableError
		if try == MaxTries || !errors.As(err, &ue) {
			return res, fmt.Errorf("review of %s#%d after %d tries: %w", req.Repo, req.Number, try, err)
		}
		bodies := make([]string, len(posted))
		for i, c := range posted {
			bodies[i] = c.Body
		}
		unread, first = err, readFirsts(ctx, req, bodies)
		note = correction(ue.reason) + first.note()
	}
}

func runError(req Request, err error) error {
	var exit *runtime.ExitError
	if errors.As(err, &exit) && strings.Contains(exit.StderrTail, sudoMarker) {
		return fmt.Errorf("%w: review of %s#%d: reviews run without a password; remove the sudo call from the "+
			"review skill or give it a NOPASSWD sudoers line: %w", ErrSudoPassword, req.Repo, req.Number, err)
	}
	return fmt.Errorf("review of %s#%d: %w", req.Repo, req.Number, err)
}
