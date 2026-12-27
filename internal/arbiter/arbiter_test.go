package arbiter

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

const (
	baseMain  = "main"
	modelOpus = "opus"
)

func blocker(id string, class model.BlockerClass) model.Blocker {
	return model.Blocker{ID: id, Class: class, Summary: "fix " + id, Evidence: "x.go:1", Acceptance: "done " + id,
		Status: model.BlockerOpen}
}

func fenced(body string) string { return "ruling:\n```" + Fence + "\n" + body + "\n```\n" }

// see SCENARIOS OC-31
func TestParseAuthority(t *testing.T) {
	for _, c := range []struct {
		in   string
		want Authority
		err  bool
	}{
		{"", AuthorityRecommend, false},
		{"recommend", AuthorityRecommend, false},
		{"decide", AuthorityDecide, false},
		{"always", "", true},
	} {
		t.Run("OC-31_authority_"+c.in, func(t *testing.T) {
			got, err := ParseAuthority(c.in)
			if (err != nil) != c.err || got != c.want {
				t.Errorf("ParseAuthority(%q) = %q, %v; want %q, error %v", c.in, got, err, c.want, c.err)
			}
			if c.err && !errors.Is(err, ErrUnknownAuthority) {
				t.Errorf("error %v is not ErrUnknownAuthority", err)
			}
		})
	}
}

// see SCENARIOS OC-31
func TestParseAndCheck(t *testing.T) {
	ledger := []model.Blocker{blocker("B1", model.BlockerMustFix), blocker("B2", model.BlockerCritical)}
	good := `{"independent": true, "rulings": [
		{"id": "B1", "verdict": "downgraded", "reason": "style only"},
		{"id": "B2", "verdict": "confirmed", "acceptance": "TestB2 passes", "reason": "data loss"}]}`
	t.Run("OC-31_a_ruling_block_parses_and_checks", func(t *testing.T) {
		r, err := Parse(fenced(good))
		if err != nil {
			t.Fatal(err)
		}
		if !r.Independent || len(r.Rulings) != 2 || r.Rulings[1].Acceptance != "TestB2 passes" {
			t.Errorf("parsed = %+v", r)
		}
		if err := Check(r, ledger); err != nil {
			t.Errorf("Check: %v", err)
		}
	})
	for _, c := range []struct {
		name, text string
		want       error
	}{
		{"no_block", "I rule: all confirmed.", ErrUnreadable},
		{"bad_json", fenced("{"), ErrUnreadable},
		{"unknown_verdict", fenced(`{"rulings":[{"id":"B1","verdict":"ready"}]}`), ErrUnreadable},
	} {
		t.Run("OC-31_unparsable_"+c.name, func(t *testing.T) {
			if _, err := Parse(c.text); !errors.Is(err, c.want) {
				t.Errorf("Parse error = %v, want %v", err, c.want)
			}
		})
	}
	for _, c := range []struct {
		name string
		r    Result
		want error
	}{
		{"critical_is_never_downgraded", Result{Rulings: []Ruling{
			{ID: "B1", Verdict: VerdictConfirmed, Acceptance: "t"}, {ID: "B2", Verdict: VerdictDowngraded}}},
			ErrCriticalDowngrade},
		{"every_open_blocker_needs_a_ruling", Result{Rulings: []Ruling{
			{ID: "B2", Verdict: VerdictConfirmed, Acceptance: "t"}}}, ErrUnruled},
		{"confirmed_needs_an_acceptance_test", Result{Rulings: []Ruling{
			{ID: "B1", Verdict: VerdictConfirmed}, {ID: "B2", Verdict: VerdictConfirmed, Acceptance: "t"}}},
			ErrNoAcceptance},
		{"unknown_blocker", Result{Rulings: []Ruling{
			{ID: "B1", Verdict: VerdictOwnerDecision}, {ID: "B2", Verdict: VerdictConfirmed, Acceptance: "t"},
			{ID: "B9", Verdict: VerdictOwnerDecision}}}, ErrUnknownBlocker},
	} {
		t.Run("OC-31_"+c.name, func(t *testing.T) {
			if err := Check(c.r, ledger); !errors.Is(err, c.want) {
				t.Errorf("Check error = %v, want %v", err, c.want)
			}
		})
	}
}

