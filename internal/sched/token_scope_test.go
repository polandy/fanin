package sched

import (
	"fmt"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

const (
	workflowFile  = ".github/workflows/ci.yml"
	scopeWorkflow = forge.ScopeWorkflow
	scopeRepo     = "repo"
)

func TestMergeMissingScope(t *testing.T) {
	parallel(t)
	t.Run("MG-27_a_merge_refused_for_a_missing_scope_recommends_merging_it_yourself_then_mark_done", func(t *testing.T) {
		r := conflictRig(t, 1)
		r.m.err = fmt.Errorf("%w: refusing to allow an OAuth App to create or update workflow without `workflow` scope",
			forge.ErrTokenScope)
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		q := r.stuckQuestion("a1")
		if got := q.Options[q.Recommended].Label; got != owner.StuckMarkDone {
			t.Errorf("recommended = %q, want %q", got, owner.StuckMarkDone)
		}
		for _, want := range []string{scopeWorkflow, "merge it yourself", "mark done"} {
			if !strings.Contains(q.Question, want) {
				t.Errorf("question = %q, want it to say %q", q.Question, want)
			}
		}
		if got := labels(q); !strings.Contains(strings.Join(got, ","), owner.StuckCancel) {
			t.Errorf("options = %q, want cancel still offered, only not recommended", got)
		}
		if got := r.events("a1", model.EventTaskResumed); len(got) != 0 {
			t.Errorf("task_resumed = %q, want no fresh run for a token problem", got)
		}
	})
}

func TestGateStartMissingScope(t *testing.T) {
	parallel(t)
	scopeNotes := func(r *mergeRig) []string {
		var out []string
		for _, n := range r.nt.sent() {
			if strings.Contains(n.Text, "forge token lacks") {
				out = append(out, n.Text)
			}
		}
		return out
	}
	// A workflow change waits for the owner (QL-57), so its analysis PR never gets the green verdict of the others.
	gated := func(r *mergeRig) {
		r.report(r.startAnalysis("a1"), model.Result{Kind: model.ResultDonePR, PR: prNumber})
		asked, green := r.taskIn("a1", model.TaskNeedsOwner), r.hasEvent("a1", model.EventGateVerdict)
		r.until(func() bool { return asked() || green() })
	}
	t.Run("MG-28_a_PR_touching_workflows_with_a_token_lacking_the_scope_says_so_once_at_gate_start", func(t *testing.T) {
		r := prRig(t, mergeConfig(), greenPR())
		r.f.files = []string{workflowFile, "main.go"}
		r.f.scopes = forge.TokenScopeInfo{Known: true, Scopes: []string{scopeRepo}}
		r.start()
		gated(r)
		r.quiet()
		got := scopeNotes(r)
		if len(got) != 1 {
			t.Fatalf("scope notes = %q, want exactly one", got)
		}
		for _, want := range []string{scopeWorkflow, "refresh", workflowFile} {
			if !strings.Contains(got[0], want) {
				t.Errorf("note = %q, want it to name %q", got[0], want)
			}
		}
	})
	t.Run("MG-28_a_token_with_the_scope_or_a_PR_outside_workflows_says_nothing", func(t *testing.T) {
		for name, tc := range map[string]struct {
			files  []string
			scopes forge.TokenScopeInfo
		}{
			"scope present":  {[]string{workflowFile}, forge.TokenScopeInfo{Known: true, Scopes: []string{scopeRepo, scopeWorkflow}}},
			"other files":    {[]string{"main.go"}, forge.TokenScopeInfo{Known: true, Scopes: []string{scopeRepo}}},
			"unknown scopes": {[]string{workflowFile}, forge.TokenScopeInfo{}},
		} {
			t.Run(name, func(t *testing.T) {
				r := prRig(t, mergeConfig(), greenPR())
				r.f.files, r.f.scopes = tc.files, tc.scopes
				r.start()
				gated(r)
				r.quiet()
				if got := scopeNotes(r); len(got) != 0 {
					t.Errorf("scope notes = %q, want none", got)
				}
			})
		}
	})
}
