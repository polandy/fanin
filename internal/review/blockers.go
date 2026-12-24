package review

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// BlockersFence is the info string of the fenced block that lists a review's blockers as a JSON array (OC-23).
const BlockersFence = "fanin-blockers"

var (
	blockersOpen = regexp.MustCompile("^\\s*```" + BlockersFence + "\\s*$")
	blockerID    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)
)

// blockersInstruction tells a run the blocker block's shape and the owner's rule on late findings (OC-23, OC-25).
var blockersInstruction = fmt.Sprintf("Before the verdict line, add one fenced block labelled `%s` with a JSON array "+
	"of every blocker, each `{\"id\": <stable id such as B1, kept in later rounds>, \"class\": one of %v, "+
	"\"impact\": one of %v, \"summary\": <one line>, \"evidence\": <file:line, a quoted project rule or a concrete failure>, "+
	"\"acceptance\": <what makes it done>, \"status\": one of %v}`; `[]` when there are none. "+
	"Classes: must-fix is a defect the worker fixes; follow-up is a real defect outside this PR, which does not block; "+
	"owner-decision needs the owner; critical is security, data loss or access control. "+
	"`impact` is required on a follow-up: wrong-behaviour is wrong behaviour for users, data-loss is loss of data, "+
	"security is a security hole. fanin queues a task for a follow-up with an impact and none without one. Give any "+
	"other blocker its impact too when it has one, and leave the field out when none fits. "+
	"A nit, a wording or comment change, a refactoring wish, a missing nice-to-have test or a doc polish is never a "+
	"blocker of any class: name it in the prose of the verdict or leave it out. A small thing the worker can still do "+
	"in this PR goes there as well, without blocking. "+
	"The verdict is Not ready exactly when a must-fix, critical, owner-decision or description blocker is open.\n",
	BlockersFence, model.AllBlockerClasses, model.AllBlockerImpacts, model.AllBlockerStatuses)

// lateInstruction is the owner's rule for a blocker a delta review raises.
const lateInstruction = "A new blocker is allowed only if it lies in the fix diff (set `\"in_fix_diff\": true`), " +
	"is critical, or quotes a written project rule (set `\"rule_quote\"` to the quote); any other real defect is " +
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
		"critical, owner-decision or description blocker. Leave out every note that does not block. The one "+
		"exception is a real defect outside this PR: put it into the `%s` block as class follow-up with its impact (one "+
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
// open ledger blocker must be named, and the verdict is Not ready exactly when a must-fix, critical or
// owner-decision blocker is open.
func checkLedger(verdict Verdict, blockers, ledger []model.Blocker) error {
	named := map[string]bool{}
	standing := false
	for _, b := range blockers {
		named[b.ID] = true
		if b.Open() && b.Class != model.BlockerFollowUp {
			standing = true
		}
	}
	var missing []string
	for _, b := range ledger {
		if b.Open() && !named[b.ID] {
			missing = append(missing, b.ID)
		}
	}
	switch {
	case len(missing) > 0:
		return unreadableError{reason: fmt.Sprintf("leaves the open ledger blockers %v out of its blocker block; set "+
			"each done or open", missing)}
	case verdict == NotReady && !standing:
		return unreadableError{reason: "is Not ready without an open must-fix, critical, owner-decision or description blocker " +
			"that has an id"}
	case verdict == Ready && standing:
		return unreadableError{reason: "is Ready with an open must-fix, critical, owner-decision or description blocker"}
	}
	return nil
}

// openLedger reports whether the ledger has an open blocker.
func openLedger(ledger []model.Blocker) bool {
	return slices.ContainsFunc(ledger, model.Blocker.Open)
}

// deltaNote tells the run to review the diff since the last review against the ledger: the owner's late-finding
// rule applies and each open blocker is set done or open (OC-24); a ledger without open blockers adds nothing.
func deltaNote(ledger []model.Blocker, since, head string) string {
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
	if shaPattern.MatchString(since) && since != head {
		fmt.Fprintf(&b, "Review the diff since the last review, `git diff %s..%s`, not the whole PR. ", since, head)
	}
	b.WriteString("List every ledger blocker in your `" + BlockersFence + "` block with the same id and set it done or " +
		"open against its acceptance criterion; do not reword or reclassify it, but give its evidence as it stands on the " +
		"current head, naming only commits of that head.\n")
	b.WriteString(lateInstruction)
	fmt.Fprintf(&b, "Blocker ledger:\n%s\n", cut(string(raw), EarlierLimit))
	return b.String()
}

// readBlockers parses the blockers of a comment with verdict and checks them against the ledger the review was given.
func readBlockers(body string, verdict Verdict, ledger []model.Blocker) ([]model.Blocker, error) {
	blockers, err := ParseBlockers(body, verdict == NotReady || openLedger(ledger))
	if err != nil || blockers == nil {
		return blockers, err
	}
	return blockers, checkLedger(verdict, blockers, ledger)
}

// Waiver is one owner decision on the task: a question and the owner's answer.
type Waiver struct {
	Question string
	Answer   string
}
