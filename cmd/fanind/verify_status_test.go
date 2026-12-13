package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/verify"
)

const (
	vsProject = "alpha"
	vsRepo    = "acme/alpha"
	vsHead    = "abc123"
	vsPR      = 7
	ctxBuild  = "ci/build"
)

var (
	ctxTest = gate.VerifyEntryPrefix + "test"
	ctxLint = gate.VerifyEntryPrefix + "lint"
)

// statusForge is a hand-written forge with commit statuses, required contexts and a squash merge.
type statusForge struct {
	forge.Forge
	view     forge.PR
	required []string
	reqErr   error
	postErr  error
	mergeErr error
	posted   []forge.Status
	merges   int
	reads    int
}

func (f *statusForge) PR(_ context.Context, _ string, _ int) (forge.PR, error) {
	f.reads++
	return f.view, nil
}

func (f *statusForge) PostStatus(_ context.Context, st forge.Status) error {
	if f.postErr != nil {
		return f.postErr
	}
	f.posted = append(f.posted, st)
	f.view.Checks = append(f.view.Checks, forge.Check{Name: st.Context, State: forge.CheckState(st.State)})
	return nil
}

func (f *statusForge) SquashMerge(_ context.Context, _ forge.MergeRequest) error {
	f.merges++
	return f.mergeErr
}

func (f *statusForge) RequiredContexts(_ context.Context, _, _ string) ([]string, error) {
	return f.required, f.reqErr
}

func vsView(checks ...forge.Check) forge.PR {
	return forge.PR{Repo: vsRepo, Number: vsPR, Title: "feat: x", HeadBranch: ghHeadBranch, HeadSHA: vsHead,
		BaseBranch: baseBranch, State: forge.StateOpen, Checks: checks}
}

