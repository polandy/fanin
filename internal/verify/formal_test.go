package verify_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

const (
	fArea      = "gate-loop"
	fSync      = "abcdef1"
	fCovered   = "internal/gate/loop.go"
	fSkillFile = ".claude/skills/formal-verify-gate-loop/coverage.md"
	fTimeout   = 20 * time.Minute
	fCoverage  = "---\nproperty: gate_loop_liveness\nstatement: gating reaches a read\nharm: a gate that never ends\n" +
		"tool: tla\ntool_version: \"1.8\"\ncommand: make tla\nbounds: one run, two results\nassumptions: fair timer\n" +
		"files: [\"internal/gate/**\"]\nfunctions: [fireGate]\nsync_commit: " + fSync + "\n---\nnotes\n"
)

type vFormalStore struct {
	rows []model.FormalResult
	err  error
}

func (s *vFormalStore) RecordFormalResult(_ context.Context, r model.FormalResult) error {
	if s.err != nil {
		return s.err
	}
	s.rows = append(s.rows, r)
	return nil
}

type vMaint struct {
	got []verify.MaintenanceRequest
	err error
}

func (m *vMaint) Maintain(_ context.Context, r verify.MaintenanceRequest) error {
	m.got = append(m.got, r)
	return m.err
}

type formalRig struct {
	*rig
	store *vFormalStore
	maint *vMaint
	// changedSinceSync is what git diff sync..head answers.
	changedSinceSync string
}

// newFormalRig is a rig whose project has the area fArea, covering internal/gate/**, and a diff that touches it.
func newFormalRig(t *testing.T) *formalRig {
	t.Helper()
	f := &formalRig{rig: newRig(t), store: &vFormalStore{}, maint: &vMaint{}}
	f.forge.files = []string{fCovered}
	f.runner.answer = f.formalAnswer
	f.v = verify.NewVerifier(headless.New(f.runner), f.runner, f.forge, f.events, f.locks,
		verify.Config{Skill: vSkill, Model: vModel, Timeout: vTimeout}).
		WithFormal(verify.FormalDeps{Timeout: fTimeout, Store: f.store, Maintenance: f.maint})
	return f
}

// agent makes the fake agent write a passing verify run with the given formal section.
func (f *formalRig) agent(section string) {
	f.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		verdict := `{"verdict":"pass","reasons":["login works"]`
		if section != "" {
			verdict += `,"formal":` + section
		}
		f.writeRun(verdict+"}", f.manifest(entry{vShot, vKindShot, vFeature}))
		return runtime.Result{Stdout: []byte(vOKJSON)}, nil
	}
}

func (f *formalRig) area(outcome, extra string) string {
	return `{"` + fArea + `":{"outcome":"` + outcome + `"` + extra + `}}`
}

func (f *formalRig) wantStatus(state forge.StatusState) forge.Status {
	f.t.Helper()
	if len(f.forge.statuses) != 1 || f.forge.statuses[0].State != state {
		f.t.Fatalf("statuses = %+v, want one %s", f.forge.statuses, state)
	}
	return f.forge.statuses[0]
}

// see SCENARIOS FV-4: a pass is green and stored, with the sync commit and head.
func TestFV4FormalPassIsGreenAndStored(t *testing.T) {
	f := newFormalRig(t)
	f.agent(f.area("pass", ""))
	res, err := f.verify()
	if err != nil {
		t.Fatal(err)
	}
	f.wantStatus(forge.StatusSuccess)
	if res.Verdict != verify.VerdictPass || !cmp.Equal(res.FormalAreas, []string{fArea}) {
		t.Errorf("result = %+v", res)
	}
	want := []model.FormalResult{{RunID: vRun, Area: fArea, Project: vProject, Outcome: model.FormalPass, Tool: "tla",
		ToolVersion: "1.8", Bounds: "gate_loop_liveness: one run, two results", SyncCommit: fSync, HeadSHA: vHead}}
	if diff := cmp.Diff(want, f.store.rows); diff != "" {
		t.Errorf("stored (-want +got):\n%s", diff)
	}
	if len(f.maint.got) != 0 {
		t.Errorf("maintenance = %+v, want none", f.maint.got)
	}
	data, err := os.ReadFile(filepath.Join(f.req.Evidence, verify.FormalDir, fArea+".json"))
	if err != nil || !strings.Contains(string(data), `"outcome": "pass"`) {
		t.Errorf("formal evidence = %q, %v", data, err)
	}
}

