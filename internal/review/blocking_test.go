package review_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	kindNotReady = "Not ready"
	kindReady    = "Ready"
	// sinceFiles is the file list of a fix push that changes only a file the earlier review named.
	sinceFiles = "internal/x.go\n"
)

// openOf is an open blocker of class with the raw JSON impact; an empty impact leaves the field out.
func openOf(id string, class model.BlockerClass, impact string) string {
	if impact != "" {
		impact = `"impact":` + impact + `,`
	}
	return `{"id":"` + id + `","class":"` + string(class) + `",` + impact +
		`"summary":"finding ` + id + `","evidence":"internal/x.go:3","acceptance":"a","status":"open"}`
}

// TestBlockingRulePromptOC73 covers SCENARIOS OC-73: every reviewer reads the one rule and that it wins.
func TestBlockingRulePromptOC73(t *testing.T) {
	pr := forge.PR{Number: 7, HeadSHA: "0a1b2c3", HeadBranch: "fix/rule", BaseBranch: baseBranch}
	prompts := map[string]string{"claude": review.Prompt("/pr-review", pr), "opencode": review.OCPrompt(pr, "d")}
	for name, p := range prompts {
		t.Run("OC-73_the_"+name+"_prompt_carries_the_rule_once", func(t *testing.T) {
			for _, want := range []string{prompt.BlockingRule, prompt.BlockingRuleWins} {
				if n := strings.Count(p, want); n != 1 {
					t.Errorf("prompt carries the text %d times, want once: %q\n%s", n, want, p)
				}
			}
		})
	}
	t.Run("OC-73_the_correction_note_carries_the_rule", func(t *testing.T) {
		_, rr, err := runReview(t, request(), noIDsBody, withBlockers("["+mustFixJSON+"]", kindNotReady))
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		_, note, ok := strings.Cut(string(rr.Calls()[5].Stdin), review.CorrectionNote)
		if !ok || !strings.Contains(note, prompt.BlockingRule) {
			t.Errorf("correction note lacks the rule: %q", note)
		}
	})
}

// TestBlockingRuleSkillOC73 covers SCENARIOS OC-73: the review skill fanin ships carries the rule word for word.
func TestBlockingRuleSkillOC73(t *testing.T) {
	for _, f := range []string{"shared/claude/pr-review.base.md", ".claude/skills/pr-review/SKILL.md"} {
		t.Run("OC-73_"+filepath.Base(f), func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(f)))
			if err != nil {
				t.Fatalf("read %s: %v", f, err)
			}
			if n := strings.Count(string(raw), prompt.BlockingRule); n != 1 {
				t.Errorf("%s carries prompt.BlockingRule %d times, want once", f, n)
			}
			for _, l := range strings.Split(string(raw), "\n") {
				if strings.Contains(l, "is a blocker") {
					t.Errorf("%s has a blocking rule of its own: %s", f, l)
				}
			}
		})
	}
}