func vsReq(t *testing.T, view forge.PR) forge.MergeRequest {
	t.Helper()
	req, err := forge.NewSquash(view, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func passed(names ...string) []verify.StepStatus {
	out := make([]verify.StepStatus, 0, len(names))
	for _, n := range names {
		out = append(out, verify.StepStatus{Name: n, State: forge.StatusSuccess, Summary: verify.DescriptionPass})
	}
	return out
}

func TestVerifyStatusesGT14(t *testing.T) {
	ctx := context.Background()
	t.Run("GT-14_a_recorded_verify_is_posted_once_per_entry", func(t *testing.T) {
		book := verify.NewBook()
		book.Record(vsProject, vsHead, passed("lint", "test"))
		f := &statusForge{view: vsView()}
		got, err := postVerify(ctx, f, book, vsProject, vsRepo, f.view)
		if err != nil {
			t.Fatal(err)
		}
		want := []forge.Status{
			{Repo: vsRepo, SHA: vsHead, Context: ctxLint, State: forge.StatusSuccess, Description: verify.DescriptionPass},
			{Repo: vsRepo, SHA: vsHead, Context: ctxTest, State: forge.StatusSuccess, Description: verify.DescriptionPass},
		}
		if diff := cmp.Diff(want, f.posted); diff != "" {
			t.Errorf("posted (-want +got):\n%s", diff)
		}
		if len(got.Checks) != 2 {
			t.Errorf("view checks %v, want the two posted statuses", got.Checks)
		}
		if _, err := postVerify(ctx, f, book, vsProject, vsRepo, f.view); err != nil || len(f.posted) != 2 {
			t.Errorf("second post: err %v, %d statuses; want none posted again", err, len(f.posted))
		}
	})
	t.Run("GT-14_another_head_posts_nothing", func(t *testing.T) {
		book := verify.NewBook()
		book.Record(vsProject, "fff999", passed("lint"))
		f := &statusForge{view: vsView()}
		if _, err := postVerify(ctx, f, book, vsProject, vsRepo, f.view); err != nil || len(f.posted) != 0 {
			t.Errorf("err %v, posted %v; want nothing", err, f.posted)
		}
	})
	t.Run("GT-14_a_status_that_cannot_be_posted_is_an_error_and_stays_unposted", func(t *testing.T) {
		book := verify.NewBook()
		book.Record(vsProject, vsHead, passed("lint"))
		f := &statusForge{view: vsView(), postErr: forge.ErrNetwork}
		if _, err := postVerify(ctx, f, book, vsProject, vsRepo, f.view); !errors.Is(err, forge.ErrNetwork) {
			t.Fatalf("err = %v, want ErrNetwork", err)
		}
		if !book.HasUnposted(vsProject) {
			t.Error("a failed post marked the head posted")
		}
	})
	t.Run("GT-14_a_failed_verify_posts_failure_and_does_not_merge", func(t *testing.T) {
		book := verify.NewBook()
		book.Record(vsProject, vsHead, []verify.StepStatus{{Name: "test", State: forge.StatusFailure, Summary: "exit 2"}})
		f := &statusForge{view: vsView(forge.Check{Name: ctxBuild, State: forge.CheckSuccess})}
		err := mergeGuarded(ctx, f, book, vsProject, f.view, vsReq(t, f.view))
		if !errors.Is(err, forge.ErrChecksMissing) || !strings.Contains(err.Error(), ctxTest) {
			t.Fatalf("err = %v, want ErrChecksMissing naming %s", err, ctxTest)
		}
		if f.merges != 0 {
			t.Errorf("%d merges, want none", f.merges)
		}
		want := []forge.Status{{Repo: vsRepo, SHA: vsHead, Context: ctxTest, State: forge.StatusFailure, Description: "exit 2"}}
		if diff := cmp.Diff(want, f.posted); diff != "" {
			t.Errorf("posted (-want +got):\n%s", diff)
		}
	})
}

func TestMergeRequiredContextsGT15(t *testing.T) {
	ctx := context.Background()
	t.Run("GT-15_a_missing_required_context_asks_before_merging", func(t *testing.T) {
		f := &statusForge{view: vsView(forge.Check{Name: ctxLint, State: forge.CheckSuccess}),
			required: []string{ctxBuild, gate.VerifyEntryPrefix + "*", "ci/e2e"}}
		err := mergeGuarded(ctx, f, verify.NewBook(), vsProject, f.view, vsReq(t, f.view))
		if !errors.Is(err, forge.ErrChecksMissing) {
			t.Fatalf("err = %v, want ErrChecksMissing", err)
		}
		if !strings.Contains(err.Error(), ctxBuild+", ci/e2e") || strings.Contains(err.Error(), "fanin/verify/*") {
			t.Errorf("err = %v, want it to name ci/build and ci/e2e only", err)
		}
		if f.merges != 0 {
			t.Errorf("%d merges, want none", f.merges)
		}
	})
	t.Run("GT-15_every_required_context_green_merges", func(t *testing.T) {
		f := &statusForge{view: vsView(forge.Check{Name: ctxBuild, State: forge.CheckSuccess}), required: []string{ctxBuild}}
		if err := mergeGuarded(ctx, f, verify.NewBook(), vsProject, f.view, vsReq(t, f.view)); err != nil || f.merges != 1 {
			t.Errorf("err %v, %d merges; want one merge", err, f.merges)
		}
	})
	t.Run("GT-15_a_pending_required_context_is_missing", func(t *testing.T) {
		f := &statusForge{view: vsView(forge.Check{Name: ctxBuild, State: forge.CheckPending}), required: []string{ctxBuild}}
		if err := mergeGuarded(ctx, f, verify.NewBook(), vsProject, f.view, vsReq(t, f.view)); !errors.Is(err, forge.ErrChecksMissing) {
			t.Errorf("err = %v, want ErrChecksMissing", err)
		}
	})
	t.Run("GT-15_an_unreadable_protection_is_an_error_and_never_merges", func(t *testing.T) {
		f := &statusForge{view: vsView(), reqErr: fmt.Errorf("%w: boom", forge.ErrNetwork)}
		err := mergeGuarded(ctx, f, verify.NewBook(), vsProject, f.view, vsReq(t, f.view))
		if !errors.Is(err, forge.ErrNetwork) || f.merges != 0 {
			t.Errorf("err %v, %d merges; want ErrNetwork and no merge", err, f.merges)
		}
	})
}

func TestMerge405NamesContextsGT16(t *testing.T) {
	ctx := context.Background()
	refused := fmt.Errorf("%w: HTTP 405: Not all required status checks successful", forge.ErrMergePolicy)
	t.Run("GT-16_a_405_names_the_contexts_the_head_lacks", func(t *testing.T) {
		f := &statusForge{view: vsView(), mergeErr: refused}
		g := &lateRequired{statusForge: f, after: []string{ctxBuild}}
		err := mergeGuarded(ctx, g, verify.NewBook(), vsProject, f.view, vsReq(t, f.view))
		if !errors.Is(err, forge.ErrChecksMissing) || errors.Is(err, forge.ErrMergePolicy) ||
			!strings.Contains(err.Error(), ctxBuild) || !strings.Contains(err.Error(), "HTTP 405") {
			t.Fatalf("err = %v, want ErrChecksMissing naming %s with the refusal, not the re-gate policy", err, ctxBuild)
		}
		if f.merges != 1 {
			t.Errorf("%d merges, want the one refused", f.merges)
		}
	})
	t.Run("GT-16_a_405_without_a_missing_context_stays_the_policy_refusal", func(t *testing.T) {
		f := &statusForge{view: vsView(), mergeErr: refused}
		err := mergeGuarded(ctx, f, verify.NewBook(), vsProject, f.view, vsReq(t, f.view))
		if !errors.Is(err, forge.ErrMergePolicy) || errors.Is(err, forge.ErrChecksMissing) {
			t.Errorf("err = %v, want ErrMergePolicy only", err)
		}
	})
}

// lateRequired answers no required contexts before the merge and after on the second read, as a protection
// tightened while the merge ran.
type lateRequired struct {
	*statusForge
	after []string
	calls int
}

func (l *lateRequired) RequiredContexts(_ context.Context, _, _ string) ([]string, error) {
	l.calls++
	if l.calls == 1 {
		return nil, nil
	}
	return l.after, nil
}
