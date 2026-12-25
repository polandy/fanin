package review_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	evidenceHeader = "Evidence collected by fanind (verified)"
	claimsHeader   = "Worker's report (unverified claims)"
	artifactName   = "fanin-render"
	shotWide       = "home-1280.png"
	shotNarrow     = "home-390.png"
)

var pngSig = []byte("\x89PNG\r\n\x1a\n")

func png(body string) []byte { return append(append([]byte{}, pngSig...), body...) }

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// promptOf is the stdin of the n-th claude call.
func promptOf(t *testing.T, rr *testutil.RecordingRunner, n int) string {
	t.Helper()
	seen := 0
	for _, c := range rr.Calls() {
		if c.Argv[0] == claudeBin {
			if seen == n {
				return string(c.Stdin)
			}
			seen++
		}
	}
	t.Fatalf("no claude call %d in %d calls", n, len(rr.Calls()))
	return ""
}

func claimRequest(claim *model.Result) review.Request {
	req := request()
	req.Claim = claim
	return req
}

func TestReviewEvidenceOC9(t *testing.T) {
	t.Run("OC-9_prompt_keeps_fanind_evidence_apart_from_the_worker_claims", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		claim := &model.Result{Kind: model.ResultDonePR, PR: number, Text: "all tests pass, docs updated"}
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), claimRequest(claim)); err != nil {
			t.Fatalf("Review: %v", err)
		}
		rr.Done()
		prompt := promptOf(t, rr, 0)
		ev, cl := strings.Index(prompt, evidenceHeader), strings.Index(prompt, claimsHeader)
		if ev < 0 || cl < ev {
			t.Fatalf("prompt lacks the evidence part before the claims part:\n%s", prompt)
		}
		evidence, claims := prompt[ev:cl], prompt[cl:]
		if !strings.Contains(evidence, "ci: success") {
			t.Errorf("evidence lacks the CI check:\n%s", evidence)
		}
		if strings.Contains(evidence, "all tests pass") || !strings.Contains(claims, "all tests pass, docs updated") {
			t.Errorf("the worker's text belongs to the claims only:\n%s", prompt)
		}
		for _, want := range []string{"done_pr", "#42", "nothing here is checked"} {
			if !strings.Contains(claims, want) {
				t.Errorf("claims lack %q:\n%s", want, claims)
			}
		}
		if f.logCalls != 0 {
			t.Errorf("green checks read %d failed logs, want none", f.logCalls)
		}
	})
	t.Run("OC-9_no_report_is_named_as_none", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), request()); err != nil {
			t.Fatalf("Review: %v", err)
		}
		prompt := promptOf(t, rr, 0)
		cl := strings.Index(prompt, claimsHeader)
		if cl < 0 || !strings.Contains(prompt[cl:], "none") {
			t.Errorf("claims part does not say there is no report:\n%s", prompt)
		}
	})
	t.Run("OC-9_a_failed_check_attaches_its_logs_tail_cut_and_capped", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		f.ci = []forge.Check{{Name: "ci", State: forge.CheckSuccess, UpdatedAt: start},
			{Name: "e2e", State: forge.CheckFailure, UpdatedAt: start}}
		long := "EARLY " + strings.Repeat("x", review.LogMax) + " LAST LINE"
		for i := range review.MaxLogs + 1 {
			f.logs = append(f.logs, forge.RunLog{ID: int64(100 + i), Name: "run-" + string(rune('a'+i)), Text: long})
		}
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), request()); err != nil {
			t.Fatalf("Review: %v", err)
		}
		prompt := promptOf(t, rr, 0)
		evidence := prompt[strings.Index(prompt, evidenceHeader):strings.Index(prompt, claimsHeader)]
		for _, want := range []string{"e2e: failure", "LAST LINE", "run-a"} {
			if !strings.Contains(evidence, want) {
				t.Errorf("evidence lacks %q:\n%s", want, evidence)
			}
		}
		if strings.Contains(prompt, "EARLY") {
			t.Errorf("a log is not cut to its last %d bytes", review.LogMax)
		}
		if last := "run-" + string(rune('a'+review.MaxLogs)); strings.Contains(prompt, last) {
			t.Errorf("prompt carries %s past the %d log cap", last, review.MaxLogs)
		}
	})
	t.Run("GH-26_a_superseded_cancelled_run_is_not_in_the_evidence", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		f.ci = []forge.Check{
			{Name: "title", State: forge.CheckCancelled, StartedAt: start, UpdatedAt: start},
			{Name: "title", State: forge.CheckSuccess, StartedAt: start.Add(time.Minute), UpdatedAt: start.Add(2 * time.Minute)}}
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), request()); err != nil {
			t.Fatalf("Review: %v", err)
		}
		prompt := promptOf(t, rr, 0)
		evidence := prompt[strings.Index(prompt, evidenceHeader):strings.Index(prompt, claimsHeader)]
		if !strings.Contains(evidence, "title: success") || strings.Contains(evidence, "cancelled") {
			t.Errorf("evidence is not the latest run of the check:\n%s", evidence)
		}
	})
	t.Run("OC-9_an_unreadable_log_answer_posts_nothing", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(parentsArgv, ownCommit)
		rr.Expect(addArgv, testutil.Reply{})
		rr.Expect(logArgv, testFirstLog)
		rr.Expect(removeArgv, testutil.Reply{})
		f := newForge(nil)
		f.ci = []forge.Check{{Name: "ci", State: forge.CheckCancelled, UpdatedAt: start}}
		f.logsErr = forge.ErrNetwork
		_, err := newSetup(rr, f).reviewer().Review(context.Background(), request())
		if !errors.Is(err, forge.ErrNetwork) {
			t.Fatalf("err = %v, want ErrNetwork", err)
		}
		rr.Done()
		if st := f.posted(); len(st) != 0 {
			t.Errorf("statuses = %+v, want none", st)
		}
	})
}

