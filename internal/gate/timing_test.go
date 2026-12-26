package gate_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

const specTS = "tests/e2e/a.spec.ts"

func timed(t gate.Target) gate.Target {
	t.TimingCheck = true
	return t
}

// timeoutOnly is the shape of honeycomb #894: test.slow() and a longer wait, nothing else.
var timeoutOnly = onePatch(specTS, "+\ttest.slow()\n-\tawait expect(done).toBeVisible()\n"+
	"+\tawait expect(done).toBeVisible({ timeout: 60_000 })\n")

// see SCENARIOS QL-39
func TestQL39TimingOnlyDiffIsRed(t *testing.T) {
	want := redAt(gate.CauseTimingFix, specTS+": test.slow()",
		specTS+": await expect(done).toBeVisible({ timeout: 60_000 })", gate.TimingFixReason)
	forges := map[string]struct {
		pr     forge.PR
		target gate.Target
	}{
		forgeGH:       {openPR(), githubTarget()},
		forgeGT:       {openPR(check("ci", forge.CheckSuccess, 0), review(forge.CheckSuccess, 1, "")), giteaTarget()},
		"no_review":   {openPR(check("ci", forge.CheckSuccess, 0)), githubTarget()},
		"owner_paths": {openPR(), githubTarget()},
	}
	for name, fg := range forges {
		t.Run("QL-39_"+name, func(t *testing.T) {
			pf := &patchForge{fakeForge: answer(fg.pr), patches: timeoutOnly}
			tg := timed(fg.target)
			if name == "owner_paths" {
				tg.OwnerPathsFile = ".fanin/owner-paths"
			}
			got, err := gate.Read(context.Background(), pf, tg)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("verdict (-want +got):\n%s", diff)
			}
		})
	}
}

// see SCENARIOS QL-39
func TestQL39TimingCheckPasses(t *testing.T) {
	seam := append(onePatch(specTS, "+\ttest.slow()\n"), forge.FilePatch{Path: "src/run.ts", Patch: "@@ -1 +1 @@\n+emit('done')\n"})
	tests := []struct {
		name    string
		pr      forge.PR
		tg      gate.Target
		patches []forge.FilePatch
		reads   bool
		want    gate.Verdict
	}{
		{"QL-39_a_seam_change", openPR(), timed(githubTarget()), seam, true, gate.Green},
		{"QL-39_check_off", openPR(), githubTarget(), timeoutOnly, true, gate.Green},
		{"QL-39_ci_red_first", openPR(check("ci", forge.CheckFailure, 0), review(forge.CheckSuccess, 1, "")),
			timed(githubTarget()), timeoutOnly, false, gate.Red},
		{"QL-39_pending_reads_nothing", openPR(check("ci", forge.CheckPending, 0)), timed(githubTarget()), timeoutOnly,
			false, gate.Pending},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pf := &patchForge{fakeForge: answer(tc.pr), patches: tc.patches}
			got, err := gate.Read(context.Background(), pf, tc.tg)
			if err != nil || got.Verdict != tc.want || got.Cause == gate.CauseTimingFix {
				t.Fatalf("Read = %v, %v; want %s without %s", got, err, tc.want, gate.CauseTimingFix)
			}
			if (pf.calls > 0) != tc.reads {
				t.Errorf("patch reads = %d, want reads=%v", pf.calls, tc.reads)
			}
		})
	}
}

// see SCENARIOS QL-39
func TestQL39TimingCheckUnreadable(t *testing.T) {
	t.Run("QL-39_patches_fail", func(t *testing.T) {
		pf := &patchForge{fakeForge: answer(openPR()), err: forge.ErrNetwork}
		if _, err := gate.Read(context.Background(), pf, timed(githubTarget())); !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("QL-39_forge_cannot_read_patches", func(t *testing.T) {
		if _, err := gate.Read(context.Background(), noDiffs{answer(openPR())}, timed(githubTarget())); !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
	})
}