// see SCENARIOS OC-32
func TestApply(t *testing.T) {
	ledger := []model.Blocker{blocker("B1", model.BlockerMustFix), blocker("B2", model.BlockerMustFix),
		blocker("B3", model.BlockerMustFix)}
	r := Result{Rulings: []Ruling{
		{ID: "B1", Verdict: VerdictConfirmed, Acceptance: "TestB1 passes"},
		{ID: "B2", Verdict: VerdictDowngraded, Reason: "nit"},
		{ID: "B3", Verdict: VerdictOwnerDecision, Reason: "taste"}}}
	t.Run("OC-32_recommend_changes_no_class_and_downgrades_nothing", func(t *testing.T) {
		a := Apply(AuthorityRecommend, ledger, r)
		if len(a.Downgraded) != 0 {
			t.Errorf("downgraded = %v, want none", a.Downgraded)
		}
		for i, b := range a.Ledger {
			if b.Class != model.BlockerMustFix || b.Status != model.BlockerOpen {
				t.Errorf("blocker %d = %+v, want an open must-fix", i, b)
			}
		}
		if got := a.Ledger[0].Acceptance; got != "TestB1 passes" {
			t.Errorf("B1 acceptance = %q, want the arbiter's", got)
		}
		if got := ids(a.Ask); !cmp.Equal(got, []string{"B2", "B3"}) {
			t.Errorf("rulings for the owner = %v, want the downgrade as a recommendation and B3", got)
		}
	})
	t.Run("OC-32_decide_downgrades_a_non_critical_blocker_and_never_sets_one_done", func(t *testing.T) {
		a := Apply(AuthorityDecide, ledger, r)
		if len(a.Downgraded) != 1 || a.Downgraded[0].ID != "B2" || a.Downgraded[0].Class != model.BlockerFollowUp {
			t.Fatalf("downgraded = %+v, want B2 as follow-up", a.Downgraded)
		}
		if a.Ledger[1].Class != model.BlockerFollowUp {
			t.Errorf("B2 class = %s, want follow-up", a.Ledger[1].Class)
		}
		for _, b := range a.Ledger {
			if b.Status != model.BlockerOpen {
				t.Errorf("blocker %s status = %s; the arbiter never sets one done", b.ID, b.Status)
			}
		}
		if got := ids(a.Ask); !cmp.Equal(got, []string{"B3"}) {
			t.Errorf("rulings for the owner = %v, want B3 only", got)
		}
		if ledger[1].Class != model.BlockerMustFix {
			t.Error("Apply changed its input ledger")
		}
	})
	t.Run("OC-32_a_downgrade_keeps_the_reviewers_impact", func(t *testing.T) {
		b := blocker("B1", model.BlockerMustFix)
		b.Impact = model.ImpactDataLoss
		a := Apply(AuthorityDecide, []model.Blocker{b}, Result{Rulings: []Ruling{{ID: "B1", Verdict: VerdictDowngraded}}})
		if len(a.Downgraded) != 1 || a.Downgraded[0].Impact != model.ImpactDataLoss {
			t.Errorf("downgraded = %+v, want B1 with its impact", a.Downgraded)
		}
	})
	t.Run("OC-32_decide_still_keeps_a_critical_blocker", func(t *testing.T) {
		crit := []model.Blocker{blocker("C1", model.BlockerCritical)}
		a := Apply(AuthorityDecide, crit, Result{Rulings: []Ruling{{ID: "C1", Verdict: VerdictDowngraded}}})
		if len(a.Downgraded) != 0 || a.Ledger[0].Class != model.BlockerCritical {
			t.Errorf("critical blocker after a downgrade ruling = %+v, downgraded %v", a.Ledger[0], a.Downgraded)
		}
	})
	t.Run("VF-67_decide_keeps_fanind's_own_blockers", func(t *testing.T) {
		fm := review.FeatureMapBlocker(".claude/skills/verify-web/features", []string{"ui.md"},
			fmt.Errorf("%w: ui.md key paths: 22 entries", featuremap.ErrInvalid), "3d993e4d0a1b")
		spec := blocker(model.BlockerDecisionSpec, model.BlockerMustFix)
		down := Result{Rulings: []Ruling{{ID: fm.ID, Verdict: VerdictDowngraded}, {ID: spec.ID, Verdict: VerdictDowngraded}}}
		if err := Check(down, []model.Blocker{fm, spec}); !errors.Is(err, ErrCriticalDowngrade) {
			t.Errorf("Check = %v, want %v", err, ErrCriticalDowngrade)
		}
		a := Apply(AuthorityDecide, []model.Blocker{fm, spec}, down)
		if len(a.Downgraded) != 0 || a.Ledger[0].Class != model.BlockerMustFix || a.Ledger[1].Class != model.BlockerMustFix {
			t.Errorf("fanind's blockers after a downgrade ruling = %+v, downgraded %v", a.Ledger, a.Downgraded)
		}
	})
}

func ids(l []Ruling) []string {
	var out []string
	for _, r := range l {
		out = append(out, r.ID)
	}
	return out
}

// see SCENARIOS OC-33
func TestLadder(t *testing.T) {
	for _, c := range []struct {
		name string
		s    State
		want Rung
	}{
		{"first_ruling_hands_to_a_fresh_worker", State{Rulings: 1, RunsLeft: true}, RungFreshWorker},
		{"first_ruling_without_runs_parks", State{Rulings: 1}, RungPark},
		{"second_ruling_splits_independent_parts", State{Rulings: 2, Independent: true, OpenBlocking: 2, RunsLeft: true}, RungSplit},
		{"second_ruling_with_one_part_parks", State{Rulings: 2, Independent: true, OpenBlocking: 1, RunsLeft: true}, RungPark},
		{"second_ruling_with_dependent_parts_parks", State{Rulings: 2, OpenBlocking: 3, RunsLeft: true}, RungPark},
		{"third_ruling_parks", State{Rulings: 3, Independent: true, OpenBlocking: 3, RunsLeft: true}, RungPark},
	} {
		t.Run("OC-33_"+c.name, func(t *testing.T) {
			if got := Next(c.s); got != c.want {
				t.Errorf("Next(%+v) = %s, want %s", c.s, got, c.want)
			}
		})
	}
}

