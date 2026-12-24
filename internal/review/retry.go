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
	RetryBlockersHeld    = "review: the correction retry must answer the first answer's open blockers"
	RetryBlockersRefused = "review: the correction retry dropped blockers of the first answer; the review is unreadable"
	RetryBlockersMinor   = "review: the correction retry made blockers without a kind minor"
	RetryBlockersIgnored = "review: the correction retry named blockers the first answer did not have open; they are not taken over"
)

// heldBlockers returns every blocker of an unreadable first answer when one of them stands, else none. They stay the
// record: the retry only settles them. A block that does not parse holds none: its blockers have no ID to compare.
func heldBlockers(ctx context.Context, req Request, body string) []model.Blocker {
	blockers, err := ParseBlockers(body, false)
	if err != nil {
		return nil
	}
	standing := standingOf(blockers)
	if len(standing) == 0 {
		return nil
	}
	slog.WarnContext(ctx, RetryBlockersHeld, retryAttrs(req, describe(standing))...)
	return blockers
}

// stands reports whether b makes a review not ready.
func stands(b model.Blocker) bool { return b.Open() && b.Class != model.BlockerFollowUp }

// opened returns b as an open blocker when a first answer set it minor, which only a correction may do.
func opened(b model.Blocker) model.Blocker {
	if b.Status == model.BlockerMinor {
		b.Status = model.BlockerOpen
	}
	return b
}

// standingOf returns the blockers that make a review not ready, those a first answer set minor too.
func standingOf(blockers []model.Blocker) []model.Blocker {
	var out []model.Blocker
	for _, b := range blockers {
		if b = opened(b); stands(b) {
			out = append(out, b)
		}
	}
	return out
}

// mayTurnMinor returns the IDs of the held blockers the retry may downgrade: those without a kind, but no critical and
// no security one.
func mayTurnMinor(held, ledger []model.Blocker) []string {
	ids := withoutKind(held, ledger)
	return slices.DeleteFunc(ids, func(id string) bool {
		return slices.ContainsFunc(held, func(b model.Blocker) bool { return b.ID == id && protected(b) })
	})
}

// protected reports whether b is critical or names security, also in a misspelled impact.
func protected(b model.Blocker) bool {
	return b.Class == model.BlockerCritical || namesSecurity(b.Impact)
}

// namesSecurity reports whether the impact is security or a misspelling that contains it.
func namesSecurity(i model.BlockerImpact) bool {
	return strings.Contains(strings.ToLower(string(i)), string(model.ImpactSecurity))
}

// toMinor reports whether answer a makes held blocker h minor: it says so, names no security or critical problem and
// is about the same finding.
func toMinor(a, h model.Blocker, held []model.Blocker) bool {
	return a.Status == model.BlockerMinor && !protected(a) && sameFinding(a, h, held)
}

// sameFinding reports whether a names the finding of held blocker h: it has h's summary or evidence, and more of h's
// than of any other held blocker's, so two IDs cannot swap their findings.
func sameFinding(a, h model.Blocker, held []model.Blocker) bool {
	own := likeness(a, h)
	return own > 0 && !slices.ContainsFunc(held, func(o model.Blocker) bool {
		return o.ID != h.ID && likeness(a, o) >= own
	})
}

// likeness counts which of summary and evidence are the same in a and b.
func likeness(a, b model.Blocker) int {
	n := 0
	if strings.TrimSpace(a.Summary) == strings.TrimSpace(b.Summary) {
		n++
	}
	if strings.TrimSpace(a.Evidence) == strings.TrimSpace(b.Evidence) {
		n++
	}
	return n
}

// heldNote gives the retry every held blocker that stands and says how each may be answered; none adds nothing.
func heldNote(held, ledger []model.Blocker) string {
	standing := standingOf(held)
	if len(standing) == 0 {
		return ""
	}
	raw, err := json.Marshal(standing)
	if err != nil {
		raw = []byte(strings.Join(describe(standing), "\n"))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\nYour first answer blocked on %v, given below. List every one of them in the `%s` block again, "+
		"with the same id and as an open blocker; a critical one stays critical. An answer that leaves one out, or sets "+
		"it done or follow-up, is unreadable. fanind keeps the blockers as you first gave them and reads only a missing "+
		"`impact` from this answer; a new blocker is not taken over.\n", idsOf(standing), BlockersFence)
	if ids := mayTurnMinor(held, ledger); len(ids) > 0 {
		fmt.Fprintf(&b, "Only for %v: when no kind of the blocking rule fits, keep the entry in the block with "+
			"`\"status\": \"%s\"`, its summary and evidence copied unchanged, and name the finding in the comment. It then "+
			"does not block.\n", ids, model.BlockerMinor)
	}
	fmt.Fprintf(&b, "Blockers of your first answer:\n%s\n", cut(string(raw), EarlierLimit))
	return b.String()
}

