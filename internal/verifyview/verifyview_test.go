package verifyview

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/internal/verifyview/viewtest"
)

var t0 = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

const featureBody = "Intro.\n\n## User path\nOpen the page, log in.\n\n## Gotchas\n- needs a seeded user\n- slow first load\n\n" +
	"## Sub-features\n- reset\n- remember me\n"

// fakeReader serves fixed rows and tasks; a field err fails every read.
type fakeReader struct {
	tasks map[model.TaskID]model.Task
	runs  []model.VerifyRun // newest first
	err   error
}

func (f *fakeReader) Task(_ context.Context, id model.TaskID) (model.Task, error) {
	if f.err != nil {
		return model.Task{}, f.err
	}
	t, ok := f.tasks[id]
	if !ok {
		return model.Task{}, fmt.Errorf("%w: task %s", store.ErrNotFound, id)
	}
	return t, nil
}

func (f *fakeReader) pick(limit int, keep func(model.VerifyRun) bool) ([]model.VerifyRun, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []model.VerifyRun
	for _, r := range f.runs {
		if keep(r) && len(out) < limit {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeReader) VerifyRunsByProject(_ context.Context, p string, limit int) ([]model.VerifyRun, error) {
	return f.pick(limit, func(r model.VerifyRun) bool { return r.Project == p })
}

func (f *fakeReader) VerifyRunsByTask(_ context.Context, id model.TaskID, limit int) ([]model.VerifyRun, error) {
	return f.pick(limit, func(r model.VerifyRun) bool { return r.TaskID == id })
}

func (f *fakeReader) VerifyRunsByFeature(_ context.Context, p, name string, limit int) ([]model.VerifyRun, error) {
	return f.pick(limit, func(r model.VerifyRun) bool {
		for _, ft := range r.Features {
			if r.Project == p && ft.Name == name {
				return true
			}
		}
		return false
	})
}

func feat(name string, v model.FeatureVerdict) model.FeatureResult {
	return model.FeatureResult{Name: name, Verdict: v, Reasons: []string{name + " " + string(v)}}
}

func vrun(n int, v model.VerifyVerdict, dir string, fs ...model.FeatureResult) model.VerifyRun {
	return model.VerifyRun{Project: viewtest.Project, TaskID: "t1", RunID: model.RunID(fmt.Sprintf("r%d", n)), PR: 7,
		Head: fmt.Sprintf("h%d", n), BaseSHA: viewtest.BaseSHA, Verdict: v, Features: fs, EvidenceDir: dir,
		CreatedAt: t0.Add(time.Duration(n) * time.Minute)}
}

type rig struct {
	git *viewtest.Git
	rd  *fakeReader
	svc *Service
}

func newRig(t *testing.T, withVerify bool) *rig {
	t.Helper()
	g := viewtest.NewGit()
	rd := &fakeReader{tasks: map[model.TaskID]model.Task{"t1": {ID: "t1", Project: viewtest.Project}}}
	svc, err := New(Deps{Config: viewtest.Config(t.TempDir(), withVerify), Runner: g, Reader: rd})
	if err != nil {
		t.Fatal(err)
	}
	return &rig{git: g, rd: rd, svc: svc}
}

// baseMap scripts a base with two features and one unmapped code file.
func (r *rig) baseMap() {
	r.git.Base([]string{"web/login.go", "web/billing.go", "tools/x.go", "README.md"}, map[string]string{
		"login.md":   viewtest.Feature("login", []string{"web/login.go"}, featureBody),
		"billing.md": viewtest.Feature("billing", []string{"web/billing.go"}, ""),
	})
}

// see SCENARIOS VU-10: the project view lists each feature with its body parts and newest driven result, and the gaps.
func TestVU10ProjectView(t *testing.T) {
	r := newRig(t, true)
	r.baseMap()
	r.rd.runs = []model.VerifyRun{
		vrun(3, model.VerifyPass, "", feat("login", model.FeatureSkipped)),
		vrun(2, model.VerifyFail, "", feat("login", model.FeatureFail)),
		vrun(1, model.VerifyPass, "", feat("login", model.FeaturePass)),
	}
	got, err := r.svc.Project(context.Background(), viewtest.Project)
	if err != nil {
		t.Fatal(err)
	}
	if got.BaseSHA != viewtest.BaseSHA || !got.Configured || got.Skill != viewtest.Skill {
		t.Errorf("project header = %+v", got)
	}
	login := got.Features[1]
	wantLast := &wire.VerifyResult{Verdict: "fail", Head: "h2", Run: "r2", At: t0.Add(2 * time.Minute)}
	if diff := cmp.Diff(wantLast, login.Last); diff != "" {
		t.Errorf("login.last: a skipped result is not a driven one (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"needs a seeded user", "slow first load"}, login.Gotchas); diff != "" {
		t.Errorf("gotchas (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"reset", "remember me"}, login.SubFeatures); diff != "" {
		t.Errorf("sub-features (-want +got):\n%s", diff)
	}
	if login.UserPath != "Open the page, log in." {
		t.Errorf("user path = %q", login.UserPath)
	}
	if got.Features[0].Name != "billing" || got.Features[0].Last != nil {
		t.Errorf("billing = %+v, want never verified", got.Features[0])
	}
	if diff := cmp.Diff([]string{"billing"}, got.Gaps.NeverVerified); diff != "" {
		t.Errorf("never verified (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"tools/x.go"}, got.Gaps.Unmapped); diff != "" {
		t.Errorf("unmapped (-want +got):\n%s", diff)
	}
}

// see SCENARIOS VU-10: the unmapped list is cut at VerifyUnmappedShown and the total says how many there are.
func TestVU10UnmappedIsCapped(t *testing.T) {
	r := newRig(t, true)
	var files []string
	for i := range wire.VerifyUnmappedShown + 5 {
		files = append(files, fmt.Sprintf("misc/f%04d.go", i))
	}
	r.git.Base(files, map[string]string{"login.md": viewtest.Feature("login", []string{"web/**"}, "")})
	got, err := r.svc.Project(context.Background(), viewtest.Project)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Gaps.Unmapped) != wire.VerifyUnmappedShown || got.Gaps.UnmappedTotal != wire.VerifyUnmappedShown+5 {
		t.Errorf("unmapped %d of %d, want %d shown of %d", len(got.Gaps.Unmapped), got.Gaps.UnmappedTotal,
			wire.VerifyUnmappedShown, wire.VerifyUnmappedShown+5)
	}
}

// see SCENARIOS VU-11: a project without verify_run says so, an unknown project is ErrUnknownProject; neither runs git.
func TestVU11NotConfigured(t *testing.T) {
	r := newRig(t, false)
	ctx := context.Background()
	p, err := r.svc.Project(ctx, viewtest.Project)
	if err != nil || p.Configured || p.Message != wire.VerifyNotConfigured {
		t.Errorf("Project = %+v, %v; want not configured", p, err)
	}
	tk, err := r.svc.Task(ctx, "t1")
	if err != nil || tk.Configured || tk.Message != wire.VerifyNotConfigured {
		t.Errorf("Task = %+v, %v; want not configured", tk, err)
	}
	h, err := r.svc.History(ctx, viewtest.Project, "login", 0)
	if err != nil || h.Configured || h.Message != wire.VerifyNotConfigured {
		t.Errorf("History = %+v, %v; want not configured", h, err)
	}
	if _, err := r.svc.Project(ctx, "nope"); !errors.Is(err, ErrUnknownProject) {
		t.Errorf("unknown project = %v, want ErrUnknownProject", err)
	}
	if n := r.git.Total(); n != 0 {
		t.Errorf("%d git calls", n)
	}
}

// evidenceDir writes attempt 1 of a run's evidence and returns its directory.
func evidenceDir(t *testing.T, files map[string]string, manifest string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "1")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, verify.VerdictFile), []byte(`{"verdict":"pass","reasons":["all good"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, verify.ManifestFile), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// see SCENARIOS VU-12: a task never verified says so; a verified one lists touched and driven features, the
// reasons and the manifest with evidence URLs.
func TestVU12TaskView(t *testing.T) {
	ctx := context.Background()
	t.Run("never_verified", func(t *testing.T) {
		r := newRig(t, true)
		got, err := r.svc.Task(ctx, "t1")
		if err != nil || got.State != wire.VerifyStateNeverVerified {
			t.Errorf("Task = %+v, %v; want never_verified", got, err)
		}
	})
	t.Run("verified_with_evidence", func(t *testing.T) {
		r := newRig(t, true)
		r.baseMap()
		dir := evidenceDir(t, map[string]string{"cap.txt": "hello"},
			`{"head":"h1","files":[{"name":"cap.txt","kind":"terminal","feature":"login","bytes":5,"sha256":"x"}]}`)
		r.rd.runs = []model.VerifyRun{vrun(1, model.VerifyPass, dir, feat("login", model.FeaturePass))}
		r.git.Out["diff --name-only "+viewtest.BaseSHA+"...h1"] = "web/login.go\n"
		got, err := r.svc.Task(ctx, "t1")
		if err != nil {
			t.Fatal(err)
		}
		if got.Mode != wire.VerifyModeRun || got.MapSource != wire.VerifyMapBase || got.Verdict != "pass" {
			t.Errorf("view = %+v", got)
		}
		if diff := cmp.Diff([]string{"login"}, got.Touched); diff != "" {
			t.Errorf("touched (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{"all good"}, got.Reasons); diff != "" {
			t.Errorf("reasons (-want +got):\n%s", diff)
		}
		wantURL := "/api/v1/verify/runs/r1/evidence/cap.txt?attempt=1"
		if len(got.Evidence.Files) != 1 || got.Evidence.Files[0].URL != wantURL ||
			got.Evidence.Files[0].ContentType != "text/plain; charset=utf-8" {
			t.Errorf("evidence = %+v, want url %s", got.Evidence, wantURL)
		}
	})
	t.Run("docs_only_and_bootstrap_need_no_map", func(t *testing.T) {
		for name, tc := range map[string]struct{ files, mode string }{
			"docs":      {"docs/a.md\nREADME.md\n", wire.VerifyModeDocsOnly},
			"bootstrap": {".claude/skills/" + viewtest.Skill + "/SKILL.md\n", wire.VerifyModeBootstrap},
		} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t, true)
				r.rd.runs = []model.VerifyRun{vrun(1, model.VerifyPass, "")}
				r.git.Out["diff --name-only "+viewtest.BaseSHA+"...h1"] = tc.files
				got, err := r.svc.Task(ctx, "t1")
				if err != nil || got.Mode != tc.mode || len(got.Touched) != 0 {
					t.Errorf("Task = %+v, %v; want mode %s", got, err, tc.mode)
				}
			})
		}
	})
	t.Run("map_source_is_head_when_the_diff_changes_a_feature_file", func(t *testing.T) {
		r := newRig(t, true)
		r.baseMap()
		r.git.Tree("h1", []string{"web/login.go", "web/new.go"}, map[string]string{
			"login.md": viewtest.Feature("login", []string{"web/login.go", "web/new.go"}, ""),
		})
		r.rd.runs = []model.VerifyRun{vrun(1, model.VerifyFail, "", feat("login", model.FeatureFail))}
		r.git.Out["diff --name-only "+viewtest.BaseSHA+"...h1"] = "web/new.go\n" + viewtest.FeatureDir() + "/login.md\n"
		got, err := r.svc.Task(ctx, "t1")
		if err != nil || got.MapSource != wire.VerifyMapHead {
			t.Fatalf("Task = %+v, %v; want map source head", got, err)
		}
		if diff := cmp.Diff([]string{"login"}, got.Touched); diff != "" {
			t.Errorf("touched by the head's map (-want +got):\n%s", diff)
		}
	})
	t.Run("skill_broken_is_reported_as_a_verdict", func(t *testing.T) {
		r := newRig(t, true)
		r.baseMap()
		r.rd.runs = []model.VerifyRun{vrun(1, model.VerifySkillBroken, "")}
		r.git.Out["diff --name-only "+viewtest.BaseSHA+"...h1"] = "web/login.go\n"
		got, err := r.svc.Task(ctx, "t1")
		if err != nil || got.Verdict != "skill_broken" || len(got.Driven) != 0 {
			t.Errorf("Task = %+v, %v; want skill_broken with nothing driven", got, err)
		}
	})
	t.Run("swept_evidence_is_flagged", func(t *testing.T) {
		r := newRig(t, true)
		r.baseMap()
		r.rd.runs = []model.VerifyRun{vrun(1, model.VerifyPass, filepath.Join(t.TempDir(), "gone"))}
		r.git.Out["diff --name-only "+viewtest.BaseSHA+"...h1"] = "web/login.go\n"
		got, err := r.svc.Task(ctx, "t1")
		if err != nil || !got.Evidence.Swept || len(got.Evidence.Files) != 0 {
			t.Errorf("Task = %+v, %v; want swept evidence", got, err)
		}
	})
	t.Run("unknown_task", func(t *testing.T) {
		r := newRig(t, true)
		if _, err := r.svc.Task(ctx, "zz"); !errors.Is(err, ErrNoTask) {
			t.Errorf("err = %v, want ErrNoTask", err)
		}
	})
}

// see SCENARIOS VU-13: a failed result after a pass is a regression; a skip neither is one nor breaks the comparison.
func TestVU13History(t *testing.T) {
	r := newRig(t, true)
	r.rd.runs = []model.VerifyRun{
		vrun(5, model.VerifyFail, "", feat("login", model.FeatureFail)),
		vrun(4, model.VerifyPass, "", feat("login", model.FeatureSkipped)),
		vrun(3, model.VerifyFail, "", feat("login", model.FeatureFail)),
		vrun(2, model.VerifyPass, "", feat("login", model.FeaturePass)),
		vrun(1, model.VerifyFail, "", feat("login", model.FeatureFail)),
	}
	got, err := r.svc.History(context.Background(), viewtest.Project, "login", 4)
	if err != nil {
		t.Fatal(err)
	}
	var flags []bool
	for _, run := range got.Runs {
		flags = append(flags, run.Regression)
	}
	// r5 fails after r3 failed (not a regression); r3 fails after r2 passed (a regression); r1 has no older run.
	if diff := cmp.Diff([]bool{false, false, true, false}, flags); diff != "" {
		t.Errorf("regression flags newest first (-want +got):\n%s", diff)
	}
	if len(got.Runs) != 4 || got.Regression {
		t.Errorf("runs %d regression %v; want the limit of 4 and no regression at the newest driven run", len(got.Runs), got.Regression)
	}
	r.rd.runs = append([]model.VerifyRun{vrun(6, model.VerifyFail, "", feat("login", model.FeaturePass))}, r.rd.runs...)
	r.rd.runs = append([]model.VerifyRun{vrun(7, model.VerifyFail, "", feat("login", model.FeatureFail))}, r.rd.runs...)
	got, err = r.svc.History(context.Background(), viewtest.Project, "login", 0)
	if err != nil || !got.Regression {
		t.Errorf("History = %+v, %v; want the newest driven run flagged a regression", got, err)
	}
}

// see SCENARIOS VU-13: a feature with no runs is empty when the map names it and ErrNoFeature when it does not.
func TestVU13HistoryOfUnrunFeature(t *testing.T) {
	r := newRig(t, true)
	r.baseMap()
	ctx := context.Background()
	got, err := r.svc.History(ctx, viewtest.Project, "billing", 0)
	if err != nil || len(got.Runs) != 0 {
		t.Errorf("History = %+v, %v; want an empty history", got, err)
	}
	if _, err := r.svc.History(ctx, viewtest.Project, "ghost", 0); !errors.Is(err, ErrNoFeature) {
		t.Errorf("err = %v, want ErrNoFeature", err)
	}
}

// see SCENARIOS VU-16: an unreadable git, skill or store is an error, never an empty gap list.
func TestVU16UnreadableIsAnError(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("boom")
	cases := map[string]func(r *rig){
		"rev_parse": func(r *rig) { r.git.Err["rev-parse --verify origin/main"] = boom },
		"ls_tree":   func(r *rig) { r.git.Err["ls-tree -r --name-only "+viewtest.BaseSHA] = boom },
		"show":      func(r *rig) { r.git.Err["show "+viewtest.BaseSHA+":"+viewtest.FeatureDir()+"/login.md"] = boom },
		"store":     func(r *rig) { r.rd.err = boom },
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, true)
			r.baseMap()
			breakIt(r)
			got, err := r.svc.Project(ctx, viewtest.Project)
			if !errors.Is(err, boom) || got.Gaps != nil {
				t.Errorf("Project = %+v, %v; want the error and no gaps", got, err)
			}
		})
	}
	t.Run("skill_without_features", func(t *testing.T) {
		r := newRig(t, true)
		r.git.Base([]string{"a.go"}, nil)
		if _, err := r.svc.Project(ctx, viewtest.Project); !errors.Is(err, ErrSkill) {
			t.Errorf("err = %v, want ErrSkill", err)
		}
	})
	t.Run("invalid_feature_file", func(t *testing.T) {
		r := newRig(t, true)
		r.git.Base([]string{"a.go"}, map[string]string{"x.md": "no frontmatter"})
		if _, err := r.svc.Project(ctx, viewtest.Project); !errors.Is(err, ErrSkill) {
			t.Errorf("err = %v, want ErrSkill", err)
		}
	})
	t.Run("task_diff_unreadable", func(t *testing.T) {
		r := newRig(t, true)
		r.rd.runs = []model.VerifyRun{vrun(1, model.VerifyPass, "")}
		r.git.Err["diff --name-only "+viewtest.BaseSHA+"...h1"] = boom
		if _, err := r.svc.Task(ctx, "t1"); !errors.Is(err, boom) {
			t.Errorf("err = %v, want the git error", err)
		}
	})
	t.Run("history_store", func(t *testing.T) {
		r := newRig(t, true)
		r.rd.err = boom
		if _, err := r.svc.History(ctx, viewtest.Project, "login", 0); !errors.Is(err, boom) {
			t.Errorf("err = %v, want the store error", err)
		}
	})
}

// see SCENARIOS VU-18: the base tree is listed once per base commit and again when the base moves.
func TestVU18TreeCachedPerBaseSHA(t *testing.T) {
	r := newRig(t, true)
	r.baseMap()
	ctx := context.Background()
	for range 3 {
		if _, err := r.svc.Project(ctx, viewtest.Project); err != nil {
			t.Fatal(err)
		}
	}
	ls := "ls-tree -r --name-only " + viewtest.BaseSHA
	if n := r.git.Calls(ls); n != 1 {
		t.Errorf("ls-tree ran %d times for one base commit, want 1", n)
	}
	r.git.Tree("b2b2b2", []string{"web/login.go"}, map[string]string{
		"login.md": viewtest.Feature("login", []string{"web/login.go"}, ""),
	})
	r.git.Out["rev-parse --verify origin/main"] = "b2b2b2\n"
	got, err := r.svc.Project(ctx, viewtest.Project)
	if err != nil || got.BaseSHA != "b2b2b2" || len(got.Gaps.Unmapped) != 0 {
		t.Errorf("after the base moved: %+v, %v; want the new tree", got, err)
	}
}

// see SCENARIOS VU-17: the board summary counts the projects' features that last failed and names the newest run.
func TestVU17Summary(t *testing.T) {
	ctx := context.Background()
	t.Run("not_configured_has_none", func(t *testing.T) {
		r := newRig(t, false)
		got, err := r.svc.Summary(ctx, viewtest.Project)
		if err != nil || got != nil {
			t.Errorf("Summary = %+v, %v; want nil", got, err)
		}
	})
	t.Run("a_project_the_config_dropped_has_none", func(t *testing.T) {
		r := newRig(t, true)
		got, err := r.svc.Summary(ctx, "delta")
		if err != nil || got != nil {
			t.Errorf("Summary = %+v, %v; want nil without an error", got, err)
		}
	})
	t.Run("counts_failing_features", func(t *testing.T) {
		r := newRig(t, true)
		r.rd.runs = []model.VerifyRun{
			vrun(2, model.VerifyFail, "", feat("login", model.FeatureFail), feat("billing", model.FeaturePass)),
			vrun(1, model.VerifyPass, "", feat("login", model.FeaturePass), feat("billing", model.FeatureFail)),
		}
		got, err := r.svc.Summary(ctx, viewtest.Project)
		if err != nil || got == nil || got.Failing != 1 || got.Last == nil || got.Last.Run != "r2" {
			t.Errorf("Summary = %+v, %v; want 1 failing, last r2", got, err)
		}
	})
	t.Run("store_error", func(t *testing.T) {
		r := newRig(t, true)
		r.rd.err = errors.New("boom")
		if _, err := r.svc.Summary(ctx, viewtest.Project); err == nil {
			t.Error("Summary hid a store error")
		}
	})
}

// see SCENARIOS VU-14: ContentType serves terminal captures as text/plain and refuses unknown extensions.
func TestVU14ContentType(t *testing.T) {
	for _, tc := range []struct {
		kind verify.Kind
		name string
		want string
		ok   bool
	}{
		{verify.KindTerminal, "cap.html", "text/plain; charset=utf-8", true},
		{verify.KindTerminal, "cap", "text/plain; charset=utf-8", true},
		{verify.KindScreenshot, "a.PNG", "image/png", true},
		{verify.KindSideEffect, "out.json", "application/json", true},
		{verify.KindSideEffect, "page.html", "", false},
		{verify.KindScreenshot, "x.svg", "", false},
	} {
		got, ok := ContentType(tc.kind, tc.name)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ContentType(%s, %s) = %q, %v; want %q, %v", tc.kind, tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

// see SCENARIOS VU-15: ReadAttempt names a missing manifest, and a gone directory is ErrSwept.
func TestVU15ReadAttempt(t *testing.T) {
	if _, err := ReadAttempt(filepath.Join(t.TempDir(), "gone")); !errors.Is(err, ErrSwept) {
		t.Errorf("gone dir = %v, want ErrSwept", err)
	}
	empty := t.TempDir()
	_, err := ReadAttempt(empty)
	if err == nil || errors.Is(err, ErrSwept) {
		t.Errorf("dir without a manifest = %v, want a read error that is not ErrSwept", err)
	}
}
