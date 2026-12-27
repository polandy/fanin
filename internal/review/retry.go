package review

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// The log messages of the correction retry (SCENARIOS OC-73).
const (
	RetryBlockersHeld = "review: the correction retry cannot close the first answer's open blockers"
	RetryBlockersKept = "review: the correction retry left out or closed blockers of the first answer; they stay open"
	// UnmarkedHeld is logged for a comment of the review login without the run's marker that holds the PR back.
	UnmarkedHeld = "review: a not ready comment of the review login lacks the run's marker; it only holds the PR back"
)

// firstAnswer is what the correction retry of an unreadable answer builds on; the zero value is no earlier answer.
type firstAnswer struct {
	// blockers are all blockers the answer listed.
	blockers []model.Blocker
	// unparsed is true for an answer that is not ready without a readable blocker: something blocked, but nothing says
	// what.
	unparsed bool
	// notReady is true when an answer said not ready, and url is the first comment that holds the PR back.
	notReady bool
	url      string
	// text is what the comments that hold the PR back say; it tells one objection without a blocker from another.
	text string
}

// holds reports whether something of a not ready answer stands, so that the head must not pass (SCENARIOS OC-85).
func (f firstAnswer) holds() bool { return f.notReady || len(standingOf(f.blockers)) > 0 }

// readFirsts adds to first what the retry builds on when comments gave no verdict: the blockers of all of them. Of
// more than one with the run's marker any may be a copy, so they only hold the PR back.
func readFirsts(ctx context.Context, req Request, head string, first firstAnswer,
	comments []forge.Comment) firstAnswer {
	for _, c := range comments {
		one := readFirst(c)
		if standing := standingOf(one.blockers); len(standing) > 0 {
			slog.WarnContext(ctx, RetryBlockersHeld, retryAttrs(req, describe(standing))...)
		}
		if len(comments) > 1 {
			one = one.untrusted(req, head, c.URL)
		}
		first = first.add(one)
	}
	return first
}

// holdUnmarked adds to first what comments of the review login without the run's marker hold against the PR: their
// standing blockers, or a verdict that is not a readable Ready. Nothing in them lets the PR pass (SCENARIOS OC-82).
func holdUnmarked(ctx context.Context, req Request, head string, first firstAnswer,
	comments []forge.Comment) firstAnswer {
	for _, c := range comments {
		one := readUnmarked(c).untrusted(req, head, c.URL)
		if one.unparsed || len(one.blockers) > 0 {
			slog.WarnContext(ctx, UnmarkedHeld, append(retryAttrs(req, describe(one.blockers)), "comment", c.URL)...)
		}
		first = first.add(one)
	}
	return first
}

// onlyHolds returns what f of a comment that may not be the run's own holds against the PR: its standing blockers, as
// in the fix diff, so that the ledger turns none into a follow-up task (SCENARIOS OC-82).
func (f firstAnswer) onlyHolds() firstAnswer {
	f.blockers = standingOf(f.blockers)
	inFixDiff(f.blockers)
	return f
}

// untrusted is onlyHolds of the comment at url on head, with blockers that no earlier acceptance covers (SCENARIOS
// OC-85).
func (f firstAnswer) untrusted(req Request, head, url string) firstAnswer {
	f.blockers = reopened(f.blockers, req.Ledger)
	f = f.onlyHolds()
	f.blockers = coveredIDs(f.blockers, req.Ledger, head, url)
	if len(f.blockers) > 0 {
		f.unparsed, f.url = false, url
	}
	return f
}

// inFixDiff marks blockers as in the fix diff, so that the ledger turns none into a follow-up.
func inFixDiff(blockers []model.Blocker) {
	for i := range blockers {
		blockers[i].InFixDiff = true
	}
}

// add returns f with what the comment behind one holds.
func (f firstAnswer) add(one firstAnswer) firstAnswer {
	return firstAnswer{blockers: f.join(one.blockers), unparsed: f.unparsed || one.unparsed,
		notReady: f.notReady || one.notReady, url: cmp.Or(f.url, one.url), text: f.text + one.text}
}

// readFirst returns the blockers of an unreadable first answer, or that it was not ready without naming one.
func readFirst(c forge.Comment) firstAnswer {
	f := firstAnswer{notReady: saysNotReady(c.Body)}
	blockers, err := ParseBlockers(c.Body, false)
	if err != nil {
		verdict, _, verr := Parse(c.Body)
		f.unparsed = verr != nil || verdict != Ready
	} else {
		f.blockers, f.unparsed = blockers, f.notReady && len(standingOf(blockers)) == 0
	}
	if f.holds() {
		f.url, f.text = c.URL, c.Body
	}
	return f
}

// readUnmarked is readFirst of a comment that nothing says is the run's own: with the review header, everything but a
// readable Ready is not ready, and so is a blocker block that cannot be read (SCENARIOS OC-82).
func readUnmarked(c forge.Comment) firstAnswer {
	f := readFirst(c)
	verdict, _, err := Parse(c.Body)
	_, blockErr := ParseBlockers(c.Body, false)
	if blockErr == nil && (errors.Is(err, errNoHeader) || err == nil && verdict == Ready) {
		return f
	}
	f.notReady, f.url, f.text = true, c.URL, c.Body
	f.unparsed = f.unparsed || len(standingOf(f.blockers)) == 0
	return f
}

