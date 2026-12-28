package review_test

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// The git steps of a review of the new part, which npGit answers by name.
const (
	npSince   = "merge-base --is-ancestor " + parentSHA + " " + headSHA
	npOnBase  = "merge-base --is-ancestor " + baseSHA + " origin/main"
	npChain   = "rev-list --first-parent --parents"
	npStat    = "--numstat -z --format="
	npOwner   = "show origin/main:"
	npOwn     = "diff --numstat"
	npPatch   = "log -p"
	npRemerge = "merge-tree --write-tree"
	npMBOnBas = "merge-base --is-ancestor " + mbSHA + " origin/main"
	carriedMB = "6c6c6c6c6c6c6c6c"
	npCarried = "merge-base --is-ancestor " + carriedMB + " origin/main"
	otherBase = "stack"
	midSHA    = "5a5a5a5a5a5a5a5a"
	npChange  = "+the fixed line"
	ownStat   = "40\t10\tinternal/x.go\x00"
	npDrivers = "config --null --name-only --get-regexp"
	npEmpty   = "hash-object -t tree"
	emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	npWhole   = "merge-base --is-ancestor " + newSHA + " " + parentSHA
	npChainW  = "--parents " + newSHA + ".."
	npOwnW    = mbSHA + " " + parentSHA
	npOwnWN   = mbSHA + " " + newSHA
	npStatW   = "--no-ext-diff " + newSHA + ".."
	ownersTx  = "OWNERS.txt"
)

var npSteps = []string{npDrivers, npEmpty, npWhole, npChainW, npOwnW, npOwnWN, npStatW, npMBOnBas, npCarried, npSince, npOnBase, npChain, npRemerge, npStat, npOwner, npOwn, npPatch}

// npReply is a scripted git answer; a non-zero code is an exit error.
type npReply struct {
	out  string
	code int
}

// npGit answers the steps of the new part and passes every other call on.
type npGit struct {
	runtime.Runner
	replies map[string]npReply
	seen    []string
	calls   []string
}

func (g *npGit) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	call := strings.Join(cmd.Argv, " ")
	for _, step := range npSteps {
		if cmd.Argv[0] != gitBin || !strings.Contains(call, step) {
			continue
		}
		g.seen, g.calls = append(g.seen, step), append(g.calls, call)
		r := g.replies[step]
		if r.code != 0 {
			return runtime.Result{Stdout: []byte(r.out)}, &runtime.ExitError{Argv: cmd.Argv, Code: r.code,
				StderrTail: "fatal: scripted"}
		}
		return runtime.Result{Stdout: []byte(r.out)}, nil
	}
	return g.Runner.Run(ctx, cmd)
}

// newPartGit is a ready head followed by a clean merge of the base and one own commit of four lines.
func newPartGit(rr runtime.Runner) *npGit {
	return &npGit{Runner: rr, replies: map[string]npReply{
		npSince:   {},
		npChain:   {out: headSHA + " " + midSHA + "\n" + midSHA + " " + parentSHA + " " + baseSHA + "\n"},
		npOnBase:  {},
		npStat:    {out: "3\t1\tinternal/x.go\x00"},
		npOwn:     {out: ownStat},
		npOwnW:    {out: ownStat},
		npOwnWN:   {out: ownStat},
		npDrivers: {code: 1},
		npEmpty:   {out: emptyTree + "\n"},
		npChainW: {out: headSHA + " " + midSHA + "\n" + midSHA + " " + parentSHA + " " + baseSHA + "\n" + parentSHA + " " +
			newSHA + "\n"},
		npPatch: {out: "commit " + headSHA + "\n" + npChange + "\n"},
	}}
}

// readyParent is a forge whose last review, on parentSHA, was ready with the comment readyBody.
func readyParent() *fakeForge {
	f := newForge([]forge.Comment{comment(9, readyBody)}, []forge.Comment{comment(9, readyBody), comment(10, readyBody)})
	f.statuses = []forge.Status{{Repo: repo, SHA: parentSHA, Context: gate.ReviewContext, State: forge.StatusSuccess}}
	return f
}

// afterReady is a request whose earlier review of parentSHA was a whole one of a PR without decisions.
func afterReady() review.Request {
	req := sinceRequest()
	req.History = []review.PastReview{{Head: parentSHA, Kind: model.ReviewWhole, Base: baseBranch, MergeBase: mbSHA, Decisions: review.DecisionsKey("")}}
	return req
}