// TestBlockingKindOC73 covers SCENARIOS OC-73: only a blocker of a kind of the rule makes a review not ready.
func TestBlockingKindOC73(t *testing.T) {
	for _, i := range model.AllBlockingImpacts {
		t.Run("OC-73_a_must_fix_of_kind_"+string(i)+"_blocks", func(t *testing.T) {
			got, _, err := runReview(t, request(),
				withBlockers("["+openOf("B1", model.BlockerMustFix, `"`+string(i)+`"`)+"]", kindNotReady))
			if err != nil || got.Verdict != review.NotReady || got.Blockers[0].Impact != i {
				t.Errorf("Review = %+v, %v; want not ready for %s", got, err, i)
			}
		})
	}
	for _, c := range []model.BlockerClass{model.BlockerMustFix, model.BlockerCritical, model.BlockerDescription} {
		for name, impact := range map[string]string{"no": "", "an_unknown": `"style"`, "a_null": "null"} {
			bad := withBlockers("["+openOf("B7", c, impact)+"]", kindNotReady)
			t.Run("OC-73_a_"+string(c)+"_with_"+name+"_kind_is_retried_and_named", func(t *testing.T) {
				got, rr, err := runReview(t, request(), bad,
					withBlockers("["+openOf("B7", c, `"untested-behaviour"`)+"]", kindNotReady))
				if err != nil || got.Verdict != review.NotReady {
					t.Fatalf("Review = %+v, %v; want not ready on the retry", got, err)
				}
				_, note, _ := strings.Cut(string(rr.Calls()[5].Stdin), review.CorrectionNote)
				for _, want := range []string{"B7", "minor", string(model.ImpactUntestedBehaviour)} {
					if !strings.Contains(note, want) {
						t.Errorf("correction note lacks %q: %q", want, note)
					}
				}
			})
			t.Run("OC-73_a_"+string(c)+"_with_"+name+"_kind_twice_is_not_ready", func(t *testing.T) {
				got, _, err := runReview(t, request(), bad, bad)
				if err != nil || got.Verdict != review.NotReady || len(got.Blockers) != 1 || ownIDs(got)[0].ID != "B7" {
					t.Errorf("Review = %+v, %v; want not ready with B7", got, err)
				}
			})
		}
	}
	t.Run("OC-73_one_blocker_without_a_kind_next_to_a_real_one_is_retried", func(t *testing.T) {
		both := withBlockers("["+mustFixJSON+","+openOf("B7", model.BlockerMustFix, "")+"]", kindNotReady)
		got, _, err := runReview(t, request(), both,
			withBlockers("["+openOf("B7", model.BlockerMustFix, rawWrong)+"]", kindNotReady))
		if err != nil || got.Verdict != review.NotReady || len(got.Blockers) != 2 {
			t.Errorf("Review = %+v, %v; want not ready with both", got, err)
		}
	})
	for name, b := range map[string]string{
		"an_owner_decision": openOf("B1", model.BlockerOwnerDecision, ""),
	} {
		t.Run("OC-73_"+name+"_needs_no_kind", func(t *testing.T) {
			got, _, err := runReview(t, request(), withBlockers("["+b+"]", kindNotReady))
			if err != nil || got.Verdict != review.NotReady {
				t.Errorf("Review = %+v, %v; want not ready", got, err)
			}
		})
	}
	// fanind-decision-spec is readable only where fanind asks for it: decisions without their spec (VF-67).
	t.Run("OC-73_faninds_own_decision_blocker_needs_no_kind", func(t *testing.T) {
		body := withBlockers("["+openOf(model.BlockerDecisionSpec, model.BlockerMustFix, "")+"]", kindNotReady)
		r := decisionSetup(t, decisionBody, []string{policyFile}, nil, []forge.Comment{comment(9, body)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil || got.Verdict != review.NotReady {
			t.Errorf("Review = %+v, %v; want not ready", got, err)
		}
		r.rr.Done()
	})
	t.Run("OC-73_a_blocker_of_an_older_ledger_needs_no_kind", func(t *testing.T) {
		old := wantMustFix
		old.Impact = ""
		req := request()
		req.Ledger, req.Since = []model.Blocker{old}, parentSHA
		got, _, err := runReview(t, req, withBlockers("["+openOf(old.ID, model.BlockerMustFix, "")+"]", kindNotReady))
		if err != nil || got.Verdict != review.NotReady {
			t.Errorf("Review = %+v, %v; want not ready with the old blocker", got, err)
		}
	})
	t.Run("OC-73_a_done_blocker_needs_no_kind", func(t *testing.T) {
		done := strings.Replace(openOf("B1", model.BlockerMustFix, ""), `"open"`, `"done"`, 1)
		got, _, err := runReview(t, request(), withBlockers("["+done+"]", kindReady))
		if err != nil || got.Verdict != review.Ready {
			t.Errorf("Review = %+v, %v; want ready", got, err)
		}
	})
}

// TestMinorSectionsOC73 covers SCENARIOS OC-73: the evidence sections call their finding minor.
func TestMinorSectionsOC73(t *testing.T) {
	t.Run("OC-73_a_broken_commit_order_is_minor", func(t *testing.T) {
		sha := strings.Repeat("1", 16)
		p := orderPrompt(t, logOf([]string{srcFile}), packagesArgv(sha, "internal/x/"), showArgv(sha, srcFile),
			trailerArgv)
		wantMinor(t, p, isBroken)
	})
	t.Run("OC-73_a_feature_map_gap_is_minor", func(t *testing.T) {
		r := featureSetup(t, verifySkill, map[string]string{uiName: uiFeature}, "internal/ui/page.go")
		wantMinor(t, featurePrompt(t, r), "Name them in the verdict comment")
	})
	t.Run("OC-73_an_unfetched_screenshot_is_minor_and_stays_named", func(t *testing.T) {
		srv := imageServer(t)
		failure := "screenshot " + srv.URL + "/missing.png: HTTP 404"
		r := newShotSetup(t, srv, shotsBody(srv, "/missing.png"), nil, []forge.Comment{comment(9, shotComment(failure))})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil || got.Verdict != review.Ready {
			t.Fatalf("Review = %+v, %v; want ready with the finding named", got, err)
		}
		p := promptOf(t, r.rr, 0)
		wantMinor(t, p, "did not give an image")
		if !strings.Contains(p, failure) {
			t.Errorf("prompt lacks %q:\n%s", failure, p)
		}
	})
	t.Run("OC-73_an_incremental_review_checks_the_blocking_findings", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(parentsArgv, ownCommit)
		rr.Expect(sinceAncestorArgv, testutil.Reply{})
		rr.Expect(sinceDiffArgv, testutil.Reply{Stdout: sinceFiles})
		scriptRun(rr)
		f := notReadyParent(forge.StatusFailure)
		s := newSetup(rr, f)
		s.texts = keptTexts(t, parentSHA, notReadyBody)
		if _, err := s.reviewer().Review(t.Context(), sinceRequest()); err != nil {
			t.Fatalf("Review: %v", err)
		}
		p := claudePrompt(t, rr)
		for _, want := range []string{"each earlier blocking finding", "unfixed minor finding does not block"} {
			if !strings.Contains(p, want) {
				t.Errorf("prompt lacks %q:\n%s", want, p)
			}
		}
	})
}

// wantMinor checks that the paragraph of p that starts at mark calls its finding minor and no blocker.
func wantMinor(t *testing.T, p, mark string) {
	t.Helper()
	_, rest, ok := strings.Cut(p, mark)
	if !ok {
		t.Fatalf("prompt lacks %q:\n%s", mark, p)
	}
	para, _, _ := strings.Cut(rest, "\n- ")
	para, _, _ = strings.Cut(para, "\n\n")
	if !strings.Contains(para, "minor finding") || strings.Contains(para, "must-fix") ||
		strings.Contains(para, "as a blocker") {
		t.Errorf("section does not call its finding minor: %q", para)
	}
}
