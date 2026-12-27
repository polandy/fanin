package review_test

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
)

// strengthOfClass orders the classes by what settles an open blocker: nothing is needed, the owner's word, an edit of
// the PR text, a fix, a fix the arbiter cannot waive.
var strengthOfClass = map[model.BlockerClass]int{
	model.BlockerFollowUp:      0,
	model.BlockerOwnerDecision: 1,
	model.BlockerDescription:   2,
	model.BlockerMustFix:       3,
	model.BlockerCritical:      4,
}

// strengthOfImpact is 0 for no kind of the blocking rule, 1 for one that blocks and 2 for one that also queues a task.
func strengthOfImpact(i model.BlockerImpact) int {
	switch {
	case i.Valid():
		return 2
	case i.Blocks():
		return 1
	}
	return 0
}

// noStrength is the comparison of a field that decides nothing: text, or a value fanind sets itself.
func noStrength(_, _ model.Blocker) bool { return false }

// weakerThan says for each field of a blocker whether got is weaker in it than given, one answer of the reviewer.
var weakerThan = map[string]func(got, given model.Blocker) bool{
	"ID":    func(got, given model.Blocker) bool { return got.ID != given.ID },
	"Class": func(got, given model.Blocker) bool { return strengthOfClass[got.Class] < strengthOfClass[given.Class] },
	"Impact": func(got, given model.Blocker) bool {
		return strengthOfImpact(got.Impact) < strengthOfImpact(given.Impact)
	},
	"Status":     func(got, given model.Blocker) bool { return given.Open() && !got.Open() },
	"InFixDiff":  func(got, given model.Blocker) bool { return given.InFixDiff && !got.InFixDiff },
	"RuleQuote":  func(got, given model.Blocker) bool { return given.RuleQuote != "" && got.RuleQuote == "" },
	"Summary":    noStrength,
	"Evidence":   noStrength,
	"Acceptance": noStrength,
	"Head":       noStrength,
	"Round":      noStrength,
	"Fanind":     noStrength,
}

// weakerFields returns the fields in which got is weaker than given.
func weakerFields(got, given model.Blocker) []string {
	var weaker []string
	for name, is := range weakerThan {
		if is(got, given) {
			weaker = append(weaker, name)
		}
	}
	slices.Sort(weaker)
	return weaker
}

// lateStrength is how strongly b stands in the ledger when a round after the first raises it; 0 is not at all.
func lateStrength(b model.Blocker) int {
	l := ledger.Apply(nil, model.BlockerProgress{Rounds: 1}, []model.Blocker{b}).Ledger[0]
	if !l.Open() {
		return 0
	}
	return 1 + strengthOfClass[l.Class]
}

// withoutFindings returns the review body without its findings block, which makes it unreadable.
func withoutFindings(body string) string {
	return strings.Replace(body, "```"+review.FindingsFence, "```other", 1)
}

// answersFor returns the JSON of a blocker for every class, status, kind strength and late-finding field, with text
// in its summary, evidence and acceptance; %s stands for the id.
func answersFor(text string) []string {
	var all []string
	for _, class := range model.AllBlockerClasses {
		for _, status := range model.AllBlockerStatuses {
			for _, impact := range []string{"", "data_loss", string(model.ImpactWeakenedGuard), string(model.ImpactSecurity)} {
				for _, late := range []string{"", `,"in_fix_diff":true`, `,"rule_quote":"never do this"`,
					`,"in_fix_diff":true,"rule_quote":"never do this"`} {
					all = append(all, `{"id":"%s","class":"`+string(class)+`","status":"`+string(status)+`","impact":"`+impact+
						`","summary":"`+text+`","evidence":"`+text+`","acceptance":"`+text+`"`+late+"}")
				}
			}
		}
	}
	return all
}