// see SCENARIOS OC-86
func TestReviewNewPartOC86(t *testing.T) {
	rr := testutil.NewRecordingRunner(t)
	scriptOK(rr, testutil.Reply{Stdout: okJSON})
	g := newPartGit(rr)
	s := newSetup(g, readyParent())
	s.texts = keptTexts(t, parentSHA, readyBody)
	got, err := s.reviewer().Review(context.Background(), afterReady())
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	rr.Done()
	if got.Kind != model.ReviewNewPart || got.Since != parentSHA || got.Fallback != "" {
		t.Errorf("Result = %+v, want a review of the new part since %s", got, parentSHA)
	}
	if got.Decisions != review.DecisionsKey("") || got.Base != baseBranch || got.MergeBase != baseSHA {
		t.Errorf("Decisions = %q, base %q, merge base %q; want the key of the PR body, base %s and merge base %s",
			got.Decisions, got.Base, got.MergeBase, baseBranch, baseSHA)
	}
	p := claudePrompt(t, rr)
	for _, want := range []string{review.NewPartHeader, "Head " + headSHA, npChange, "--remerge-diff",
		"does not break what the earlier review relied on"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, incrementalMark) {
		t.Errorf("prompt carries the fix-diff note:\n%s", p)
	}
	if ev := s.events.all(); len(ev) != 1 || !strings.Contains(ev[0].Label, string(model.ReviewNewPart)) {
		t.Errorf("usage = %+v, want one labelled %s", ev, model.ReviewNewPart)
	}
	if !strings.Contains(strings.Join(g.seen, ","), npOnBase) {
		t.Errorf("git steps %v, want the second parent checked against the base", g.seen)
	}

	t.Run("OC-86_after_a_carried_base_merge_the_new_part_builds_on_the_text_of_the_review_that_ran", func(t *testing.T) {
		earlier := strings.Replace(readyBody, "- No findings.", "- "+earlierNote, 1)
		got, p := reviewKept(t, keptTexts(t, newSHA, earlier), func(_ *fakeForge, req *review.Request, _ *npGit,
			_ *review.Config) {
			req.History = []review.PastReview{{Head: newSHA, Kind: model.ReviewWhole, Base: baseBranch, MergeBase: mbSHA, Decisions: review.DecisionsKey("")},
				{Head: parentSHA, Kind: model.ReviewCarried, Earlier: newSHA, Base: baseBranch, MergeBase: mbSHA,
					Decisions: review.DecisionsKey("")}}
		})
		if got.Kind != model.ReviewNewPart || got.Since != parentSHA || got.Fallback != "" {
			t.Errorf("Result kind %q since %q fallback %q, want a review of the new part since the carried %s",
				got.Kind, got.Since, got.Fallback, parentSHA)
		}
		if !strings.Contains(p, earlierNote) {
			t.Errorf("prompt lacks the text of the review that ran:\n%s", p)
		}
	})

	t.Run("OC-86_after_a_carried_base_merge_the_finished_review_that_ran_keeps_the_delta_rules", func(t *testing.T) {
		got, p := reviewKept(t, keptTexts(t, newSHA, readyBody), carriedLedger(nil))
		if got.Kind != model.ReviewNewPart || got.Since != parentSHA {
			t.Fatalf("Result kind %q since %q fallback %q, want a review of the new part", got.Kind, got.Since, got.Fallback)
		}
		for _, want := range []string{review.NewPartHeader, lateRule} {
			if !strings.Contains(p, want) {
				t.Errorf("prompt lacks %q:\n%s", want, p)
			}
		}
		if strings.Contains(p, unfinishedNote) || strings.Contains(p, diffOnly) {
			t.Errorf("prompt reads as after an unfinished review or orders the diff only:\n%s", p)
		}
		for _, b := range got.Blockers {
			if b.InFixDiff {
				t.Errorf("blocker %s is marked in the fix diff, want it as the reviewer set it", b.ID)
			}
		}
	})
}

// carriedLedger is a ready review of newSHA, a carried base merge on parentSHA and an open follow-up in the ledger,
// then edit.
func carriedLedger(edit func(*npGit)) func(*fakeForge, *review.Request, *npGit, *review.Config) {
	return func(f *fakeForge, req *review.Request, g *npGit, _ *review.Config) {
		f.comments[1][1] = comment(10, withBlockers("["+followUpJSON+"]", kindReady))
		req.Ledger = []model.Blocker{{ID: "B2", Class: model.BlockerFollowUp, Summary: "rename",
			Evidence: "CLAUDE.md: names", Acceptance: "renamed", Status: model.BlockerOpen}}
		req.History = []review.PastReview{{Head: newSHA, Kind: model.ReviewWhole, Base: baseBranch, MergeBase: mbSHA, Decisions: review.DecisionsKey("")},
			{Head: parentSHA, Kind: model.ReviewCarried, Earlier: newSHA, Base: baseBranch, MergeBase: mbSHA,
				Decisions: review.DecisionsKey("")}}
		if edit != nil {
			edit(g)
		}
	}
}

// see SCENARIOS OC-87: a skipped head has content of its own that no review read.
func TestReviewNewPartAfterSkipOC87(t *testing.T) {
	ran := review.PastReview{Head: newSHA, Kind: model.ReviewWhole, Base: baseBranch, MergeBase: mbSHA,
		Decisions: review.DecisionsKey("")}
	entry := func(head string, k model.ReviewKind) review.PastReview {
		return review.PastReview{Head: head, Kind: k, Base: baseBranch, MergeBase: mbSHA, Decisions: review.DecisionsKey("")}
	}
	for name, h := range map[string][]review.PastReview{
		"OC-87_a_skipped_since_reads_the_whole_PR": {ran, entry(parentSHA, model.ReviewSkipped)},
		"OC-87_a_skip_before_a_carried_since_reads_the_whole_PR": {ran, entry(midSHA, model.ReviewSkipped),
			carriedFrom(parentSHA, midSHA)},
		"OC-87_a_carry_before_a_skipped_since_reads_the_whole_PR": {ran, carriedFrom(midSHA, newSHA),
			entry(parentSHA, model.ReviewSkipped)},
	} {
		t.Run(name, func(t *testing.T) {
			got, p := reviewKept(t, keptTexts(t, newSHA, readyBody), func(f *fakeForge, req *review.Request,
				g *npGit, cfg *review.Config) {
				carriedLedger(nil)(f, req, g, cfg)
				f.comments[1][1] = comment(10, withBlockers("["+mustFixJSON+","+followUpJSON+"]", kindNotReady))
				req.History = h
			})
			if got.Kind != model.ReviewWhole || got.Fallback != review.FallbackSkipped {
				t.Errorf("Result kind %q fallback %q, want a whole review for %q", got.Kind, got.Fallback,
					review.FallbackSkipped)
			}
			// a whole review after a skip or a carry builds on no review: no late-finding rule (OC-85)
			if strings.Contains(p, lateRule) {
				t.Errorf("prompt carries the late-finding rule:\n%s", p)
			}
			for _, b := range got.Blockers {
				if b.ID == "B1" && !b.InFixDiff {
					t.Errorf("must-fix %s is not in the fix diff, so it could end as a follow-up", b.ID)
				}
			}
		})
	}
	t.Run("OC-86_a_skip_before_the_review_that_ran_is_read", func(t *testing.T) {
		got, _ := reviewAfterReady(t, func(_ *fakeForge, req *review.Request, _ *npGit, _ *review.Config) {
			req.History = []review.PastReview{entry(midSHA, model.ReviewSkipped), entry(parentSHA, model.ReviewWhole)}
		})
		if got.Kind != model.ReviewNewPart {
			t.Errorf("Result kind %q fallback %q, want a review of the new part", got.Kind, got.Fallback)
		}
	})
}