// stands reports whether b makes a review not ready.
func stands(b model.Blocker) bool { return b.Open() && b.Class != model.BlockerFollowUp }

// standingOf returns the blockers that make a review not ready.
func standingOf(blockers []model.Blocker) []model.Blocker {
	return slices.DeleteFunc(slices.Clone(blockers), func(b model.Blocker) bool { return !stands(b) })
}

// note tells the retry what its answer can change; an answer that held nothing adds nothing.
func (f firstAnswer) note() string {
	var unparsed string
	if f.unparsed {
		unparsed = fmt.Sprintf("\nYour first answer was not ready and has no `%s` block with an "+
			"open blocker that says why. List every blocker of it again; a ready verdict now is unreadable.\n", BlockersFence)
	}
	standing := standingOf(f.blockers)
	if len(standing) == 0 {
		return unparsed
	}
	raw, err := json.Marshal(standing)
	if err != nil {
		raw = []byte(strings.Join(describe(standing), "\n"))
	}
	return unparsed + fmt.Sprintf("\nYour first answer blocked on %v, given below. This answer can only add to it: give "+
		"a blocker "+
		"without a valid `impact` its kind, make one stronger (a stronger `class`, `in_fix_diff`, `rule_quote`), or list a "+
		"further blocker with its kind. The blockers below stay open and at least as strong as first given, whatever this "+
		"answer says; none becomes minor, done or a follow-up, and none is dropped. "+
		"So list each again and keep the verdict `%s`. If no kind fits one, leave its `impact` out: fanind then "+
		"posts not ready itself, and the next full review, on a new head, can call the finding minor.\n"+
		"Blockers of your first answer:\n%s\n",
		idsOf(standing), NotReady, cut(string(raw), EarlierLimit))
}

// merge returns the blockers of the first answer with those of the retry added, and logs the ones the retry would
// have dropped.
func (f firstAnswer) merge(ctx context.Context, req Request, retry []model.Blocker) []model.Blocker {
	kept := slices.DeleteFunc(standingOf(f.blockers), func(first model.Blocker) bool {
		return slices.ContainsFunc(retry, func(r model.Blocker) bool { return r.ID == first.ID && stands(r) })
	})
	if len(kept) > 0 {
		slog.WarnContext(ctx, RetryBlockersKept, retryAttrs(req, describe(kept))...)
	}
	return f.join(retry)
}

// join returns the blockers of both answers. A blocker in both is in no field weaker than either answer has it.
func (f firstAnswer) join(more []model.Blocker) []model.Blocker {
	if len(f.blockers) == 0 {
		return more
	}
	out := slices.Clone(f.blockers)
	for _, m := range more {
		if at := slices.IndexFunc(out, func(b model.Blocker) bool { return b.ID == m.ID }); at >= 0 {
			out[at] = strongest(out[at], m)
			continue
		}
		out = append(out, m)
	}
	return out
}

// classStrength lists the classes from weak to strong, by what settles an open blocker: nothing is needed, the owner's
// word, an edit of the PR text, a fix, a fix the arbiter cannot waive.
var classStrength = []model.BlockerClass{model.BlockerFollowUp, model.BlockerOwnerDecision, model.BlockerDescription,
	model.BlockerMustFix, model.BlockerCritical}

// impactStrength ranks a kind: one that blocks and queues a task, one that only blocks, none.
func impactStrength(i model.BlockerImpact) int {
	switch {
	case i.Valid():
		return 2
	case i.Blocks():
		return 1
	}
	return 0
}

// strongest merges two answers on one blocker so that no field is weaker than in either. The text and, between equally
// strong values, the value come from the first answer, or from the retry when only the retry has the blocker standing
// or open.
func strongest(first, retry model.Blocker) model.Blocker {
	out, other := first, retry
	if !stands(first) && stands(retry) || !first.Open() && retry.Open() {
		out, other = retry, first
	}
	if slices.Index(classStrength, other.Class) > slices.Index(classStrength, out.Class) {
		out.Class = other.Class
	}
	if impactStrength(other.Impact) > impactStrength(out.Impact) {
		out.Impact = other.Impact
	}
	out.InFixDiff = out.InFixDiff || other.InFixDiff
	if out.RuleQuote == "" {
		out.RuleQuote = other.RuleQuote
	}
	return out
}

// idsOf returns the IDs of the blockers.
func idsOf(blockers []model.Blocker) []string {
	ids := make([]string, len(blockers))
	for i, b := range blockers {
		ids[i] = b.ID
	}
	return ids
}

// describe returns one line per blocker: its ID, class, impact and summary.
func describe(blockers []model.Blocker) []string {
	lines := make([]string, len(blockers))
	for i, b := range blockers {
		impact := string(b.Impact)
		if impact == "" {
			impact = "no impact"
		}
		lines[i] = oneLine(fmt.Sprintf("%s (%s, %s): %s", b.ID, b.Class, impact, b.Summary), DescriptionLimit)
	}
	return lines
}

// retryAttrs are the log attributes of the blockers a correction retry is about.
func retryAttrs(req Request, blockers []string) []any {
	return []any{"project", req.Project, "task_id", req.TaskID, "run_id", req.RunID, "pr", req.Number, "blockers", blockers}
}
