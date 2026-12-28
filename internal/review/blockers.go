package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

// BlockersFence is the info string of the fenced block that lists a review's blockers as a JSON array (OC-23).
const BlockersFence = "fanin-blockers"

var (
	blockersOpen = regexp.MustCompile("^\\s*```" + BlockersFence + "\\s*$")
	blockerID    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)
)

// blockersInstruction tells a run the blocker block's shape and which finding belongs in it (OC-23, OC-73).
var blockersInstruction = fmt.Sprintf("Before the verdict line, add one fenced block labelled `%s` with a JSON array "+
	"of every blocker, each `{\"id\": <stable id such as B1, kept in later rounds>, \"class\": one of %v, "+
	"\"impact\": one of %v, \"summary\": <one line>, \"evidence\": <file:line, a quoted project rule or a concrete failure>, "+
	"\"acceptance\": <what makes it done>, \"status\": one of %v}`; `[]` when there are none. "+
	"Classes: must-fix is a defect the worker fixes; follow-up is a real defect outside this PR, which does not block; "+
	"owner-decision needs the owner; critical is security, data loss or access control. "+
	"`impact` is the kind of the blocking rule below. A must-fix, critical or description blocker needs one; a finding "+
	"that fits none is minor and stays out of this block. A follow-up needs one of %v; fanin queues a task for it "+
	"then and none otherwise. "+
	"The verdict is Not ready exactly when a must-fix, critical, owner-decision or description blocker is open. In the "+
	"`%s` block, severity `%s` is for a finding that blocks, and only for one.\n\n%s\n\n%s\n",
	BlockersFence, model.AllBlockerClasses, model.AllBlockingImpacts, model.AllBlockerStatuses, model.AllBlockerImpacts,
	FindingsFence, model.SeverityBlocker, prompt.BlockingRule, prompt.BlockingRuleWins)

// lateInstruction is the owner's rule for a blocker a delta review raises.
const lateInstruction = "A new blocker is allowed only if the blocking rule names its kind and it lies in the fix " +
	"diff (set `\"in_fix_diff\": true`), is critical, or quotes a written project rule (set `\"rule_quote\"` to the quote); any other real defect is " +
	"class follow-up with its impact, and anything less is left out.\n"

// BlockersOnlyRound is the first review round whose prompt asks for blockers only (OC-48).
const BlockersOnlyRound = 3

// BlockersOnlyNote opens the prompt addition of a review from BlockersOnlyRound on.
const BlockersOnlyNote = "Blockers only:"

// blockersOnly asks a review from BlockersOnlyRound on for blockers alone: a note that does not block is left out,
// except a real defect outside the PR, a follow-up with its impact.
func blockersOnly(round int) string {
	if round < BlockersOnlyRound {
		return ""
	}
	return fmt.Sprintf("\n%s this is review round %d of the PR. Report only what blocks the merge: a must-fix, "+
		"critical, owner-decision or description blocker. Leave out every minor finding, except a line this prompt "+
		"asks you to name in the comment. The one other exception is a real defect outside this PR: put it into the `%s` block as class follow-up with its impact (one "+
		"of %v); it does not make the review Not ready.\n",
		BlockersOnlyNote, round, BlockersFence, model.AllBlockerImpacts)
}

