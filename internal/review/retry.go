package review

import (
	"context"
	"encoding/json"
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
)

// firstAnswer is what the correction retry of an unreadable answer builds on; the zero value is no earlier answer.
type firstAnswer struct {
	// blockers are all blockers the answer listed.
	blockers []model.Blocker
	// unparsed is true for an answer that is not ready and whose blocker block does not parse: something blocked, but
	// nothing says what.
	unparsed bool
}

// readFirsts returns what the retry builds on when the comments of the first try gave no verdict: the blockers
// of all of them.
func readFirsts(ctx context.Context, req Request, comments []forge.Comment) firstAnswer {
	var out firstAnswer
	for _, c := range comments {
		one := readFirst(ctx, req, c.Body)
		out = firstAnswer{blockers: out.merge(ctx, req, one.blockers), unparsed: out.unparsed || one.unparsed}
	}
	return out
}

// readFirst returns the blockers of an unreadable first answer and logs the ones that stand.
func readFirst(ctx context.Context, req Request, body string) firstAnswer {
	blockers, err := ParseBlockers(body, false)
	if err != nil {
		verdict, _, verr := Parse(body)
		return firstAnswer{unparsed: verr != nil || verdict != Ready}
	}
	if standing := standingOf(blockers); len(standing) > 0 {
		slog.WarnContext(ctx, RetryBlockersHeld, retryAttrs(req, describe(standing))...)
	}
	return firstAnswer{blockers: blockers}
}

// stands reports whether b makes a review not ready.
func stands(b model.Blocker) bool { return b.Open() && b.Class != model.BlockerFollowUp }

// standingOf returns the blockers that make a review not ready.
func standingOf(blockers []model.Blocker) []model.Blocker {
	return slices.DeleteFunc(slices.Clone(blockers), func(b model.Blocker) bool { return !stands(b) })
}

// note tells the retry what its answer can change; an answer that held nothing adds nothing.
func (f firstAnswer) note() string {
	if f.unparsed {
		return fmt.Sprintf("\nYour first answer was not ready and its `%s` block does not parse. List every blocker of it "+
			"again; a ready verdict now is unreadable.\n", BlockersFence)
	}
	standing := standingOf(f.blockers)
	if len(standing) == 0 {
		return ""
	}
	raw, err := json.Marshal(standing)
	if err != nil {
		raw = []byte(strings.Join(describe(standing), "\n"))
	}
	return fmt.Sprintf("\nYour first answer blocked on %v, given below. This answer can only add to it: give a blocker "+
		"without a valid `impact` its kind, make one stronger (a stronger `class`, `in_fix_diff`, `rule_quote`), or list a "+
		"further blocker with its kind. The blockers below stay open and at least as strong as first given, whatever this "+
		"answer says; none becomes minor, done or a follow-up, and none is dropped. So list each again and keep the verdict `%s`. If no kind fits one, leave its `impact` out: this review is then unreadable, and the "+
		"next full review can call the finding minor.\nBlockers of your first answer:\n%s\n",
		idsOf(standing), NotReady, cut(string(raw), EarlierLimit))
}

// merge returns the blockers of the first answer with those of the retry added. A blocker in both answers is in no
// field weaker than either answer has it.
func (f firstAnswer) merge(ctx context.Context, req Request, retry []model.Blocker) []model.Blocker {
	if len(f.blockers) == 0 {
		return retry
	}
	out := slices.Clone(f.blockers)
	var kept []model.Blocker
	for i, first := range out {
		at := slices.IndexFunc(retry, func(r model.Blocker) bool { return r.ID == first.ID })
		if stands(first) && (at < 0 || !stands(retry[at])) {
			kept = append(kept, first)
		}
		if at >= 0 {
			out[i] = strongest(first, retry[at])
		}
	}
	if len(kept) > 0 {
		slog.WarnContext(ctx, RetryBlockersKept, retryAttrs(req, describe(kept))...)
	}
	for _, r := range retry {
		if !slices.ContainsFunc(f.blockers, func(b model.Blocker) bool { return b.ID == r.ID }) {
			out = append(out, r)
		}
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
