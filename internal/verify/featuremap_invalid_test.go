package verify_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/pathglob"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

const (
	loginFeature = ".claude/skills/" + vSkill + "/features/login.md"
	worktreeAdd  = "worktree add"
)

// invalidMapRunner is the rig's runner that rewrites login.md into a file with too many paths after the checkout.
type invalidMapRunner struct{ *fakeRunner }

func (w invalidMapRunner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	res, err := w.fakeRunner.Run(ctx, cmd)
	if err != nil || cmd.Argv[0] == claudeBin || len(cmd.Argv) < 5 || strings.Join(cmd.Argv[3:5], " ") != worktreeAdd {
		return res, err
	}
	var b strings.Builder
	b.WriteString("---\nname: login\npaths:\n")
	for i := range pathglob.MaxPaths + 2 {
		fmt.Fprintf(&b, "  - web%d/**\n", i)
	}
	b.WriteString("---\nLog in.\n")
	wt := cmd.Argv[len(cmd.Argv)-2]
	if werr := os.WriteFile(filepath.Join(wt, filepath.FromSlash(loginFeature)), []byte(b.String()), 0o600); werr != nil {
		w.t.Fatal(werr)
	}
	return res, nil
}

// invalidMapRig is a rig whose checkout holds an invalid feature map and whose PR changes files.
func invalidMapRig(t *testing.T, files ...string) *rig {
	t.Helper()
	r := newRig(t)
	run := invalidMapRunner{r.runner}
	r.v = verify.NewVerifier(headless.New(run), run, r.forge, r.events, r.locks,
		verify.Config{Skill: vSkill, Model: vModel, Timeout: vTimeout})
	r.forge.files = files
	return r
}

// see SCENARIOS VF-64: an invalid feature map the PR changes is a failed verify run, never an error.
func TestVF64InvalidFeatureMapThePRChangesFailsTheRun(t *testing.T) {
	t.Run("VF-64_the_run_fails_with_the_load_error_and_runs_no_agent", func(t *testing.T) {
		r := invalidMapRig(t, "web/a.go", loginFeature)
		res, err := r.verify()
		if err != nil {
			t.Fatalf("verify: %v, want a fail verdict", err)
		}
		if res.Verdict != verify.VerdictFail || len(res.Reasons) != 1 {
			t.Fatalf("result = %+v, want one fail reason", res)
		}
		for _, want := range []string{loginFeature, "22 entries", fmt.Sprintf("at most %d", pathglob.MaxPaths)} {
			if !strings.Contains(res.Reasons[0], want) {
				t.Errorf("reason = %q, want %q", res.Reasons[0], want)
			}
		}
		if len(r.forge.statuses) != 1 || r.forge.statuses[0].State != forge.StatusFailure ||
			r.forge.statuses[0].Description != verify.DescriptionFeatureMap {
			t.Errorf("statuses = %+v, want one failure %q", r.forge.statuses, verify.DescriptionFeatureMap)
		}
		if len(r.events.rows) != 1 || r.events.rows[0].Verdict != verify.VerdictFail {
			t.Errorf("verify_runs rows = %+v, want one fail", r.events.rows)
		}
		if r.runner.has(claudeBin) {
			t.Error("claude ran on an invalid feature map")
		}
		r.assertWorktreeGone()
		r.assertLockFreed()
	})
	t.Run("VF-43_an_invalid_map_the_PR_does_not_change_stays_an_error", func(t *testing.T) {
		r := invalidMapRig(t, "web/a.go")
		if _, err := r.verify(); !errors.Is(err, featuremap.ErrInvalid) {
			t.Fatalf("err = %v, want featuremap.ErrInvalid", err)
		}
		r.assertWorktreeGone()
		r.assertNoStatus()
	})
	t.Run("VF-43_an_invalid_map_with_an_unreadable_file_list_stays_an_error", func(t *testing.T) {
		r := invalidMapRig(t)
		r.forge.filesErr = errForge
		_, err := r.verify()
		if !errors.Is(err, featuremap.ErrInvalid) || !errors.Is(err, errForge) {
			t.Fatalf("err = %v, want featuremap.ErrInvalid and the forge error", err)
		}
		r.assertNoStatus()
	})
}
