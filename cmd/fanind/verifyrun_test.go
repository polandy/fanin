package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/internal/verify"
)

const (
	vfPR     = 7
	vfHead   = "abc1234def5678"
	vfBranch = "feat/x"
)

// vfForge answers one open PR and records the statuses posted on it.
type vfForge struct {
	forge.Forge
	pr     forge.PR
	posted []forge.Status
}

func (f *vfForge) PR(context.Context, string, int) (forge.PR, error) { return f.pr, nil }

func (f *vfForge) Files(context.Context, string, int) ([]string, error) { return nil, nil }

func (f *vfForge) PostStatus(_ context.Context, st forge.Status) error {
	f.posted = append(f.posted, st)
	return nil
}

// vfRig is the verify seam of cfg's project name on a scripted runner and a real store.
func vfRig(t *testing.T, cfg config.Config, name string) (*verifyRuns, *vfForge, *testutil.RecordingRunner, config.Project) {
	t.Helper()
	f := &vfForge{pr: forge.PR{Number: vfPR, State: forge.StateOpen, HeadSHA: vfHead, HeadBranch: vfBranch,
		BaseBranch: baseBranch}}
	res, err := forge.NewResolver(map[string]forge.Named{"f": {Kind: forge.KindGitHub, Client: f}},
		map[string]string{name: "f"})
	if err != nil {
		t.Fatal(err)
	}
	st := storetest.Open(t, clock.NewManual(t0))
	r := testutil.NewRecordingRunner(t)
	for i := range cfg.Projects {
		cfg.Projects[i].VerifyRun = &config.VerifyRun{Skill: "verify-web", Model: "m", Timeout: config.Duration(time.Minute)}
	}
	p, ok := cfg.Project(name)
	if !ok {
		t.Fatalf("no project %s", name)
	}
	return newVerifyRuns(&forges{res: res, runner: r, live: cfg}, r, st, t.TempDir()), f, r, p
}

// see SCENARIOS VF-61: the verify run of a task on a worker host uses the control host's clone, and a head that clone
// cannot fetch is an error without a status.
func TestVF61TheVerifyRunStaysInTheControlHostsClone(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cfg     config.Config
		project string
		host    string
	}{
		{"VF-61_a_task_on_a_worker_host", hpConfig(), hgLocal, hgHost},
		{"VF-61_a_task_on_the_control_host", hpConfig(), hgLocal, config.HostLocal},
		{"VF-61_a_project_on_the_control_host_alone", hgConfig(), hgLocal, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, f, r, p := vfRig(t, tc.cfg, tc.project)
			r.Expect([]string{gitBin, "-C", hgLocalDir, gitRemote, gitGetURL, gitOrigin}, testutil.Reply{Stdout: originURL})
			r.Expect([]string{gitBin, "-C", hgLocalDir, "fetch", "-q", gitOrigin, vfBranch, baseBranch},
				testutil.Reply{ExitCode: 1, Stderr: "fatal: couldn't find remote ref"})
			_, err := v.Verify(t.Context(), p.OnHost(tc.host), model.Run{ID: "r-1", TaskID: "t1"}, vfPR, vfHead)
			var exit *runtime.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("Verify error = %v, want the failed fetch", err)
			}
			r.Done()
			if len(f.posted) != 0 {
				t.Errorf("statuses = %+v, want none: a head that cannot be fetched is no verdict", f.posted)
			}
		})
	}
}

// see SCENARIOS VF-10
func TestVerifyRunsWithoutVerifyRunIsAnError(t *testing.T) {
	v := &verifyRuns{}
	_, err := v.Verify(context.Background(), config.Project{Name: project}, model.Run{}, 7, "abc1234")
	if !errors.Is(err, runtime.ErrInvalidSpec) {
		t.Errorf("Verify error = %v, want %v", err, runtime.ErrInvalidSpec)
	}
}

// see SCENARIOS VF-49
func TestVF49RetryOnTheSameHeadGetsAFreshEvidenceDir(t *testing.T) {
	v := &verifyRuns{runsDir: t.TempDir()}
	first, err := v.attemptDir("r-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(first, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{verify.VerdictFile, verify.ManifestFile} {
		if err := os.WriteFile(filepath.Join(first, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	second, err := v.attemptDir("r-1")
	if err != nil {
		t.Fatal(err)
	}
	if second == first {
		t.Fatalf("retry reuses %s, want a fresh directory", first)
	}
	if rel, err := filepath.Rel(filepath.Join(v.runsDir, "r-1", sched.EvidenceDirName), second); err != nil || !filepath.IsLocal(rel) {
		t.Errorf("attempt dir %s is not below the run's evidence directory", second)
	}
	if ents, err := os.ReadDir(second); err != nil || len(ents) != 0 {
		t.Errorf("fresh attempt dir holds %v (err %v), want empty", ents, err)
	}
	if _, err := os.Stat(filepath.Join(first, verify.VerdictFile)); err != nil {
		t.Errorf("first attempt's verdict is gone: %v", err)
	}
}