func TestFV4PromptNamesAreasAndContract(t *testing.T) {
	f := newFormalRig(t)
	var prompt string
	f.runner.claude = func(c runtime.Cmd) (runtime.Result, error) {
		prompt = strings.Join(c.Argv, " ")
		f.writeRun(`{"verdict":"pass","reasons":["x"],"formal":`+f.area("pass", "")+`}`,
			f.manifest(entry{vShot, vKindShot, vFeature}))
		return runtime.Result{Stdout: []byte(vOKJSON)}, nil
	}
	if _, err := f.verify(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/formal-verify-" + fArea, `"formal"`, "counterexample", "state_graph", "gate_loop_liveness"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q: %s", want, prompt)
		}
	}
}

// see SCENARIOS FV-5: a violation fails the gate, the counterexample in the description and the findings.
func TestFV5ViolationFailsWithCounterexample(t *testing.T) {
	f := newFormalRig(t)
	f.agent(f.area("violation", `,"counterexample":["worker reports","second result overwrites"],"state_graph":{"nodes":[{"id":"a","label":"gating"}],"edges":[]}`))
	res, err := f.verify()
	if err != nil {
		t.Fatal(err)
	}
	st := f.wantStatus(forge.StatusFailure)
	if !strings.Contains(st.Description, "worker reports") || !strings.Contains(st.Description, fArea) || len(st.Description) > 140 {
		t.Errorf("description = %q", st.Description)
	}
	if res.Verdict != verify.VerdictFail || len(res.Reasons) == 0 || !strings.Contains(strings.Join(res.Reasons, " "), "second result overwrites") {
		t.Errorf("result = %+v", res)
	}
	if len(f.store.rows) != 1 || f.store.rows[0].Outcome != model.FormalViolation ||
		string(f.store.rows[0].Counterexample) != `["worker reports","second result overwrites"]` ||
		!strings.Contains(string(f.store.rows[0].StateGraph), `"gating"`) {
		t.Errorf("stored = %+v", f.store.rows)
	}
	if len(f.maint.got) != 0 {
		t.Errorf("maintenance = %+v, a violation is a finding", f.maint.got)
	}
}

// see SCENARIOS FV-6: model_error and stale hand off to maintenance and are never green.
func TestFV6ModelErrorAndStaleHandOffToMaintenance(t *testing.T) {
	for _, outcome := range []string{model.FormalModelError, model.FormalStale} {
		t.Run(outcome, func(t *testing.T) {
			f := newFormalRig(t)
			f.agent(f.area(outcome, ""))
			res, err := f.verify()
			if err != nil {
				t.Fatal(err)
			}
			f.assertNoStatus()
			if res.Verdict != verify.VerdictFormalMaintenance {
				t.Errorf("verdict = %q", res.Verdict)
			}
			want := []verify.MaintenanceRequest{{Project: vProject, Area: fArea, Outcome: outcome, PR: vNumber, Head: vHead}}
			if diff := cmp.Diff(want, f.maint.got); diff != "" {
				t.Errorf("maintenance (-want +got):\n%s", diff)
			}
			if len(f.store.rows) != 1 || f.store.rows[0].Outcome != outcome {
				t.Errorf("stored = %+v", f.store.rows)
			}
			if len(f.events.rows) != 1 || f.events.rows[0].Verdict != model.VerifyFormalMaintenance {
				t.Errorf("run record = %+v", f.events.rows)
			}
		})
	}
}

func TestFV6MaintenanceHookFailureIsAnError(t *testing.T) {
	f := newFormalRig(t)
	f.maint.err = errors.New("queue down")
	f.agent(f.area("stale", ""))
	if _, err := f.verify(); err == nil || !strings.Contains(err.Error(), "queue down") {
		t.Fatalf("err = %v", err)
	}
	f.assertNoStatus()
}