// see SCENARIOS OC-34
func TestDisputed(t *testing.T) {
	ledger := []model.Blocker{blocker("B1", model.BlockerMustFix), blocker("B2", model.BlockerMustFix),
		blocker("B3", model.BlockerFollowUp)}
	claim := "B1: done in abc\nB2: disputed: the rule does not apply here\nB3: disputed: not mine\nB9: disputed: x"
	if diff := cmp.Diff([]string{"B2"}, Disputed(claim, ledger)); diff != "" {
		t.Errorf("OC-34 disputed blockers (-want +got):\n%s", diff)
	}
}

// see SCENARIOS OC-31
func TestPrompt(t *testing.T) {
	p := Prompt(Input{Task: "task a1: add the thing", Base: baseMain, Claim: "B2: disputed: it is fine",
		Ledger: []model.Blocker{blocker("B2", model.BlockerMustFix)}})
	for _, want := range []string{"task a1: add the thing", "git diff origin/main...HEAD", "B2", "x.go:1", "done B2",
		"B2: disputed: it is fine", "never downgrade a critical", Fence} {
		if !strings.Contains(p, want) {
			t.Errorf("OC-31 prompt lacks %q:\n%s", want, p)
		}
	}
}

type fakeRunner struct {
	cmd runtime.Cmd
	out string
	err error
}

func (f *fakeRunner) Run(_ context.Context, c runtime.Cmd) (runtime.Result, error) {
	f.cmd = c
	return runtime.Result{Stdout: []byte(f.out)}, f.err
}

// see SCENARIOS OC-31
func TestRule(t *testing.T) {
	ledger := []model.Blocker{blocker("B1", model.BlockerMustFix)}
	answer := `{"is_error":false,"result":"` + strings.ReplaceAll(strings.ReplaceAll(
		fenced(`{"rulings":[{"id":"B1","verdict":"confirmed","acceptance":"TestB1"}]}`), "\n", `\n`), "\"", `\"`) +
		`","usage":{"input_tokens":3,"output_tokens":4}}`
	t.Run("OC-31_the_arbiter_runs_headless_on_its_model_and_its_ruling_is_checked", func(t *testing.T) {
		f := &fakeRunner{out: answer}
		a := New(headless.New(f))
		got, _, err := a.Rule(t.Context(), Config{Model: modelOpus, Timeout: time.Minute}, "/wt",
			Input{Task: "t", Base: baseMain, Ledger: ledger})
		if err != nil {
			t.Fatal(err)
		}
		if got.Rulings[0].Verdict != VerdictConfirmed {
			t.Errorf("ruling = %+v", got)
		}
		if argv := strings.Join(f.cmd.Argv, " "); !strings.Contains(argv, "--model opus") || f.cmd.Dir != "/wt" {
			t.Errorf("run = %v in %s, want model opus in /wt", f.cmd.Argv, f.cmd.Dir)
		}
	})
	t.Run("OC-31_an_unchecked_ruling_is_an_error_not_a_verdict", func(t *testing.T) {
		f := &fakeRunner{out: answer}
		_, _, err := New(headless.New(f)).Rule(t.Context(), Config{Model: modelOpus, Timeout: time.Minute}, "/wt",
			Input{Task: "t", Base: baseMain, Ledger: []model.Blocker{blocker("B1", model.BlockerMustFix),
				blocker("B2", model.BlockerMustFix)}})
		if !errors.Is(err, ErrUnruled) {
			t.Errorf("error = %v, want ErrUnruled", err)
		}
	})
	t.Run("OC-31_a_failed_run_is_an_error", func(t *testing.T) {
		boom := errors.New("boom")
		_, _, err := New(headless.New(&fakeRunner{err: boom})).Rule(t.Context(),
			Config{Model: modelOpus, Timeout: time.Minute}, "/wt", Input{Task: "t", Base: baseMain, Ledger: ledger})
		if !errors.Is(err, boom) {
			t.Errorf("error = %v, want the run's error", err)
		}
	})
}

// see SCENARIOS OC-73
func TestPromptBlockingRuleOC73(t *testing.T) {
	guard, old := blocker("B1", model.BlockerMustFix), blocker("B2", model.BlockerMustFix)
	guard.Impact = model.ImpactWeakenedGuard
	p := Prompt(Input{Task: "t", Base: baseMain, Ledger: []model.Blocker{guard, old}})
	for _, want := range []string{prompt.BlockingRule, "impact " + string(model.ImpactWeakenedGuard), "impact " + noImpact} {
		if !strings.Contains(p, want) {
			t.Errorf("OC-73: prompt lacks %q:\n%s", want, p)
		}
	}
}
