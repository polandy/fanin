package review

import (
	"context"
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
)

// heldBlockers returns the standing blockers of an unreadable first answer, which the retry must answer. A block that
// does not parse holds none: its blockers have no ID to compare.
func heldBlockers(ctx context.Context, req Request, body string) []model.Blocker {
	blockers, err := ParseBlockers(body, false)
	if err != nil {
		return nil
	}
	held := slices.DeleteFunc(blockers, func(b model.Blocker) bool { return !stands(b) })
	if len(held) > 0 {
		slog.WarnContext(ctx, RetryBlockersHeld, retryAttrs(req, describe(held))...)
	}
	return held
}

// stands reports whether b makes a review not ready.
func stands(b model.Blocker) bool { return b.Open() && b.Class != model.BlockerFollowUp }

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
	return b.Class == model.BlockerCritical ||
		strings.Contains(strings.ToLower(string(b.Impact)), string(model.ImpactSecurity))
}

// heldNote names every held blocker for the retry and says how each may be answered; none adds nothing.
func heldNote(held, ledger []model.Blocker) string {
	if len(held) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\nYour first answer blocked on the findings below. List every one of them in the `%s` block again, "+
		"with the same id and as an open blocker; a critical one stays critical. An answer that leaves one out, or sets "+
		"it done or follow-up, is unreadable.\n", BlockersFence)
	for _, l := range describe(held) {
		b.WriteString("- " + l + "\n")
	}
	if ids := mayTurnMinor(held, ledger); len(ids) > 0 {
		fmt.Fprintf(&b, "Only for %v: when no kind of the blocking rule fits, keep the entry in the block with "+
			"`\"status\": \"%s\"` and name the finding in the comment. It then does not block.\n", ids, model.BlockerMinor)
	}
	return b.String()
}

// settleHeld checks the blockers of an answer against those the first answer held and returns them without the ones
// downgraded to minor. A held blocker that is left out, or answered by anything but an open blocker or an allowed
// downgrade, is ErrUnreadable and logged; so is a downgrade of a blocker that was not held.
func settleHeld(ctx context.Context, req Request, held, blockers []model.Blocker) ([]model.Blocker, error) {
	allowed := mayTurnMinor(held, req.Ledger)
	var minor, stray []string
	kept := []model.Blocker{}
	for _, b := range blockers {
		switch {
		case b.Status != model.BlockerMinor:
			kept = append(kept, b)
		case slices.Contains(allowed, b.ID) && !protected(b):
			minor = append(minor, b.ID)
		default:
			stray = append(stray, b.ID)
		}
	}
	lost := slices.DeleteFunc(slices.Clone(held), func(h model.Blocker) bool {
		return slices.Contains(minor, h.ID) || slices.ContainsFunc(kept, func(b model.Blocker) bool {
			return b.ID == h.ID && stands(b) && (h.Class != model.BlockerCritical || b.Class == model.BlockerCritical)
		})
	})
	switch {
	case len(lost) > 0:
		names := describe(lost)
		slog.WarnContext(ctx, RetryBlockersRefused, retryAttrs(req, names)...)
		return nil, unreadableError{reason: fmt.Sprintf("drops blockers of the first answer without an allowed answer to "+
			"each: %s", strings.Join(names, "; "))}
	case len(stray) > 0:
		return nil, unreadableError{reason: fmt.Sprintf("sets the blockers %v to status %q, which only a correction may "+
			"do; want one of %v", stray, model.BlockerMinor, model.AllBlockerStatuses)}
	case len(minor) > 0:
		slog.WarnContext(ctx, RetryBlockersMinor, retryAttrs(req, minor)...)
	}
	return kept, nil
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