// TestCorrectionRetryRaisesLateBlockerOC73 covers SCENARIOS OC-73: what admits a late blocker counts when only the
// correction retry says it.
func TestCorrectionRetryRaisesLateBlockerOC73(t *testing.T) {
	req := request()
	req.Ledger = []model.Blocker{wantMustFix}
	req.Ledger[0].Status = model.BlockerDone
	first := openOf("B7", model.BlockerMustFix, rawSecurity)
	for name, second := range map[string]string{
		"in_fix_diff": withField(first, `"in_fix_diff":true`),
		"rule_quote":  withField(first, `"rule_quote":"never do this"`),
		"critical":    openOf("B7", model.BlockerCritical, rawSecurity),
	} {
		t.Run("OC-73_"+name+"_of_the_retry_keeps_a_late_blocker_blocking", func(t *testing.T) {
			got, _, err := runReview(t, req, withoutFindings(withBlockers("["+first+"]", kindNotReady)),
				withBlockers("["+second+"]", kindNotReady))
			if err != nil || got.Verdict != review.NotReady {
				t.Fatalf("Review = %+v, %v; want not ready", got, err)
			}
			out := ledger.Apply(req.Ledger, model.BlockerProgress{Rounds: 1}, got.Blockers)
			if len(out.Demoted) != 0 || len(out.Ledger) != 2 || !out.Ledger[1].Class.Blocking() {
				t.Errorf("Demoted = %v, ledger = %+v; want B7 blocking", out.Demoted, out.Ledger)
			}
		})
	}
}

// TestCorrectionRetryIsNeverWeakerThanEitherOC73 covers SCENARIOS OC-73: for every pair of answers on one blocker the
// merged one is in no field weaker than either, and neither is what the ledger makes of it.
func TestCorrectionRetryIsNeverWeakerThanEitherOC73(t *testing.T) {
	captureLog(t)
	for _, f := range reflect.VisibleFields(reflect.TypeFor[model.Blocker]()) {
		if weakerThan[f.Name] == nil {
			t.Errorf("model.Blocker.%s has no comparison in weakerThan; say when it is weaker and merge it in strongest", f.Name)
		}
	}
	for _, c := range model.AllBlockerClasses {
		if _, ok := strengthOfClass[c]; !ok {
			t.Errorf("class %s has no place in strengthOfClass; rank it here and in classStrength", c)
		}
	}
	firsts, retries := answersFor("first"), answersFor("retry")
	anchor := openOf("B0", model.BlockerMustFix, rawWrong)
	req := request()
	// a blocker the ledger knows needs no kind, so every pair is readable
	for i := range retries {
		known := wantMustFix
		known.ID, known.Status = fmt.Sprintf("P%d", i), model.BlockerDone
		req.Ledger = append(req.Ledger, known)
	}
	for _, f := range firsts {
		one, two := []string{anchor}, []string{anchor}
		for i, r := range retries {
			one = append(one, fmt.Sprintf(f, req.Ledger[i].ID))
			two = append(two, fmt.Sprintf(r, req.Ledger[i].ID))
		}
		body := withoutFindings(withBlockers("["+strings.Join(one, ",")+"]", kindNotReady))
		second := withBlockers("["+strings.Join(two, ",")+"]", kindNotReady)
		given, err := review.ParseBlockers(body, true)
		if err != nil {
			t.Fatalf("ParseBlockers: %v", err)
		}
		again, err := review.ParseBlockers(second, true)
		if err != nil {
			t.Fatalf("ParseBlockers: %v", err)
		}
		got, _, err := runReview(t, req, body, second)
		if err != nil || len(got.Blockers) != len(given) {
			t.Fatalf("Review = %d blockers, %v; want %d", len(got.Blockers), err, len(given))
		}
		for i, b := range got.Blockers {
			text := false
			for _, a := range []model.Blocker{given[i], again[i]} {
				if weaker := weakerFields(b, a); len(weaker) > 0 {
					t.Errorf("first %+v, retry %+v: got %+v, weaker in %v", given[i], again[i], b, weaker)
				}
				if lateStrength(b) < lateStrength(a) {
					t.Errorf("first %+v, retry %+v: got %+v, weaker in the ledger", given[i], again[i], b)
				}
				text = text || a.Open() == b.Open() && a.Summary == b.Summary && a.Evidence == b.Evidence &&
					a.Acceptance == b.Acceptance
			}
			if !text {
				t.Errorf("first %+v, retry %+v: got %+v; want the text of an answer with that status", given[i], again[i], b)
			}
			if t.Failed() {
				return
			}
		}
	}
}
