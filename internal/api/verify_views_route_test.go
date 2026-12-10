package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/internal/verifyview"
	"github.com/polandy/fanin/internal/verifyview/viewtest"
)

const (
	vvTask    = "t1"
	vvLogin   = "login"
	vvLoginGo = "web/login.go"
	vvCapTxt  = "cap.txt"
	vvShot    = "shot.png"
	vvPlain   = "text/plain; charset=utf-8"
	vvLoginMD = "## User path\nOpen the page, log in.\n\n## Gotchas\n- needs a seeded user\n"
)

// vvEnv is an API server whose verify views read a scripted git and the real store.
type vvEnv struct {
	*env
	git *viewtest.Git
}

func newVVEnv(t *testing.T, withVerify bool) *vvEnv {
	t.Helper()
	g := viewtest.NewGit()
	e := newEnvConfig(t, func(c *Config) {
		vcfg := viewtest.Config(t.TempDir(), withVerify)
		vcfg.Projects = append(vcfg.Projects, config.Project{Name: projGamma, Base: viewtest.Base, Path: t.TempDir()})
		svc, err := verifyview.New(verifyview.Deps{Config: vcfg, Runner: g, Reader: c.Source})
		if err != nil {
			t.Fatal(err)
		}
		c.VerifyViews = svc
	})
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: vvTask, Project: projAlpha, Title: "t", Shape: model.ShapePR})
	})
	return &vvEnv{env: e, git: g}
}

func (e *vvEnv) baseMap() {
	e.git.Base([]string{vvLoginGo, "web/billing.go", "tools/x.go"}, map[string]string{
		"login.md":   viewtest.Feature("login", []string{vvLoginGo}, vvLoginMD),
		"billing.md": viewtest.Feature("billing", []string{"web/billing.go"}, ""),
	})
}

func (e *vvEnv) record(t *testing.T, r model.VerifyRun) {
	t.Helper()
	e.clk.Advance(time.Minute)
	r.Project, r.TaskID, r.BaseSHA = projAlpha, vvTask, viewtest.BaseSHA
	if err := e.st.RecordVerifyRun(context.Background(), r); err != nil {
		t.Fatal(err)
	}
}

func (e *vvEnv) diff(head, files string) {
	e.git.Out["diff --name-only "+viewtest.BaseSHA+"..."+head] = files
}

func vvFeat(name string, v model.FeatureVerdict) model.FeatureResult {
	return model.FeatureResult{Name: name, Verdict: v, Reasons: []string{name + " " + string(v)}}
}

// golden compares body, indented, with testdata/<name>.golden.json.
func golden(t *testing.T, name string, body []byte) {
	t.Helper()
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
	got, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", name+".golden.json")
	if *update {
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden: %v; run go test ./internal/api -update", err)
	}
	if diff := cmp.Diff(string(want), string(got)); diff != "" {
		t.Errorf("%s (-want +got):\n%s", name, diff)
	}
}

func (e *vvEnv) get(t *testing.T, path string, want int) []byte {
	t.Helper()
	resp := e.do(t, http.MethodGet, path, ownerToken, nil)
	if resp.StatusCode != want {
		t.Fatalf("GET %s = %d, want %d: %s", path, resp.StatusCode, want, resp.Body)
	}
	return resp.Body
}

