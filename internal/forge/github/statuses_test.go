package github_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	reviewedAt = "2026-11-25T09:06:00Z"
	// statusesQuery is the query of the posted statuses of a commit.
	statusesQuery = `query($owner: String!, $name: String!, $oid: GitObjectID!) {
  repository(owner: $owner, name: $name) {
    object(oid: $oid) { ... on Commit { status { contexts { __typename context state createdAt description } } } }
  }
}`
)

// statusesArgv reads the statuses of the head of PR 42.
var statusesArgv = []string{"gh", api, "graphql", "-f", "query=" + statusesQuery, "-f", "owner=acme", "-f", "name=widget",
	"-f", "oid=" + headSHA}

// reviewedDoc is prDoc with a ready review, in the shape gh pr view gives a commit status: without a description.
func reviewedDoc() map[string]any {
	d := prDoc()
	d[keyRollup] = []any{checkRun("ci", completed, success, "2026-11-25T09:00:00Z", doneAt), map[string]any{
		keyType: "StatusContext", "context": reviewContext, keyState: success, keyStarted: reviewedAt, "targetUrl": ""}}
	return d
}

// statusesDoc is the GraphQL answer with the posted statuses of a commit.
func statusesDoc(statuses ...any) map[string]any {
	return map[string]any{"data": map[string]any{"repository": map[string]any{"object": map[string]any{
		"status": map[string]any{"contexts": statuses}}}}}
}

// described is a commit status as the GraphQL API gives it.
func described(state, at, text string) map[string]any {
	st := commitStatus(reviewContext, state, keyCreated, at)
	st["description"] = text
	return st
}

// see SCENARIOS OC-84
func TestPRStatusDescriptionOC84(t *testing.T) {
	read := func(t *testing.T, statuses testutil.Reply) (forge.PR, error) {
		t.Helper()
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, reviewedDoc())})
		r.Expect(statusesArgv, statuses)
		return c.PR(context.Background(), repo, number)
	}
	t.Run("OC-84_a_status_carries_the_description_posted_on_the_head_of_the_PR", func(t *testing.T) {
		pr, err := read(t, testutil.Reply{Stdout: marshal(t, statusesDoc(described(success, reviewedAt, reviewText)))})
		if err != nil {
			t.Fatal(err)
		}
		want := forge.Check{Name: reviewContext, State: forge.CheckSuccess, Description: reviewText,
			UpdatedAt: time.Date(2026, 11, 25, 9, 6, 0, 0, time.UTC)}
		if len(pr.Checks) != 2 || pr.HeadSHA != headSHA {
			t.Fatalf("PR = %+v, want two checks on %s", pr, headSHA)
		}
		if diff := cmp.Diff(want, pr.Checks[1]); diff != "" {
			t.Errorf("review (-want +got):\n%s", diff)
		}
	})
	t.Run("OC-84_a_status_posted_between_the_two_reads_counts_whole", func(t *testing.T) {
		pr, err := read(t, testutil.Reply{Stdout: marshal(t, statusesDoc(described("FAILURE", "2026-11-25T09:07:00Z",
			review.DescriptionNotReady)))})
		if err != nil || len(pr.Checks) != 2 || pr.Checks[1].State != forge.CheckFailure ||
			pr.Checks[1].Description != review.DescriptionNotReady {
			t.Errorf("PR = %+v, %v; want the newer red review", pr, err)
		}
	})
	t.Run("OC-84_the_gate_reviews_the_head_of_an_old_ready_review_again", func(t *testing.T) {
		for desc, unmarked := range map[string]bool{
			"ready": true, "ready: only merges the base into reviewed head 6210343b54b0": true,
			review.DescriptionReady: false,
		} {
			pr, err := read(t, testutil.Reply{Stdout: marshal(t, statusesDoc(described(success, reviewedAt, desc)))})
			if err != nil {
				t.Fatal(err)
			}
			got := gate.GitHub(pr, gate.Target{Kind: forge.KindGitHub, Repo: repo, Number: number, Base: baseBranch})
			if unmarked && (got.Verdict != gate.Red || got.Cause != gate.CauseNoReview || !got.Unmarked) {
				t.Errorf("review %q: gate = %+v, want red without a review, unmarked", desc, got)
			}
			if !unmarked && got.Verdict != gate.Green {
				t.Errorf("review %q: gate = %+v, want green", desc, got)
			}
		}
	})
	noStatus := map[string]any{"data": map[string]any{"repository": map[string]any{"object": map[string]any{"status": nil}}}}
	noCommit := map[string]any{"data": map[string]any{"repository": map[string]any{"object": nil}}}
	for name, tc := range map[string]struct {
		reply testutil.Reply
		want  error
	}{
		"a_failed_read":              {testutil.Reply{ExitCode: 1, Stderr: netStderr}, forge.ErrNetwork},
		"an_empty_answer":            {testutil.Reply{}, forge.ErrUnreadable},
		"broken_JSON":                {testutil.Reply{Stdout: `{"data":`}, forge.ErrUnreadable},
		"no_repository":              {testutil.Reply{Stdout: `{"data":{"repository":null}}`}, forge.ErrUnreadable},
		"no_commit":                  {testutil.Reply{Stdout: marshal(t, noCommit)}, forge.ErrUnreadable},
		"no_status_on_the_commit":    {testutil.Reply{Stdout: marshal(t, noStatus)}, forge.ErrUnreadable},
		"the_review_missing_in_it":   {testutil.Reply{Stdout: marshal(t, statusesDoc(commitStatus("deploy", success, keyCreated, doneAt)))}, forge.ErrUnreadable},
		"a_status_without_a_time":    {testutil.Reply{Stdout: marshal(t, statusesDoc(commitStatus(reviewContext, success, "", "")))}, forge.ErrUnreadable},
		"a_status_of_unknown_state":  {testutil.Reply{Stdout: marshal(t, statusesDoc(described("GREEN", reviewedAt, reviewText)))}, forge.ErrUnreadable},
		"a_status_with_no_type_name": {testutil.Reply{Stdout: marshal(t, statusesDoc(map[string]any{"context": reviewContext}))}, forge.ErrUnreadable},
	} {
		t.Run("OC-84_"+name+"_of_the_descriptions_is_an_error", func(t *testing.T) {
			pr, err := read(t, tc.reply)
			if !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			if diff := cmp.Diff(forge.PR{}, pr); diff != "" {
				t.Errorf("an unreadable PR carries data (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("OC-84_a_merged_PR_needs_no_descriptions", func(t *testing.T) {
		d := reviewedDoc()
		d[keyState] = "MERGED"
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, d)})
		if pr, err := c.PR(context.Background(), repo, number); err != nil || pr.State != forge.StateMerged {
			t.Errorf("PR = %+v, %v; want it merged", pr, err)
		}
	})
}