// ParseBlockers returns the blockers of a review comment's one BlockersFence block; `[]` is no blockers. A missing
// block is nil when required is false and ErrUnreadable otherwise; a repeated, unclosed or malformed one, or a
// blocker without a stable ID, a known class and status, evidence or acceptance, is ErrUnreadable (OC-23).
func ParseBlockers(body string, required bool) ([]model.Blocker, error) {
	var raw []string
	open, blocks := false, 0
	for _, l := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		switch {
		case !open && blockersOpen.MatchString(l):
			open = true
			blocks++
		case open && fencePattern.MatchString(l):
			open = false
		case open:
			raw = append(raw, l)
		}
	}
	switch {
	case blocks == 0 && !required:
		return nil, nil
	case blocks == 0:
		return nil, unreadableError{reason: "has no ```" + BlockersFence + " block of blockers with an id each"}
	case blocks > 1:
		return nil, unreadableError{reason: fmt.Sprintf("has %d ```%s blocks, want one", blocks, BlockersFence)}
	case open:
		return nil, unreadableError{reason: "has a ```" + BlockersFence + " block that is never closed"}
	}
	text := strings.Join(raw, "\n")
	if err := checkSchema(schemaBlockers, BlockersFence, text); err != nil && !errors.Is(err, errNotJSON) {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(text)))
	dec.DisallowUnknownFields()
	var list []*model.Blocker
	if err := dec.Decode(&list); err != nil {
		return nil, unreadableError{reason: "has a ```" + BlockersFence + " block that is no JSON list of blockers: " + err.Error()}
	}
	if dec.More() {
		return nil, unreadableError{reason: "has text after the JSON list in its ```" + BlockersFence + " block"}
	}
	out := []model.Blocker{}
	seen := map[string]bool{}
	for i, b := range list {
		if b == nil {
			return nil, unreadableError{reason: fmt.Sprintf("has blocker %d that is null", i)}
		}
		if err := checkBlocker(*b); err != nil {
			return nil, unreadableError{reason: fmt.Sprintf("has blocker %d with %v", i, err)}
		}
		if seen[b.ID] {
			return nil, unreadableError{reason: fmt.Sprintf("has the blocker id %q twice", b.ID)}
		}
		seen[b.ID] = true
		out = append(out, *b)
	}
	return out, nil
}

// checkBlocker says what is wrong with b, or nil.
func checkBlocker(b model.Blocker) error {
	switch {
	case !blockerID.MatchString(b.ID):
		return fmt.Errorf("id %q, want letters, digits, . _ - and at most 32 characters", b.ID)
	case !slices.Contains(model.AllBlockerClasses, b.Class):
		return fmt.Errorf("class %q, want one of %v", b.Class, model.AllBlockerClasses)
	case !slices.Contains(model.AllBlockerStatuses, b.Status):
		return fmt.Errorf("status %q, want one of %v", b.Status, model.AllBlockerStatuses)
	case strings.TrimSpace(b.Summary) == "":
		return fmt.Errorf("no summary")
	case strings.TrimSpace(b.Evidence) == "":
		return fmt.Errorf("no evidence")
	case strings.TrimSpace(b.Acceptance) == "":
		return fmt.Errorf("no acceptance criterion")
	}
	return nil
}

// checkLedger says what is wrong with the blockers of a review of verdict against the ledger it was given: every
// open ledger blocker must be named, a new blocking one needs a kind of the blocking rule, and the verdict is Not
// ready exactly when a must-fix, critical, owner-decision or description blocker is open.
func checkLedger(verdict Verdict, blockers, ledger []model.Blocker) error {
	named := map[string]bool{}
	for _, b := range blockers {
		named[b.ID] = true
	}
	var missing []string
	for _, b := range ledger {
		if b.Open() && !named[b.ID] {
			missing = append(missing, b.ID)
		}
	}
	standing := idsOf(standingOf(blockers))
	noKind := withoutKind(blockers, ledger)
	switch {
	case len(missing) > 0:
		return unreadableError{reason: fmt.Sprintf("leaves the open ledger blockers %v out of its blocker block; set "+
			"each done or open", missing)}
	case len(noKind) > 0:
		return unreadableError{reason: fmt.Sprintf("has the open blockers %v without an `impact` the blocking rule "+
			"names, want one of %v; give each its impact", noKind,
			model.AllBlockingImpacts)}
	case verdict == NotReady && len(standing) == 0:
		return unreadableError{reason: "is Not ready without an open must-fix, critical, owner-decision or description blocker " +
			"that has an id"}
	case verdict == Ready && len(standing) > 0:
		return unreadableError{reason: fmt.Sprintf("is Ready with the open must-fix, critical, owner-decision or "+
			"description blockers %v", standing)}
	}
	return nil
}

