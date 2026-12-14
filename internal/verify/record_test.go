package verify_test

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/verify"
)

const (
	vuFailFeature = `{"name":"login","verdict":"fail","reasons":["button dead"]}`
	vuPassFeature = `{"name":"login","verdict":"pass","reasons":[]}`
)

func vuVerdict(verdict, features string) string {
	return `{"verdict":"` + verdict + `","reasons":["why"],"features":[` + features + `]}`
}

func (r *rig) runWith(verdict string) {
	r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		r.writeRun(verdict, r.manifest(entry{vShot, vKindShot, vFeature}))
		return runtime.Result{Stdout: []byte(vOKJSON)}, nil
	}
}

// see SCENARIOS VU-1: the per-feature results are parsed, returned and stored with the run.
func TestVU1PerFeatureResultsParsedAndRecorded(t *testing.T) {
	r := newRig(t)
	r.runWith(vuVerdict("fail", vuFailFeature))
	res, err := r.verify()
	if err != nil {
		t.Fatal(err)
	}
	want := []model.FeatureResult{{Name: "login", Verdict: model.FeatureFail, Reasons: []string{"button dead"}}}
	if diff := cmp.Diff(want, res.FeatureResults); diff != "" {
		t.Errorf("Result.FeatureResults (-want +got):\n%s", diff)
	}
	wantRow := model.VerifyRun{Project: vProject, TaskID: vTask, RunID: vRun, PR: vNumber, Head: vHead, BaseSHA: vBase,
		Verdict: model.VerifyFail, Features: want, EvidenceDir: r.req.Evidence}
	if diff := cmp.Diff([]model.VerifyRun{wantRow}, r.events.rows); diff != "" {
		t.Errorf("recorded rows (-want +got):\n%s", diff)
	}
	if len(r.forge.statuses) != 1 || r.forge.statuses[0].State != forge.StatusFailure {
		t.Errorf("statuses = %+v, want one failure", r.forge.statuses)
	}
}

// see SCENARIOS VU-1: a pass with passing and skipped features is recorded too; a verify.json without the list stays valid.
func TestVU1PassAndLegacyVerdictRecorded(t *testing.T) {
	for name, verdict := range map[string]string{
		"pass with a feature": vuVerdict("pass", vuPassFeature),
		"no list":             vPassJSON,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.runWith(verdict)
			if _, err := r.verify(); err != nil {
				t.Fatal(err)
			}
			if len(r.events.rows) != 1 || r.events.rows[0].Verdict != model.VerifyPass {
				t.Fatalf("rows = %+v, want one pass row", r.events.rows)
			}
		})
	}
}

// see SCENARIOS VU-2: the run verdict must agree with the feature results; a mismatch is unreadable, posts nothing, stores nothing.
func TestVU2MismatchedVerdictRejected(t *testing.T) {
	for name, verdict := range map[string]string{
		"pass with a failed feature":  vuVerdict("pass", vuFailFeature),
		"fail with no failed feature": vuVerdict("fail", vuPassFeature),
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.runWith(verdict)
			_, err := r.verify()
			if !errors.Is(err, verify.ErrUnreadable) {
				t.Fatalf("err = %v, want ErrUnreadable", err)
			}
			if len(r.forge.statuses) != 0 || len(r.events.rows) != 0 {
				t.Errorf("statuses %+v, rows %+v: want none", r.forge.statuses, r.events.rows)
			}
		})
	}
}

// see SCENARIOS VU-3: a feature outside the selected set, a repeated one, an unknown verdict or a failure without reasons is unreadable.
func TestVU3InvalidFeatureResultsRejected(t *testing.T) {
	for name, feats := range map[string]string{
		"not selected":    `{"name":"billing","verdict":"pass","reasons":[]}`,
		"twice":           vuPassFeature + `,` + vuPassFeature,
		"unknown verdict": `{"name":"login","verdict":"maybe","reasons":[]}`,
		"fail no reasons": `{"name":"login","verdict":"fail","reasons":[]}`,
		"unknown field":   `{"name":"login","verdict":"pass","reasons":[],"x":1}`,
		"empty name":      `{"name":"","verdict":"pass","reasons":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.runWith(vuVerdict("skill_broken", feats))
			_, err := r.verify()
			if !errors.Is(err, verify.ErrUnreadable) {
				t.Fatalf("err = %v, want ErrUnreadable", err)
			}
			if len(r.events.rows) != 0 {
				t.Errorf("rows = %+v, want none", r.events.rows)
			}
		})
	}
}

// see SCENARIOS VU-3: an unreadable verify.json stores no row.
func TestVU3UnreadableVerifyJSONStoresNothing(t *testing.T) {
	r := newRig(t)
	r.runWith(`{"verdict":`)
	if _, err := r.verify(); !errors.Is(err, verify.ErrUnreadable) {
		t.Fatalf("err = %v, want ErrUnreadable", err)
	}
	if len(r.events.rows) != 0 || len(r.forge.statuses) != 0 {
		t.Errorf("rows %+v, statuses %+v: want none", r.events.rows, r.forge.statuses)
	}
}

// see SCENARIOS VU-7: a run that cannot write its row is an error and posts no verdict.
func TestVU7RowWriteFailurePostsNothing(t *testing.T) {
	r := newRig(t)
	errDisk := errors.New("disk full")
	r.events.rowErr = errDisk
	_, err := r.verify()
	if !errors.Is(err, errDisk) {
		t.Fatalf("err = %v, want the store error", err)
	}
	if len(r.forge.statuses) != 0 {
		t.Errorf("statuses = %+v, want none", r.forge.statuses)
	}
	r.assertLockFreed()
}

// see SCENARIOS VU-9: a head that needs no run (docs only) is recorded as a pass without features or evidence directory.
func TestVU9DocsOnlyRecorded(t *testing.T) {
	r := newRig(t)
	r.forge.files = []string{"docs/a.md"}
	if _, err := r.verify(); err != nil {
		t.Fatal(err)
	}
	if len(r.events.rows) != 1 {
		t.Fatalf("rows = %+v, want one", r.events.rows)
	}
	if got := r.events.rows[0]; got.Verdict != model.VerifyPass || len(got.Features) != 0 || got.EvidenceDir != "" {
		t.Errorf("row = %+v, want a pass with no features and no evidence dir", got)
	}
}

// see SCENARIOS VU-7: a base branch that cannot be resolved is an error before any worktree, status or row.
func TestVU7UnreadableBaseStopsTheRun(t *testing.T) {
	r := newRig(t)
	r.runner.failOn["rev-parse-base"] = errForge
	if _, err := r.verify(); !errors.Is(err, errForge) {
		t.Fatalf("err = %v, want the git error", err)
	}
	if len(r.forge.statuses) != 0 || len(r.events.rows) != 0 {
		t.Errorf("statuses %+v, rows %+v: want none", r.forge.statuses, r.events.rows)
	}
	r.assertLockFreed()
}