// renderSetup is a review of a project with one default render check in a real directory.
type renderSetup struct {
	rr  *testutil.RecordingRunner
	f   *fakeForge
	s   *setup
	dir string
	wt  string
	// parents is set when the review asks for the head's parents, as one without a render check does.
	parents bool
	// onAdd runs when git adds the worktree, as the checkout of the head fills it.
	onAdd func()
}

// checkoutRunner runs the setup's onAdd on the worktree add, then answers from the script.
type checkoutRunner struct{ r *renderSetup }

func (c checkoutRunner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	if len(cmd.Argv) > 4 && strings.Join(cmd.Argv[3:5], " ") == gitWorktree+" add" && c.r.onAdd != nil {
		c.r.onAdd()
	}
	return c.r.rr.Run(ctx, cmd)
}

func newRenderSetup(t *testing.T, comments ...[]forge.Comment) *renderSetup {
	t.Helper()
	dir := t.TempDir()
	rr := testutil.NewRecordingRunner(t)
	f := newForge(comments...)
	f.artifact = forge.Artifact{ID: 7, RunID: 70, Name: artifactName, Size: 1000}
	f.files = map[string][]byte{shotWide: png("wide"), shotNarrow: png("narrow")}
	r := &renderSetup{rr: rr, f: f, dir: dir, wt: review.Worktree(dir, number)}
	r.s = newSetup(checkoutRunner{r}, f)
	r.s.cfg.Render = []review.RenderCheck{{Artifact: artifactName, Widths: []int{1280, 390}, MaxFiles: 20,
		MaxBytes: 20 << 20}}
	return r
}

// script queues fetch, worktree, the claude replies and the removal; a render check never asks for the parents.
func (r *renderSetup) script(claude ...testutil.Reply) {
	r.rr.Expect([]string{gitBin, "-C", r.dir, gitFetch, "-q", gitRemote, baseBranch, headBranch}, testutil.Reply{})
	if r.parents {
		r.rr.Expect([]string{gitBin, "-C", r.dir, "rev-list", "--parents", "-n", "1", headSHA}, ownCommit)
	}
	r.rr.Expect([]string{gitBin, "-C", r.dir, gitWorktree, "add", "-q", "--detach", r.wt, headSHA}, testutil.Reply{})
	r.rr.Expect([]string{gitBin, "-C", r.dir, "log", "--reverse", "--first-parent", "--diff-merges=off", nameOnly, "--format=\x1e%H", "origin/main.." + headSHA}, testFirstLog)
	for _, c := range claude {
		r.rr.Expect(claudeArgv, c)
	}
	r.rr.Expect([]string{gitBin, "-C", r.dir, gitWorktree, gitRemove, "--force", r.wt}, testutil.Reply{})
}