// withoutKind returns the IDs of the open blocking blockers whose impact is no kind of the blocking rule (OC-73).
// Exempt are a blocker the ledger already holds, which may predate the rule, and fanind's own decision blocker.
func withoutKind(blockers, ledger []model.Blocker) []string {
	var ids []string
	for _, b := range blockers {
		known := b.ID == model.BlockerDecisionSpec ||
			slices.ContainsFunc(ledger, func(l model.Blocker) bool { return l.ID == b.ID })
		if b.Open() && b.Class.Blocking() && !b.Impact.Blocks() && !known {
			ids = append(ids, b.ID)
		}
	}
	return ids
}

// openLedger reports whether the ledger has an open blocker.
func openLedger(ledger []model.Blocker) bool {
	return slices.ContainsFunc(ledger, model.Blocker.Open)
}

// UnfinishedNote tells a run that builds on no finished review to read the whole PR (SCENARIOS OC-85).
const UnfinishedNote = "No finished review of the last reviewed head is kept, so review the whole PR, not only the " +
	"diff since. "

// deltaNote tells the run to review the diff since the last review against the ledger: the owner's late-finding
// rule applies and each open blocker is set done or open (OC-24); a ledger without open blockers adds nothing. After a
// review that did not finish, or for a whole reading after a skip or a carry, the whole PR is reviewed and the
// late-finding rule is off (OC-85). A reading of its own scope gets no diff sentence (OC-86, OC-87).
func deltaNote(req Request, head string) string {
	ledger, since := req.Ledger, req.Since
	if !openLedger(ledger) {
		return ""
	}
	// the owner settled an accepted blocker; the reviewer neither sees nor reports it
	raw, _ := json.Marshal(slices.DeleteFunc(slices.Clone(ledger), func(b model.Blocker) bool {
		return b.Status == model.BlockerAccepted
	}))
	var b strings.Builder
	b.WriteString("\nDelta review: this is a later round on this PR. The blocker ledger is below. The worker's answer to " +
		"each blocker is in its report above. ")
	switch {
	case req.full:
		b.WriteString(UnfinishedNote)
	case !req.ownScope && shaPattern.MatchString(since) && since != head:
		fmt.Fprintf(&b, "Review the diff since the last review, `git diff %s..%s`, not the whole PR. ", since, head)
	}
	b.WriteString("List every ledger blocker in your `" + BlockersFence + "` block with the same id and set it done or " +
		"open against its acceptance criterion; do not reword or reclassify it, but give its evidence as it stands on the " +
		"current head, naming only commits of that head.\n")
	if !req.full {
		b.WriteString(lateInstruction)
	}
	fmt.Fprintf(&b, "Blocker ledger:\n%s\n", cut(string(raw), EarlierLimit))
	return b.String()
}

// readBlockers parses the blockers of a comment with verdict, adds them to those of the first answer, none on the
// first try, and checks the result against the ledger the review was given.
func readBlockers(ctx context.Context, req Request, body string, verdict Verdict, first firstAnswer) (
	[]model.Blocker, error) {
	required := verdict == NotReady || openLedger(req.Ledger) || slices.ContainsFunc(first.blockers, stands)
	blockers, err := ParseBlockers(body, required)
	if err != nil {
		return nil, err
	}
	if first.unparsed && verdict == Ready {
		return nil, unreadableError{reason: "is Ready after a not ready answer whose blockers could not be read"}
	}
	if blockers = first.merge(ctx, req, blockers); blockers == nil {
		return nil, nil
	}
	return blockers, checkLedger(verdict, blockers, req.Ledger)
}

// Waiver is one owner decision on the task: a question and the owner's answer.
type Waiver struct {
	Question string
	Answer   string
}