// see SCENARIOS OC-85 and OC-87
func TestReviewScopeAfterCarryOC87(t *testing.T) {
	large := func(g *npGit) {
		g.replies[npStat] = npReply{out: "301\t100\tinternal/x.go\x00"}
		g.replies[npOwn] = npReply{out: "5000\t0\tinternal/x.go\x00"}
	}
	t.Run("OC-87_a_fallback_after_a_carry_is_not_told_to_read_the_diff_only", func(t *testing.T) {
		got, p := reviewKept(t, keptTexts(t, newSHA, readyBody), carriedLedger(large))
		if got.Kind != model.ReviewWhole || got.Fallback != review.FallbackLarge {
			t.Fatalf("Result kind %q fallback %q, want a whole review for %q", got.Kind, got.Fallback,
				review.FallbackLarge)
		}
		if strings.Contains(p, diffOnly) || strings.Contains(p, lateRule) {
			t.Errorf("prompt orders the diff since the last review only or keeps the late-finding rule:\n%s", p)
		}
	})
	t.Run("OC-87_a_fallback_after_a_ready_review_is_not_told_to_read_the_diff_only", func(t *testing.T) {
		got, p := reviewKept(t, keptTexts(t, parentSHA, readyBody), func(f *fakeForge, req *review.Request, g *npGit,
			cfg *review.Config) {
			carriedLedger(large)(f, req, g, cfg)
			req.History = req.History[:1]
			req.History[0].Head = parentSHA
		})
		if got.Kind != model.ReviewWhole || got.Fallback != review.FallbackLarge {
			t.Fatalf("Result kind %q fallback %q, want a whole review for %q", got.Kind, got.Fallback,
				review.FallbackLarge)
		}
		if strings.Contains(p, diffOnly) || strings.Contains(p, unfinishedNote) {
			t.Errorf("prompt orders the diff only or reads as after an unfinished review:\n%s", p)
		}
	})
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"OC-85_a_held_kept_review_is_unfinished", `{"head":"` + newSHA + `","body":"x","held":true}`},
		{"OC-85_an_unreadable_kept_review_is_unfinished", `{broken`},
		{"OC-85_a_kept_review_of_another_head_is_unfinished", `{"head":"` + midSHA + `","body":"x"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captureLog(t)
			got, p := reviewKept(t, rawTexts(t, []byte(tc.raw)), carriedLedger(nil))
			if got.Kind != model.ReviewWhole {
				t.Errorf("Result kind %q, want a whole review", got.Kind)
			}
			if !strings.Contains(p, unfinishedNote) || strings.Contains(p, lateRule) {
				t.Errorf("prompt does not read as after an unfinished review:\n%s", p)
			}
		})
	}
}

// unfinishedNote and lateRule tell a run after an unfinished review from one after a finished one (OC-85).
const (
	unfinishedNote = review.UnfinishedNote
	lateRule       = "A new blocker is allowed only if"
	diffOnly       = "not the whole PR"
)

// earlierNote marks the kept text of the ready review a base merge carried.
const earlierNote = "the review that ran before the carry"

// see SCENARIOS OC-87
func TestReviewNewPartFallbackOC87(t *testing.T) {
	decided := "## Decisions (self)\n\n- took option A\n"
	for _, tc := range []struct {
		name string
		edit func(f *fakeForge, req *review.Request, g *npGit, cfg *review.Config)
		want string
	}{
		{"OC-87_no_record_of_the_earlier_review_reads_the_whole_PR", func(_ *fakeForge, req *review.Request, _ *npGit,
			_ *review.Config) {
			req.History = nil
		}, review.FallbackNoRecord},
		{"OC-87_a_record_without_a_decisions_key_reads_the_whole_PR", func(_ *fakeForge, req *review.Request, _ *npGit,
			_ *review.Config) {
			req.History[0].Decisions = ""
		}, review.FallbackNoRecord},
		{"OC-87_added_decisions_read_the_whole_PR", func(f *fakeForge, _ *review.Request, _ *npGit, _ *review.Config) {
			f.pr.Body = decided
		}, review.FallbackDecisions},
		{"OC-87_a_carried_head_without_a_review_that_ran_reads_the_whole_PR", func(_ *fakeForge, req *review.Request,
			_ *npGit, _ *review.Config) {
			req.History = []review.PastReview{{Head: parentSHA, Kind: model.ReviewSkipped,
				Base: baseBranch, MergeBase: mbSHA, Decisions: review.DecisionsKey("")}}
		}, review.FallbackNoRecord},
		{"OC-87_the_third_review_in_a_row_is_whole", func(_ *fakeForge, req *review.Request, _ *npGit, _ *review.Config) {
			req.History = []review.PastReview{recorded(baseSHA, model.ReviewWhole), recorded(newSHA, model.ReviewNewPart),
				carriedFrom(midSHA, newSHA), recorded(parentSHA, model.ReviewNewPart)}
		}, review.FallbackThird},
		{"OC-87_a_fix_diff_does_not_reset_the_count_to_the_third_review", func(_ *fakeForge, req *review.Request,
			_ *npGit, _ *review.Config) {
			req.History = []review.PastReview{recorded(baseSHA, model.ReviewWhole), recorded(newSHA, model.ReviewNewPart),
				recorded(parentSHA, model.ReviewFixDiff)}
		}, review.FallbackThird},
		{"OC-87_no_whole_review_on_record_reads_the_whole_PR", func(_ *fakeForge, req *review.Request, _ *npGit,
			_ *review.Config) {
			req.History = []review.PastReview{recorded(parentSHA, model.ReviewNewPart)}
		}, review.FallbackNoRecord},
		{"OC-87_a_fix_diff_does_not_launder_another_base_branch", func(_ *fakeForge, req *review.Request, _ *npGit,
			_ *review.Config) {
			whole := recorded(newSHA, model.ReviewWhole)
			whole.Base = otherBase
			req.History = []review.PastReview{whole, recorded(parentSHA, model.ReviewFixDiff)}
		}, review.FallbackBase},
		{"OC-87_a_fix_diff_does_not_launder_other_decisions", func(_ *fakeForge, req *review.Request, _ *npGit,
			_ *review.Config) {
			whole := recorded(newSHA, model.ReviewWhole)
			whole.Decisions = review.DecisionsKey("## Decisions (self)\n\n- took option B\n")
			req.History = []review.PastReview{whole, recorded(parentSHA, model.ReviewFixDiff)}
		}, review.FallbackDecisions},
		{"OC-87_a_merge_base_no_longer_on_the_base_branch_reads_the_whole_PR", func(_ *fakeForge, _ *review.Request,
			g *npGit, _ *review.Config) {
			g.replies[npMBOnBas] = npReply{code: 1}
		}, review.FallbackMergeBase},
		{"OC-87_a_review_without_a_recorded_merge_base_reads_the_whole_PR", func(_ *fakeForge, req *review.Request,
			_ *npGit, _ *review.Config) {
			req.History[0].MergeBase = ""
		}, review.FallbackMergeBase},
		{"OC-87_an_unreadable_merge_base_record_reads_the_whole_PR", func(_ *fakeForge, req *review.Request,
			_ *npGit, _ *review.Config) {
			req.History[0].MergeBase = "--all"
		}, review.FallbackMergeBase},
		{"OC-87_a_merge_with_a_conflict_reads_the_whole_PR", func(_ *fakeForge, _ *review.Request, g *npGit,
			_ *review.Config) {
			g.replies[npRemerge] = npReply{out: baseSHA + "\x00internal/x.go\x00", code: 1}
		}, review.FallbackConflict},
		{"OC-87_a_conflict_whatever_the_diff_counts_reads_the_whole_PR", func(_ *fakeForge, _ *review.Request, g *npGit,
			_ *review.Config) {
			g.replies[npRemerge] = npReply{out: "not a tree\x00", code: 1}
			g.replies[npStat] = npReply{out: "1\t1\tinternal/x.go\x00"}
		}, review.FallbackConflict},
		{"OC-87_a_rewritten_branch_reads_the_whole_PR", func(_ *fakeForge, _ *review.Request, g *npGit, _ *review.Config) {
			g.replies[npSince] = npReply{code: 1}
		}, review.FallbackRewritten},
		{"OC-87_a_merge_of_another_branch_reads_the_whole_PR", func(_ *fakeForge, _ *review.Request, g *npGit,
			_ *review.Config) {
			g.replies[npOnBase] = npReply{code: 1}
		}, review.FallbackNotBase},
		{"OC-87_a_workflow_file_reads_the_whole_PR", statFile("1\t0\t.github/workflows/ci.yml"), review.FallbackGuarded},
		{"OC-87_a_migration_reads_the_whole_PR", statFile("1\t0\tinternal/store/migrations/0042_x.sql"),
			review.FallbackGuarded},
		{"OC-87_a_guard_path_reads_the_whole_PR", func(_ *fakeForge, _ *review.Request, _ *npGit, cfg *review.Config) {
			cfg.GuardPaths = []string{findingPath}
		}, review.FallbackGuarded},
		{"OC-87_an_owner_path_on_the_base_reads_the_whole_PR", func(_ *fakeForge, _ *review.Request, g *npGit,
			cfg *review.Config) {
			cfg.OwnerPathsFile = ownersTx
			g.replies[npOwner] = npReply{out: "# owner\ninternal/*.go\n"}
		}, review.FallbackGuarded},
		{"OC-87_the_owner_list_itself_reads_the_whole_PR", func(_ *fakeForge, _ *review.Request, g *npGit,
			cfg *review.Config) {
			cfg.OwnerPathsFile = ownersTx
			g.replies[npStat] = npReply{out: "1\t0\t" + ownersTx + "\x00"}
		}, review.FallbackGuarded},
		{"OC-87_over_400_changed_lines_read_the_whole_PR", func(_ *fakeForge, _ *review.Request, g *npGit,
			_ *review.Config) {
			g.replies[npStat] = npReply{out: "301\t100\tinternal/x.go\x00"}
			g.replies[npOwn] = npReply{out: "5000\t0\tinternal/x.go\x00"}
		}, review.FallbackLarge},
		{"OC-87_over_half_of_the_PR_reads_the_whole_PR", func(_ *fakeForge, _ *review.Request, g *npGit,
			_ *review.Config) {
			g.replies[npStat] = npReply{out: "20\t6\tinternal/x.go\x00"}
			g.replies[npOwn] = npReply{out: ownStat}
		}, review.FallbackShare},
		{"OC-87_a_binary_file_of_unknown_size_reads_the_whole_PR", statFile("-\t-\tlogo.png"), review.FallbackBinary},
		{"OC-87_another_base_branch_reads_the_whole_PR", func(_ *fakeForge, req *review.Request, _ *npGit,
			_ *review.Config) {
			req.History[0].Base = otherBase
		}, review.FallbackBase},
		{"OC-87_a_review_without_a_recorded_base_reads_the_whole_PR", func(_ *fakeForge, req *review.Request, _ *npGit,
			_ *review.Config) {
			req.History[0].Base = ""
		}, review.FallbackBase},
		{"OC-87_nothing_new_reads_the_whole_PR", func(_ *fakeForge, _ *review.Request, g *npGit, _ *review.Config) {
			g.replies[npStat] = npReply{out: "\n"}
		}, review.FallbackEmpty},
		{"OC-87_an_octopus_merge_reads_the_whole_PR", chain(headSHA + " " + parentSHA + " " + baseSHA + " " + midSHA),
			review.FallbackGit},
		{"OC-87_a_chain_that_misses_the_reviewed_head_reads_the_whole_PR", chain(headSHA + " " + midSHA),
			review.FallbackGit},
		{"OC-87_a_chain_that_does_not_start_at_the_head_reads_the_whole_PR", chain(midSHA + " " + parentSHA),
			review.FallbackGit},
		{"OC-87_a_broken_chain_reads_the_whole_PR", chain(headSHA + " " + midSHA + "\n" + newSHA + " " + parentSHA),
			review.FallbackGit},
		{"OC-87_an_unreadable_chain_reads_the_whole_PR", chain("not a sha"), review.FallbackGit},
		{"OC-87_an_empty_chain_reads_the_whole_PR", chain(""), review.FallbackGit},
		{"OC-87_unreadable_numbers_read_the_whole_PR", statFile("x\ty\tinternal/x.go"), review.FallbackGit},
		{"OC-87_a_numstat_record_without_a_path_reads_the_whole_PR", statFile("1\t2"), review.FallbackGit},
		{"OC-87_an_own_diff_of_nothing_reads_the_whole_PR", func(_ *fakeForge, _ *review.Request, g *npGit,
			_ *review.Config) {
			g.replies[npOwn] = npReply{}
		}, review.FallbackGit},
		{"OC-87_an_unreadable_owner_list_reads_the_whole_PR", func(_ *fakeForge, _ *review.Request, g *npGit,
			cfg *review.Config) {
			cfg.OwnerPathsFile = ownersTx
			g.replies[npOwner] = npReply{out: "[other]\n"}
		}, review.FallbackGit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, p := reviewAfterReady(t, tc.edit)
			if got.Kind != model.ReviewWhole || got.Fallback != tc.want || got.Since != "" {
				t.Errorf("Result kind %q fallback %q since %q, want a whole review for %q", got.Kind, got.Fallback,
					got.Since, tc.want)
			}
			if strings.Contains(p, review.NewPartHeader) {
				t.Errorf("prompt is of the new part:\n%s", p)
			}
		})
	}

	for _, tc := range []struct {
		name  string
		texts func(t *testing.T) review.Texts
	}{
		{"OC-87_a_kept_review_that_is_not_ready_reads_the_whole_PR", func(t *testing.T) review.Texts {
			return keptTexts(t, parentSHA, notReadyBody)
		}},
		{"OC-87_a_kept_review_of_another_head_reads_the_whole_PR", func(t *testing.T) review.Texts {
			return keptTexts(t, midSHA, readyBody)
		}},
		{"OC-87_a_held_kept_review_reads_the_whole_PR", func(t *testing.T) review.Texts {
			return rawTexts(t, []byte(`{"head":"`+parentSHA+`","body":"## PR quality review\n\nMerge readiness: Ready",`+
				`"held":true}`))
		}},
		{"OC-87_no_kept_review_reads_the_whole_PR", func(*testing.T) review.Texts { return "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := reviewKept(t, tc.texts(t), func(*fakeForge, *review.Request, *npGit, *review.Config) {})
			if got.Kind != model.ReviewWhole || got.Fallback != review.FallbackNoComment {
				t.Errorf("Result kind %q fallback %q, want a whole review for %q", got.Kind, got.Fallback,
					review.FallbackNoComment)
			}
		})
	}

	t.Run("OC-87_decisions_added_before_a_carried_base_merge_read_the_whole_PR", func(t *testing.T) {
		// The text stays kept under the ready head, as a carry keeps none.
		got, _ := reviewKept(t, keptTexts(t, newSHA, readyBody), func(f *fakeForge, req *review.Request, _ *npGit,
			_ *review.Config) {
			f.pr.Body = decided
			req.History = []review.PastReview{{Head: newSHA, Kind: model.ReviewWhole, Base: baseBranch, MergeBase: mbSHA, Decisions: review.DecisionsKey("")},
				{Head: parentSHA, Kind: model.ReviewCarried, Earlier: newSHA, Base: baseBranch, MergeBase: mbSHA,
					Decisions: review.DecisionsKey(decided)}}
		})
		if got.Kind != model.ReviewWhole || got.Fallback != review.FallbackDecisions {
			t.Errorf("Result kind %q fallback %q, want a whole review for %q", got.Kind, got.Fallback,
				review.FallbackDecisions)
		}
	})

	// A carried base merge reads no PR, yet its merge base and base branch are what the new part builds on.
	for _, tc := range []struct {
		name string
		edit func(carried *review.PastReview, g *npGit)
		want string
	}{
		{"OC-87_a_base_rewritten_after_a_carried_base_merge_reads_the_whole_PR", func(_ *review.PastReview, g *npGit) {
			g.replies[npCarried] = npReply{code: 1}
		}, review.FallbackMergeBase},
		{"OC-87_a_carried_base_merge_without_a_recorded_merge_base_reads_the_whole_PR", func(c *review.PastReview,
			_ *npGit) {
			c.MergeBase = ""
		}, review.FallbackMergeBase},
		{"OC-87_a_carried_base_merge_of_another_base_branch_reads_the_whole_PR", func(c *review.PastReview, _ *npGit) {
			c.Base = otherBase
		}, review.FallbackBase},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := reviewKept(t, keptTexts(t, newSHA, readyBody), func(_ *fakeForge, req *review.Request, g *npGit,
				_ *review.Config) {
				carried := carriedFrom(parentSHA, newSHA)
				carried.MergeBase = carriedMB
				tc.edit(&carried, g)
				req.History = []review.PastReview{recorded(newSHA, model.ReviewWhole), carried}
			})
			if got.Kind != model.ReviewWhole || got.Fallback != tc.want {
				t.Errorf("Result kind %q fallback %q, want a whole review for %q", got.Kind, got.Fallback, tc.want)
			}
		})
	}

	// A carry stands on the ready head it carried, which must be the head of the review or carry just before it.
	for _, tc := range []struct {
		name    string
		earlier string
		want    string
	}{
		{"OC-87_a_carry_of_an_older_ready_head_reads_the_whole_PR", newSHA, review.FallbackRewritten},
		{"OC-87_a_carry_without_a_recorded_earlier_head_reads_the_whole_PR", "", review.FallbackNoRecord},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := reviewKept(t, keptTexts(t, midSHA, readyBody), func(_ *fakeForge, req *review.Request, _ *npGit,
				_ *review.Config) {
				older := recorded(newSHA, model.ReviewWhole)
				older.Base = otherBase
				req.History = []review.PastReview{older, recorded(midSHA, model.ReviewWhole),
					carriedFrom(parentSHA, tc.earlier)}
			})
			if got.Kind != model.ReviewWhole || got.Fallback != tc.want {
				t.Errorf("Result kind %q fallback %q, want a whole review for %q", got.Kind, got.Fallback, tc.want)
			}
		})
	}

	t.Run("OC-87_a_carried_review_breaks_no_run_of_new_part_reviews", func(t *testing.T) {
		got, _ := reviewAfterReady(t, func(_ *fakeForge, req *review.Request, _ *npGit, _ *review.Config) {
			req.History = []review.PastReview{recorded(newSHA, model.ReviewWhole),
				carriedFrom(midSHA, newSHA), recorded(parentSHA, model.ReviewNewPart)}
		})
		if got.Kind != model.ReviewNewPart {
			t.Errorf("Result kind %q fallback %q, want a review of the new part", got.Kind, got.Fallback)
		}
	})

	for _, step := range []string{npMBOnBas, npSince, npChain, npOnBase, npRemerge, npStat, npOwner, npOwn, npPatch} {
		t.Run("OC-87_a_failing_git_call_reads_the_whole_PR_"+strings.Fields(step)[0], func(t *testing.T) {
			got, _ := reviewAfterReady(t, func(_ *fakeForge, _ *review.Request, g *npGit, cfg *review.Config) {
				cfg.OwnerPathsFile = ownersTx
				g.replies[npOwner] = npReply{out: "docs/owner/**\n"}
				g.replies[step] = npReply{code: 128}
			})
			if got.Kind != model.ReviewWhole || got.Fallback != review.FallbackGit {
				t.Errorf("Result kind %q fallback %q, want a whole review for %q", got.Kind, got.Fallback,
					review.FallbackGit)
			}
		})
	}
}

// see SCENARIOS OC-87: the merges and the growth of the PR's own diff are proven from the newest whole review to the
// head, so PR content that entered unread before the ready head reads the whole PR.
func TestReviewNewPartWholeChainOC87(t *testing.T) {
	// the only merge lies between the whole review and the ready head
	mergeBeforeReady := func(g *npGit) {
		g.replies[npChain] = npReply{out: headSHA + " " + parentSHA + "\n"}
		g.replies[npChainW] = npReply{out: headSHA + " " + parentSHA + "\n" + parentSHA + " " + midSHA + " " + baseSHA +
			"\n" + midSHA + " " + newSHA + "\n"}
	}
	afterFix := func(f func(g *npGit)) func(*fakeForge, *review.Request, *npGit, *review.Config) {
		return func(_ *fakeForge, req *review.Request, g *npGit, _ *review.Config) {
			req.History = []review.PastReview{recorded(newSHA, model.ReviewWhole), recorded(parentSHA, model.ReviewFixDiff)}
			f(g)
		}
	}
	for _, tc := range []struct {
		name string
		edit func(*fakeForge, *review.Request, *npGit, *review.Config)
		want string
	}{
		{"OC-87_a_conflicted_merge_before_the_ready_head_reads_the_whole_PR", afterFix(func(g *npGit) {
			mergeBeforeReady(g)
			g.replies[npRemerge] = npReply{code: 1}
		}), review.FallbackConflict},
		{"OC-87_a_merge_of_another_branch_before_the_ready_head_reads_the_whole_PR", afterFix(func(g *npGit) {
			mergeBeforeReady(g)
			g.replies[npOnBase] = npReply{code: 1}
		}), review.FallbackNotBase},
		{"OC-87_a_whole_review_head_rewritten_away_reads_the_whole_PR", afterFix(func(g *npGit) {
			g.replies[npWhole] = npReply{code: 1}
		}), review.FallbackRewritten},
		{"OC-87_a_ready_head_off_the_chain_from_the_whole_review_reads_the_whole_PR", afterFix(func(g *npGit) {
			g.replies[npChainW] = npReply{out: headSHA + " " + midSHA + "\n" + midSHA + " " + newSHA + "\n"}
		}), review.FallbackGit},
		{"OC-87_an_own_diff_grown_past_what_the_reviews_counted_reads_the_whole_PR", func(_ *fakeForge,
			_ *review.Request, g *npGit, _ *review.Config) {
			g.replies[npOwnW] = npReply{out: "35\t10\tinternal/x.go\x00"}
		}, review.FallbackGrown},
		{"OC-87_a_binary_file_new_in_the_own_diff_reads_the_whole_PR", func(_ *fakeForge, _ *review.Request, g *npGit,
			_ *review.Config) {
			g.replies[npOwn] = npReply{out: "40\t10\tinternal/x.go\x00-\t-\tlogo.bin\x00"}
		}, review.FallbackGrown},
		{"OC-87_growth_past_the_lines_counted_since_the_whole_review_reads_the_whole_PR", afterFix(func(g *npGit) {
			g.replies[npOwn] = npReply{out: "45\t20\tinternal/x.go\x00"}
			g.replies[npStatW] = npReply{out: "5\t0\tinternal/x.go\x00"}
		}), review.FallbackGrown},
		{"OC-87_an_unreadable_own_diff_of_the_whole_review_reads_the_whole_PR", func(_ *fakeForge, _ *review.Request,
			g *npGit, _ *review.Config) {
			g.replies[npOwnW] = npReply{out: "x\ty\tinternal/x.go\x00"}
		}, review.FallbackGit},
		{"OC-87_unreadable_lines_since_the_whole_review_read_the_whole_PR", afterFix(func(g *npGit) {
			g.replies[npStatW] = npReply{out: "x\ty\tinternal/x.go\x00"}
		}), review.FallbackGit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, p := reviewAfterReady(t, tc.edit)
			if got.Kind != model.ReviewWhole || got.Fallback != tc.want {
				t.Errorf("Result kind %q fallback %q, want a whole review for %q", got.Kind, got.Fallback, tc.want)
			}
			if strings.Contains(p, review.NewPartHeader) {
				t.Errorf("prompt is of the new part:\n%s", p)
			}
		})
	}
	t.Run("OC-86_growth_within_the_lines_counted_since_the_whole_review_is_read", func(t *testing.T) {
		got, _ := reviewAfterReady(t, afterFix(func(g *npGit) {
			g.replies[npOwn] = npReply{out: "45\t10\tinternal/x.go\x00"}
			g.replies[npOwnWN] = npReply{out: ownStat}
			g.replies[npStatW] = npReply{out: "5\t0\tinternal/x.go\x00"}
		}))
		if got.Kind != model.ReviewNewPart {
			t.Errorf("Result kind %q fallback %q, want a review of the new part", got.Kind, got.Fallback)
		}
	})
	for label, step := range map[string]string{"ancestor": npWhole, "chain": npChainW, "own_diff": npOwnW,
		"lines": npStatW} {
		t.Run("OC-87_a_failing_git_call_from_the_whole_review_reads_the_whole_PR_"+label, func(t *testing.T) {
			got, _ := reviewAfterReady(t, func(_ *fakeForge, req *review.Request, g *npGit, _ *review.Config) {
				if step != npOwnW {
					req.History = []review.PastReview{recorded(newSHA, model.ReviewWhole),
						recorded(parentSHA, model.ReviewFixDiff)}
				}
				g.replies[step] = npReply{code: 128}
			})
			if got.Kind != model.ReviewWhole || got.Fallback != review.FallbackGit {
				t.Errorf("Result kind %q fallback %q, want a whole review for %q", got.Kind, got.Fallback,
					review.FallbackGit)
			}
		})
	}
}

// see SCENARIOS OC-87: the conflict question is asked without the merge attributes and with every merge driver of the
// clone's config failing, so no attribute, driver or merge.default settles a conflict.
func TestReviewNewPartMergeSettingsOC87(t *testing.T) {
	t.Run("OC-87_the_re-merge_runs_without_attributes_and_with_failing_drivers", func(t *testing.T) {
		var g *npGit
		got, _ := reviewAfterReady(t, func(_ *fakeForge, _ *review.Request, gg *npGit, _ *review.Config) {
			g = gg
			g.replies[npDrivers] = npReply{out: "merge.mine.driver\x00merge.a.b.driver\x00"}
		})
		if got.Kind != model.ReviewNewPart {
			t.Fatalf("Result kind %q fallback %q, want a review of the new part", got.Kind, got.Fallback)
		}
		var remerge string
		for _, c := range g.calls {
			if strings.Contains(c, npRemerge) {
				remerge = c
			}
		}
		for _, want := range []string{"--attr-source=" + emptyTree, "merge.default=text", "merge.union.driver=false",
			"merge.mine.driver=false", "merge.a.b.driver=false", "merge.renormalize=false"} {
			if !strings.Contains(remerge, want) {
				t.Errorf("re-merge %q lacks %q", remerge, want)
			}
		}
	})
	for _, tc := range []struct {
		name  string
		step  string
		reply npReply
	}{
		{"OC-87_a_failing_driver_list_reads_the_whole_PR", npDrivers, npReply{code: 128}},
		{"OC-87_an_unreadable_driver_name_reads_the_whole_PR", npDrivers, npReply{out: "merge.driver\x00"}},
		{"OC-87_a_failing_empty_tree_reads_the_whole_PR", npEmpty, npReply{code: 128}},
		{"OC-87_an_unreadable_empty_tree_reads_the_whole_PR", npEmpty, npReply{out: "not a tree\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := reviewAfterReady(t, func(_ *fakeForge, _ *review.Request, g *npGit, _ *review.Config) {
				g.replies[tc.step] = tc.reply
			})
			if got.Kind != model.ReviewWhole || got.Fallback != review.FallbackGit {
				t.Errorf("Result kind %q fallback %q, want a whole review for %q", got.Kind, got.Fallback,
					review.FallbackGit)
			}
		})
	}
}

// recorded is a review of head of kind k with every record a new part builds on: base, merge base and decisions.
func recorded(head string, k model.ReviewKind) review.PastReview {
	return review.PastReview{Head: head, Kind: k, Base: baseBranch, MergeBase: mbSHA, Decisions: review.DecisionsKey("")}
}

// carriedFrom is a recorded carried base merge on head of the ready review of earlier.
func carriedFrom(head, earlier string) review.PastReview {
	p := recorded(head, model.ReviewCarried)
	p.Earlier = earlier
	return p
}

func statFile(record string) func(*fakeForge, *review.Request, *npGit, *review.Config) {
	return func(_ *fakeForge, _ *review.Request, g *npGit, _ *review.Config) {
		g.replies[npStat] = npReply{out: record + "\x00"}
	}
}

func chain(out string) func(*fakeForge, *review.Request, *npGit, *review.Config) {
	return func(_ *fakeForge, _ *review.Request, g *npGit, _ *review.Config) {
		g.replies[npChain] = npReply{out: out}
	}
}

// reviewAfterReady reviews headSHA after the ready review of parentSHA with edit applied; it returns the result
// and the prompt.
func reviewAfterReady(t *testing.T, edit func(*fakeForge, *review.Request, *npGit, *review.Config)) (review.Result,
	string) {
	t.Helper()
	return reviewKept(t, keptTexts(t, parentSHA, readyBody), edit)
}

// reviewKept is reviewAfterReady with texts as the kept review texts.
func reviewKept(t *testing.T, texts review.Texts, edit func(*fakeForge, *review.Request, *npGit, *review.Config)) (
	review.Result, string) {
	t.Helper()
	rr := testutil.NewRecordingRunner(t)
	scriptOK(rr, testutil.Reply{Stdout: okJSON})
	f, req, g := readyParent(), afterReady(), newPartGit(rr)
	s := newSetup(g, f)
	s.texts = texts
	edit(f, &req, g, &s.cfg)
	got, err := s.reviewer().Review(context.Background(), req)
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	rr.Done()
	return got, claudePrompt(t, rr)
}

// see SCENARIOS OC-88
func TestReviewKindOC88(t *testing.T) {
	t.Run("OC-88_a_first_review_is_whole", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		s := newSetup(rr, f)
		got, err := s.reviewer().Review(context.Background(), request())
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		rr.Done()
		if got.Kind != model.ReviewWhole || got.Since != "" || got.Fallback != "" || got.MergeBase != baseSHA {
			t.Errorf("Result = %+v, want a whole review without an earlier head that records merge base %s", got,
				baseSHA)
		}
		if ev := s.events.all(); len(ev) != 1 || ev[0].Label != "review of acme/widget#42 (whole)" {
			t.Errorf("usage = %+v, want the kind in the label", ev)
		}
	})

	t.Run("OC-88_decisions_keys_differ_only_when_the_decisions_do", func(t *testing.T) {
		a := review.DecisionsKey("## Decisions (self)\n\n- took A\n\n## Other\n\ntext")
		if a == review.DecisionsKey("") || a == "" || review.DecisionsKey("") == "" {
			t.Errorf("key %q equals the key of no decisions or is empty", a)
		}
		if b := review.DecisionsKey("## Decisions (self)\n\n- took A\n\n## Other\n\nother text"); a != b {
			t.Errorf("keys %q and %q differ, want the same decisions to give the same key", a, b)
		}
	})
}