func (r *renderSetup) review() (review.Result, error) {
	req := request()
	req.Dir = r.dir
	return r.s.reviewer().Review(context.Background(), req)
}

const inspectedBody = "## PR quality review\n\n- Layout fine at both widths.\n\n**Inspected:** `" + shotWide +
	"`, `" + shotNarrow + "`\n\n```fanin-findings\n[]\n```\n\nMerge readiness: Ready"

func TestReviewRenderOC10(t *testing.T) {
	t.Run("OC-10_screenshots_are_hashed_attached_and_listed_as_inspected", func(t *testing.T) {
		r := newRenderSetup(t, nil, []forge.Comment{comment(9, inspectedBody)})
		r.script(testutil.Reply{Stdout: okJSON})
		got, err := r.review()
		if err != nil || got.Verdict != review.Ready {
			t.Fatalf("Review = %+v, %v; want ready", got, err)
		}
		r.rr.Done()
		dl := filepath.Join(r.wt, ".fanin-render", artifactName)
		if diff := cmp.Diff([]string{dl}, r.f.downloads); diff != "" {
			t.Errorf("downloads (-want +got):\n%s", diff)
		}
		want := []review.File{
			{Name: shotNarrow, Path: ".fanin-render/fanin-render/" + shotNarrow, Width: 390,
				Size: int64(len(png("narrow"))), SHA256: sum(png("narrow"))},
			{Name: shotWide, Path: ".fanin-render/fanin-render/" + shotWide, Width: 1280,
				Size: int64(len(png("wide"))), SHA256: sum(png("wide"))},
		}
		if diff := cmp.Diff(want, got.Files); diff != "" {
			t.Errorf("files (-want +got):\n%s", diff)
		}
		prompt := promptOf(t, r.rr, 0)
		evidence := prompt[strings.Index(prompt, evidenceHeader):strings.Index(prompt, claimsHeader)]
		for _, f := range want {
			if !strings.Contains(evidence, f.Path) || !strings.Contains(evidence, f.SHA256) {
				t.Errorf("evidence lacks %s with its hash:\n%s", f.Path, evidence)
			}
		}
		if !strings.Contains(evidence, "Inspected: ") {
			t.Errorf("prompt does not ask for the Inspected line:\n%s", prompt)
		}
		if len(r.f.posted()) != 1 {
			t.Errorf("statuses = %+v, want one", r.f.posted())
		}
	})
	t.Run("OC-10_a_review_that_misses_a_file_is_retried_naming_it", func(t *testing.T) {
		partial := "## PR quality review\n\nInspected: " + shotWide + "\n\n```fanin-findings\n[]\n```\n\nMerge readiness: Ready"
		r := newRenderSetup(t, nil, []forge.Comment{comment(9, partial)}, []forge.Comment{comment(9, inspectedBody)})
		r.script(testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: okJSON})
		if _, err := r.review(); err != nil {
			t.Fatalf("Review: %v", err)
		}
		retry := promptOf(t, r.rr, 1)
		if !strings.Contains(retry, review.CorrectionNote) || !strings.Contains(retry, shotNarrow) {
			t.Errorf("retry prompt does not name the missing file:\n%s", retry)
		}
	})
	t.Run("OC-10_a_review_that_never_lists_the_files_is_unreadable", func(t *testing.T) {
		r := newRenderSetup(t, nil, []forge.Comment{comment(9, readyBody)})
		r.script(testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: okJSON})
		_, err := r.review()
		if !errors.Is(err, review.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
		r.rr.Done()
		if st := r.f.posted(); len(st) != 0 {
			t.Errorf("statuses = %+v, want none", st)
		}
	})
}