// see SCENARIOS FV-10: a broken formal skill is no verdict on the head and posts nothing.
func TestFV10SkillBrokenIsNoVerdict(t *testing.T) {
	f := newFormalRig(t)
	f.agent(f.area("skill_broken", ""))
	res, err := f.verify()
	if err != nil {
		t.Fatal(err)
	}
	f.assertNoStatus()
	if res.Verdict != verify.VerdictSkillBroken || len(res.Reasons) == 0 {
		t.Errorf("result = %+v", res)
	}
	if len(f.store.rows) != 1 || f.store.rows[0].Outcome != model.FormalSkillBroken {
		t.Errorf("stored = %+v", f.store.rows)
	}
}

// see SCENARIOS FV-7: a missing or unreadable formal answer for a selected area is a fail, never a pass.
func TestFV7MissingOrUnreadableSectionFails(t *testing.T) {
	for name, section := range map[string]string{
		"no section":            "",
		"null section":          "null",
		"area missing":          `{"other":{"outcome":"pass"}}`,
		"unknown outcome":       `{"gate-loop":{"outcome":"green"}}`,
		"unknown field":         `{"gate-loop":{"outcome":"pass","note":"x"}}`,
		"violation no steps":    `{"gate-loop":{"outcome":"violation","counterexample":[]}}`,
		"pass with steps":       `{"gate-loop":{"outcome":"pass","counterexample":["x"]}}`,
		"entry not an object":   `{"gate-loop":"pass"}`,
		"section not an object": `["pass"]`,
		"graph not json":        `{"gate-loop":{"outcome":"pass","state_graph":"x"}}`,
		"graph over cap":        `{"gate-loop":{"outcome":"pass","state_graph":{"nodes":[{"id":"` + strings.Repeat("a", model.FormalStateGraphMax) + `"}]}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFormalRig(t)
			f.agent(section)
			res, err := f.verify()
			if err != nil {
				t.Fatal(err)
			}
			st := f.wantStatus(forge.StatusFailure)
			if !strings.Contains(st.Description, fArea) {
				t.Errorf("description = %q, want the area named", st.Description)
			}
			if res.Verdict != verify.VerdictFail || len(f.store.rows) != 0 || len(f.maint.got) != 0 {
				t.Errorf("result = %+v stored %+v maintenance %+v", res, f.store.rows, f.maint.got)
			}
		})
	}
}

// see SCENARIOS FV-7: a store that cannot keep the result is an error and posts nothing.
func TestFV7StoreFailureIsAnError(t *testing.T) {
	f := newFormalRig(t)
	f.store.err = errors.New("disk full")
	f.agent(f.area("pass", ""))
	if _, err := f.verify(); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v", err)
	}
	f.assertNoStatus()
}

// see SCENARIOS FV-7: coverage or git that cannot be read is an error, never a verdict.
func TestFV7UnreadableCoverageIsAnError(t *testing.T) {
	f := newFormalRig(t)
	f.runner.failOn["ls-tree"] = errors.New("git down")
	f.agent(f.area("pass", ""))
	if _, err := f.verify(); err == nil || !strings.Contains(err.Error(), "git down") {
		t.Fatalf("err = %v", err)
	}
	f.assertNoStatus()
	f.assertWorktreeGone()
}

// A covered diff past the sync commit is never green, whatever the agent says.
func TestFV6CoveredDiffPastSyncCommitIsNeverGreen(t *testing.T) {
	f := newFormalRig(t)
	f.changedSinceSync = fCovered + "\n"
	f.agent(f.area("pass", ""))
	res, err := f.verify()
	if err != nil {
		t.Fatal(err)
	}
	f.assertNoStatus()
	if res.Verdict != verify.VerdictFormalMaintenance {
		t.Errorf("verdict = %q, want %q", res.Verdict, verify.VerdictFormalMaintenance)
	}
	if len(f.store.rows) != 1 || f.store.rows[0].Outcome != model.FormalStale {
		t.Errorf("stored = %+v, want stale", f.store.rows)
	}
	if len(f.maint.got) != 1 || f.maint.got[0].Outcome != model.FormalStale {
		t.Errorf("maintenance = %+v", f.maint.got)
	}
}

// A violation outranks staleness: the worker still gets the counterexample.
func TestFV5ViolationOutranksStale(t *testing.T) {
	f := newFormalRig(t)
	f.changedSinceSync = fCovered + "\n"
	f.agent(f.area("violation", `,"counterexample":["s1"]`))
	if res, err := f.verify(); err != nil || res.Verdict != verify.VerdictFail {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	f.wantStatus(forge.StatusFailure)
}

// A failed feature outranks a formal pass; a diff outside every area runs no formal stage.
func TestFV4NoCoveredFileSelectsNoArea(t *testing.T) {
	f := newFormalRig(t)
	f.forge.files = []string{"web/app.js"}
	f.agent("")
	res, err := f.verify()
	if err != nil {
		t.Fatal(err)
	}
	f.wantStatus(forge.StatusSuccess)
	if len(res.FormalAreas) != 0 || len(f.store.rows) != 0 {
		t.Errorf("areas %v stored %+v", res.FormalAreas, f.store.rows)
	}
}

func TestFV4FeatureFailOutranksFormalPass(t *testing.T) {
	f := newFormalRig(t)
	f.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		f.writeRun(`{"verdict":"fail","reasons":["broken"],"formal":`+f.area("pass", "")+`}`,
			f.manifest(entry{vShot, vKindShot, vFeature}))
		return runtime.Result{Stdout: []byte(vOKJSON)}, nil
	}
	res, err := f.verify()
	if err != nil {
		t.Fatal(err)
	}
	f.wantStatus(forge.StatusFailure)
	if res.Verdict != verify.VerdictFail {
		t.Errorf("verdict = %q", res.Verdict)
	}
}

// see SCENARIOS FV-10: a run killed at its bound is a fail with the reason; the bound adds formal_verify.timeout.
func TestFV10TimeoutIsAFailWithReason(t *testing.T) {
	f := newFormalRig(t)
	f.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		f.write0()
		return runtime.Result{}, runtime.ErrTimeout
	}
	var timeout time.Duration
	f.runner.answer = func(cmd runtime.Cmd) (runtime.Result, bool) {
		if cmd.Argv[0] == claudeBin {
			timeout = cmd.Timeout
		}
		return f.formalAnswer(cmd)
	}
	res, err := f.verify()
	if err != nil {
		t.Fatal(err)
	}
	f.wantStatus(forge.StatusFailure)
	if res.Verdict != verify.VerdictFail || !strings.Contains(strings.Join(res.Reasons, " "), "formal_verify.timeout") {
		t.Errorf("result = %+v", res)
	}
	if timeout != vTimeout+fTimeout {
		t.Errorf("run bound = %s, want %s", timeout, vTimeout+fTimeout)
	}
}

// formalAnswer is the rig's git answer for the formal reads.
func (f *formalRig) formalAnswer(cmd runtime.Cmd) (runtime.Result, bool) {
	if cmd.Argv[0] != gitBin || len(cmd.Argv) < 2 {
		return runtime.Result{}, false
	}
	switch cmd.Argv[1] {
	case "ls-tree":
		return runtime.Result{Stdout: []byte(fSkillFile + "\n")}, true
	case "show":
		return runtime.Result{Stdout: []byte(fCoverage)}, true
	case "diff":
		return runtime.Result{Stdout: []byte(f.changedSinceSync)}, true
	}
	return runtime.Result{}, false
}

// see SCENARIOS FV-9: a diff only under a formal skill is exempt; one that also touches code is verified.
func TestFV9FormalSkillDiffIsBootstrap(t *testing.T) {
	f := newFormalRig(t)
	f.forge.files = []string{fSkillFile, ".claude/skills/formal-verify-gate-loop/SKILL.md"}
	res, err := f.verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != featuremap.Exempt {
		t.Errorf("mode = %q", res.Mode)
	}
	if st := f.wantStatus(forge.StatusSuccess); st.Description != "bootstrap" {
		t.Errorf("description = %q", st.Description)
	}
	if f.runner.has(claudeBin) {
		t.Error("claude ran for a bootstrap diff")
	}
	f2 := newFormalRig(t)
	f2.forge.files = []string{fSkillFile, fCovered}
	f2.agent(f2.area("pass", ""))
	if res, err := f2.verify(); err != nil || res.Mode != featuremap.Run {
		t.Errorf("mixed diff: mode %q err %v", res.Mode, err)
	}
}