// vvEvidence writes attempt 1 of a run's evidence: data by file name, listed with the right size and hash.
func vvEvidence(t *testing.T, kinds map[string]verify.Kind, data map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "1")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var files []verify.EvidenceFile
	for _, name := range slices.Sorted(maps.Keys(data)) {
		body := data[name]
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(body))
		files = append(files, verify.EvidenceFile{Name: name, Kind: kinds[name], Feature: vvLogin, Bytes: int64(len(body)),
			SHA256: hex.EncodeToString(sum[:])})
	}
	m, err := json.Marshal(map[string]any{"head": "h1", "files": files})
	if err != nil {
		t.Fatal(err)
	}
	for name, doc := range map[string]string{verify.ManifestFile: string(m), verify.VerdictFile: `{"verdict":"pass","reasons":["login works"]}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// see SCENARIOS VU-10, VU-11: the project view matches its golden files: never verified, verified and not configured.
func TestVerifyProjectViewGoldenVU10(t *testing.T) {
	t.Run("never_verified", func(t *testing.T) {
		e := newVVEnv(t, true)
		e.baseMap()
		golden(t, "verify.project.never_verified", e.get(t, "/api/v1/projects/alpha/verify", http.StatusOK))
	})
	t.Run("verified", func(t *testing.T) {
		e := newVVEnv(t, true)
		e.baseMap()
		e.record(t, model.VerifyRun{RunID: "r1", Head: "h1", Verdict: model.VerifyPass,
			Features: []model.FeatureResult{vvFeat("login", model.FeaturePass)}})
		e.record(t, model.VerifyRun{RunID: "r2", Head: "h2", Verdict: model.VerifyFail,
			Features: []model.FeatureResult{vvFeat("login", model.FeatureFail)}})
		golden(t, "verify.project.verified", e.get(t, "/api/v1/projects/alpha/verify", http.StatusOK))
	})
	t.Run("not_configured", func(t *testing.T) {
		e := newVVEnv(t, false)
		golden(t, "verify.project.not_configured", e.get(t, "/api/v1/projects/alpha/verify", http.StatusOK))
	})
	t.Run("unknown_project", func(t *testing.T) {
		e := newVVEnv(t, true)
		e.get(t, "/api/v1/projects/nope/verify", http.StatusNotFound)
	})
}

// see SCENARIOS VU-12: the task view matches its golden files for every state.
func TestVerifyTaskViewGoldenVU12(t *testing.T) {
	t.Run("never_verified", func(t *testing.T) {
		e := newVVEnv(t, true)
		golden(t, "verify.task.never_verified", e.get(t, "/api/v1/tasks/t1/verify", http.StatusOK))
	})
	t.Run("not_configured", func(t *testing.T) {
		e := newVVEnv(t, false)
		golden(t, "verify.task.not_configured", e.get(t, "/api/v1/tasks/t1/verify", http.StatusOK))
	})
	t.Run("verified_with_evidence", func(t *testing.T) {
		e := newVVEnv(t, true)
		e.baseMap()
		dir := vvEvidence(t, map[string]verify.Kind{vvCapTxt: verify.KindTerminal, vvShot: verify.KindScreenshot},
			map[string]string{vvCapTxt: "ok", vvShot: "png"})
		e.record(t, model.VerifyRun{RunID: "r1", Head: "h1", Verdict: model.VerifyPass, EvidenceDir: dir,
			Features: []model.FeatureResult{vvFeat("login", model.FeaturePass)}})
		e.diff("h1", vvLoginGo+"\n")
		golden(t, "verify.task.verified", e.get(t, "/api/v1/tasks/t1/verify", http.StatusOK))
	})
	t.Run("skill_broken", func(t *testing.T) {
		e := newVVEnv(t, true)
		e.baseMap()
		e.record(t, model.VerifyRun{RunID: "r1", Head: "h1", Verdict: model.VerifySkillBroken})
		e.diff("h1", vvLoginGo+"\n")
		golden(t, "verify.task.skill_broken", e.get(t, "/api/v1/tasks/t1/verify", http.StatusOK))
	})
	t.Run("bootstrap", func(t *testing.T) {
		e := newVVEnv(t, true)
		e.record(t, model.VerifyRun{RunID: "r1", Head: "h1", Verdict: model.VerifyPass})
		e.diff("h1", ".claude/skills/"+viewtest.Skill+"/SKILL.md\n")
		golden(t, "verify.task.bootstrap", e.get(t, "/api/v1/tasks/t1/verify", http.StatusOK))
	})
	t.Run("docs_only", func(t *testing.T) {
		e := newVVEnv(t, true)
		e.record(t, model.VerifyRun{RunID: "r1", Head: "h1", Verdict: model.VerifyPass})
		e.diff("h1", "docs/a.md\n")
		golden(t, "verify.task.docs_only", e.get(t, "/api/v1/tasks/t1/verify", http.StatusOK))
	})
	t.Run("swept", func(t *testing.T) {
		e := newVVEnv(t, true)
		e.baseMap()
		e.record(t, model.VerifyRun{RunID: "r1", Head: "h1", Verdict: model.VerifyPass,
			EvidenceDir: filepath.Join(t.TempDir(), "gone", "1"), Features: []model.FeatureResult{vvFeat("login", model.FeaturePass)}})
		e.diff("h1", vvLoginGo+"\n")
		golden(t, "verify.task.swept", e.get(t, "/api/v1/tasks/t1/verify", http.StatusOK))
	})
	t.Run("map_source_head", func(t *testing.T) {
		e := newVVEnv(t, true)
		e.baseMap()
		e.git.Tree("h1", []string{vvLoginGo}, map[string]string{
			"login.md": viewtest.Feature("login", []string{vvLoginGo}, vvLoginMD)})
		e.record(t, model.VerifyRun{RunID: "r1", Head: "h1", Verdict: model.VerifyFail,
			Features: []model.FeatureResult{vvFeat("login", model.FeatureFail)}})
		e.diff("h1", vvLoginGo+"\n"+viewtest.FeatureDir()+"/login.md\n")
		golden(t, "verify.task.map_head", e.get(t, "/api/v1/tasks/t1/verify", http.StatusOK))
	})
	t.Run("unknown_task_and_bad_id", func(t *testing.T) {
		e := newVVEnv(t, true)
		e.get(t, "/api/v1/tasks/zz/verify", http.StatusNotFound)
		e.get(t, "/api/v1/tasks/a%20b/verify", http.StatusBadRequest)
	})
}

// see SCENARIOS VU-13: the history view matches its golden file and flags the regression; a bad limit is a 400.
func TestVerifyHistoryViewGoldenVU13(t *testing.T) {
	e := newVVEnv(t, true)
	e.baseMap()
	for i, v := range []model.FeatureVerdict{model.FeatureFail, model.FeaturePass, model.FeatureFail} {
		n := string(rune('1' + i))
		e.record(t, model.VerifyRun{RunID: model.RunID("r" + n), Head: "h" + n, Verdict: model.VerifyPass,
			Features: []model.FeatureResult{vvFeat("login", v)}})
	}
	golden(t, "verify.history", e.get(t, "/api/v1/projects/alpha/verify/features/login/history", http.StatusOK))
	var h wire.VerifyHistory
	if err := json.Unmarshal(e.get(t, "/api/v1/projects/alpha/verify/features/login/history?limit=1", http.StatusOK), &h); err != nil {
		t.Fatal(err)
	}
	if len(h.Runs) != 1 || !h.Regression {
		t.Errorf("limit=1 gave %d runs, regression %v; want the newest run, flagged", len(h.Runs), h.Regression)
	}
	for _, bad := range []string{"0", "x", "9999"} {
		e.get(t, "/api/v1/projects/alpha/verify/features/login/history?limit="+bad, http.StatusBadRequest)
	}
	e.get(t, "/api/v1/projects/alpha/verify/features/ghost/history", http.StatusNotFound)
	if body := e.get(t, "/api/v1/projects/alpha/verify/features/billing/history", http.StatusOK); !strings.Contains(string(body), `"runs": []`) &&
		!strings.Contains(string(body), `"runs":[]`) {
		t.Errorf("a feature without runs must list none: %s", body)
	}
}

// see SCENARIOS VU-16: an unreadable git or a missing service is a 5xx, never an empty gap list.
func TestVerifyViewsFailLoudlyVU16(t *testing.T) {
	boom := errors.New("fatal: bad object")
	t.Run("git_rev_parse", func(t *testing.T) {
		e := newVVEnv(t, true)
		e.baseMap()
		e.git.Err["rev-parse --verify origin/main"] = boom
		body := e.get(t, "/api/v1/projects/alpha/verify", http.StatusInternalServerError)
		if strings.Contains(string(body), "unmapped") {
			t.Errorf("a failed read answered gaps: %s", body)
		}
	})
	t.Run("git_ls_tree", func(t *testing.T) {
		e := newVVEnv(t, true)
		e.baseMap()
		e.git.Err["ls-tree -r --name-only "+viewtest.BaseSHA] = boom
		e.get(t, "/api/v1/projects/alpha/verify", http.StatusInternalServerError)
	})
	t.Run("skill_without_features", func(t *testing.T) {
		e := newVVEnv(t, true)
		e.git.Base([]string{"a.go"}, nil)
		e.get(t, "/api/v1/projects/alpha/verify", http.StatusInternalServerError)
	})
	t.Run("task_diff", func(t *testing.T) {
		e := newVVEnv(t, true)
		e.record(t, model.VerifyRun{RunID: "r1", Head: "h1", Verdict: model.VerifyPass})
		e.git.Err["diff --name-only "+viewtest.BaseSHA+"...h1"] = boom
		e.get(t, "/api/v1/tasks/t1/verify", http.StatusInternalServerError)
	})
	t.Run("without_the_service", func(t *testing.T) {
		e := newEnv(t)
		for _, p := range []string{"/api/v1/projects/alpha/verify", "/api/v1/tasks/t1/verify",
			"/api/v1/projects/alpha/verify/features/login/history"} {
			if resp := e.do(t, http.MethodGet, p, ownerToken, nil); resp.StatusCode != http.StatusInternalServerError {
				t.Errorf("GET %s = %d, want 500", p, resp.StatusCode)
			}
		}
	})
}

// see SCENARIOS VU-17: the board carries a small verify summary per configured project, none without the service.
func TestBoardVerifySummaryVU17(t *testing.T) {
	e := newVVEnv(t, true)
	e.record(t, model.VerifyRun{RunID: "r1", Head: "h1", Verdict: model.VerifyFail,
		Features: []model.FeatureResult{vvFeat("login", model.FeatureFail), vvFeat("billing", model.FeaturePass)}})
	byProject := map[string]*wire.BoardVerify{}
	for _, b := range snapshot(t, e.env).Board {
		byProject[b.Project] = b.Verify
	}
	if v := byProject[projAlpha]; v == nil || v.Failing != 1 || v.Last == nil || v.Last.Run != "r1" {
		t.Errorf("alpha summary = %+v, want 1 failing and last r1", v)
	}
	if v := byProject[projGamma]; v != nil {
		t.Errorf("gamma has no verify_run but got %+v", v)
	}
	plain := newEnv(t)
	for _, b := range snapshot(t, plain).Board {
		if b.Verify != nil {
			t.Errorf("project %s has a summary without the service", b.Project)
		}
	}
}