// settleHeld returns the blockers of a review. Without held ones they are the answer's. Otherwise they are the held
// ones: the answer only supplies a missing kind or makes a blocker without one minor, which takes it out. A standing
// held blocker the answer does not settle is ErrUnreadable and logged, as is a ready verdict next to an open blocker.
func settleHeld(ctx context.Context, req Request, verdict Verdict, held, answer []model.Blocker) ([]model.Blocker, error) {
	allowed := mayTurnMinor(held, req.Ledger)
	noKind := withoutKind(standingOf(held), req.Ledger)
	kept := []model.Blocker{}
	var minor []string
	var lost []model.Blocker
	for _, first := range held {
		h := opened(first)
		if !stands(h) {
			kept = append(kept, h)
			continue
		}
		i := slices.IndexFunc(answer, func(a model.Blocker) bool { return a.ID == h.ID })
		switch {
		case i < 0:
			lost = append(lost, h)
		case slices.Contains(allowed, h.ID) && toMinor(answer[i], h, held):
			minor = append(minor, h.ID)
		case !keeps(answer[i], h, slices.Contains(noKind, h.ID)):
			lost = append(lost, h)
		default:
			if slices.Contains(noKind, h.ID) && answer[i].Impact.Blocks() {
				h.Impact = answer[i].Impact
			}
			kept = append(kept, h)
		}
	}
	if len(lost) > 0 {
		names := describe(lost)
		slog.WarnContext(ctx, RetryBlockersRefused, retryAttrs(req, names)...)
		return nil, unreadableError{reason: fmt.Sprintf("drops blockers of the first answer without an allowed answer to "+
			"each: %s", strings.Join(names, "; "))}
	}
	if stray := strayMinor(allowed, answer); len(stray) > 0 {
		return nil, unreadableError{reason: fmt.Sprintf("sets the blockers %v to status %q, which only a correction may "+
			"do; want one of %v", stray, model.BlockerMinor, model.AllBlockerStatuses)}
	}
	if len(held) == 0 {
		return answer, nil
	}
	if verdict == Ready && slices.ContainsFunc(answer, stands) {
		return nil, unreadableError{reason: "is Ready with an open must-fix, critical, owner-decision or description blocker"}
	}
	if len(minor) > 0 {
		slog.WarnContext(ctx, RetryBlockersMinor, retryAttrs(req, minor)...)
	}
	if added := notTaken(held, answer); len(added) > 0 {
		slog.WarnContext(ctx, RetryBlockersIgnored, retryAttrs(req, describe(added))...)
	}
	return kept, nil
}

// strayMinor returns the IDs the answer sets minor without being allowed to.
func strayMinor(allowed []string, answer []model.Blocker) []string {
	var ids []string
	for _, a := range answer {
		if a.Status == model.BlockerMinor && !slices.Contains(allowed, a.ID) {
			ids = append(ids, a.ID)
		}
	}
	return ids
}

// keeps reports whether answer a leaves held blocker h standing: open, critical when h is, and with the security kind
// when h has no valid kind but names security.
func keeps(a, h model.Blocker, noKind bool) bool {
	return stands(a) && (h.Class != model.BlockerCritical || a.Class == model.BlockerCritical) &&
		(!noKind || !namesSecurity(h.Impact) || a.Impact == model.ImpactSecurity)
}

// notTaken returns the standing blockers of the answer that the first answer did not have as standing.
func notTaken(held, answer []model.Blocker) []model.Blocker {
	ids := idsOf(standingOf(held))
	return slices.DeleteFunc(slices.Clone(answer), func(a model.Blocker) bool {
		return !stands(a) || slices.Contains(ids, a.ID)
	})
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

// changed returns the newest comment that the run posted or edited.
func changed(before, after []forge.Comment) (forge.Comment, bool) {
	seen := make(map[int64]string, len(before))
	for _, c := range before {
		seen[c.ID] = c.Body
	}
	for i := len(after) - 1; i >= 0; i-- {
		if body, ok := seen[after[i].ID]; !ok || body != after[i].Body {
			return after[i], true
		}
	}
	return forge.Comment{}, false
}