func TestReviewRenderFailuresOC10(t *testing.T) {
	big := png(strings.Repeat("z", 64))
	tests := []struct {
		name  string
		setup func(r *renderSetup)
		want  error
		// noDownload is a failure found before the download.
		noDownload bool
	}{
		{"no_artifact_on_the_head", func(r *renderSetup) { r.f.artifact.Name = "other" }, forge.ErrNotFound, true},
		{"unreadable_artifact_answer", func(r *renderSetup) { r.f.artErr = forge.ErrUnreadable }, forge.ErrUnreadable, true},
		{"artifact_over_max_bytes", func(r *renderSetup) { r.f.artifact.Size = 20<<20 + 1 }, review.ErrEvidence, true},
		{"failed_download", func(r *renderSetup) { r.f.dlErr = forge.ErrNetwork }, forge.ErrNetwork, false},
		{"directory_already_there", func(r *renderSetup) {
			r.onAdd = func() {
				if err := os.MkdirAll(filepath.Join(r.wt, ".fanin-render", artifactName), 0o755); err != nil {
					panic(err)
				}
			}
		}, review.ErrEvidence, true},
		{"width_without_a_file", func(r *renderSetup) { delete(r.f.files, shotNarrow) }, review.ErrEvidence, false},
		{"width_not_configured", func(r *renderSetup) { r.f.files["home-800.png"] = png("x") }, review.ErrEvidence, false},
		{"name_without_a_width", func(r *renderSetup) { r.f.files["home.png"] = png("x") }, review.ErrEvidence, false},
		{"not_a_png", func(r *renderSetup) { r.f.files[shotWide] = []byte("GIF89a") }, review.ErrEvidence, false},
		{"a_subdirectory", func(r *renderSetup) { r.f.files["sub/home-1280.png"] = png("x") }, review.ErrEvidence, false},
		{"a_symlink", func(r *renderSetup) { r.f.links = map[string]string{"link-1280.png": "/etc/passwd"} },
			review.ErrEvidence, false},
		{"over_max_files", func(r *renderSetup) { r.s.cfg.Render[0].MaxFiles = 1 }, review.ErrEvidence, false},
		{"files_over_max_bytes", func(r *renderSetup) {
			r.f.files[shotWide] = big
			r.f.artifact.Size = 10
			r.s.cfg.Render[0].MaxBytes = int64(len(big))
		}, review.ErrEvidence, false},
	}
	for _, tt := range tests {
		t.Run("OC-10_"+tt.name+"_posts_nothing", func(t *testing.T) {
			r := newRenderSetup(t, nil)
			tt.setup(r)
			r.script()
			_, err := r.review()
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			r.rr.Done()
			if st := r.f.posted(); len(st) != 0 {
				t.Errorf("statuses = %+v, want none", st)
			}
			if tt.noDownload && len(r.f.downloads) != 0 {
				t.Errorf("downloads = %v, want none", r.f.downloads)
			}
		})
	}
	t.Run("OC-10_an_invalid_render_check_is_refused_before_git", func(t *testing.T) {
		for _, bad := range []review.RenderCheck{
			{Artifact: "", Widths: []int{1280}, MaxFiles: 1, MaxBytes: 1},
			{Artifact: "../x", Widths: []int{1280}, MaxFiles: 1, MaxBytes: 1},
			{Artifact: artifactName, Widths: nil, MaxFiles: 1, MaxBytes: 1},
			{Artifact: artifactName, Widths: []int{0}, MaxFiles: 1, MaxBytes: 1},
			{Artifact: artifactName, Widths: []int{1280}, MaxFiles: 0, MaxBytes: 1},
			{Artifact: artifactName, Widths: []int{1280}, MaxFiles: 1, MaxBytes: 0},
		} {
			r := newRenderSetup(t)
			r.s.cfg.Render = []review.RenderCheck{bad}
			if _, err := r.review(); !errors.Is(err, runtime.ErrInvalidSpec) {
				t.Errorf("check %+v: err = %v, want ErrInvalidSpec", bad, err)
			}
			r.rr.Done()
		}
	})
}
