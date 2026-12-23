package mirror_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/mirror"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/worktree"
)

const (
	gitBin     = "git"
	goneBranch = "wip/a0"
	lsRemote   = "ls-remote"
)

// originRunner fails the fetch with fetch and answers each ls-remote with ask.
type originRunner struct {
	fakeRunner
	fetch, ask error
}

func (o *originRunner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	res, err := o.fakeRunner.Run(ctx, cmd)
	switch {
	case slices.Contains(cmd.Argv, "fetch"):
		return res, o.fetch
	case slices.Contains(cmd.Argv, lsRemote):
		return res, o.ask
	}
	return res, err
}

// see SCENARIOS SP-41
func TestFeedMissingBranch(t *testing.T) {
	fetchErr := func(tail string) error {
		return &runtime.ExitError{Argv: []string{gitBin, "fetch"}, Code: 128, StderrTail: tail}
	}
	noRef := fetchErr("fatal: couldn't find remote ref refs/heads/wip/a0")
	for name, tc := range map[string]struct {
		branches   []string
		fetch, ask error
		missing    bool
		network    bool
		asks       int
	}{
		"SP-41_origin_lacks_the_branch": {branches: []string{goneBranch}, fetch: noRef,
			ask: &runtime.ExitError{Argv: []string{gitBin, lsRemote}, Code: 2}, missing: true, asks: 1},
		"SP-41_origin_has_the_branch_so_another_error_stands": {branches: []string{goneBranch},
			fetch: fetchErr("fatal: boom"), asks: 1},
		"SP-41_origin_refuses_the_question": {branches: []string{goneBranch}, fetch: noRef, asks: 1,
			ask: &runtime.ExitError{Argv: []string{gitBin, lsRemote}, Code: 128, StderrTail: "Permission denied"}},
		"SP-41_the_network_fails_the_question": {branches: []string{goneBranch}, fetch: noRef, asks: 1, network: true,
			ask: &runtime.ExitError{Argv: []string{gitBin, lsRemote}, Code: 128, StderrTail: "Connection refused"}},
		"SP-41_a_network_error_asks_nothing": {branches: []string{goneBranch}, network: true,
			fetch: fetchErr("ssh: Could not resolve host: a")},
		"SP-41_a_missing_base_is_no_missing_branch": {fetch: noRef},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, _, dir := setup(t, "")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			local := &originRunner{fetch: tc.fetch, ask: tc.ask}
			f.Local = local
			err := f.Feed(t.Context(), project(), "main", tc.branches...)
			if !errors.Is(err, mirror.ErrFeed) || !errors.Is(err, tc.fetch) {
				t.Fatalf("Feed = %v, want ErrFeed and the fetch error", err)
			}
			if got := errors.Is(err, worktree.ErrBranchMissing); got != tc.missing {
				t.Errorf("Feed = %v, ErrBranchMissing = %v, want %v", err, got, tc.missing)
			}
			if got := runtime.IsNetworkError(err); got != tc.network {
				t.Errorf("IsNetworkError(%v) = %v, want %v", err, got, tc.network)
			}
			asks := 0
			for _, a := range local.argvs() {
				if strings.Contains(a, "push") {
					t.Errorf("ran %q after a failed fetch", a)
				}
				if strings.HasSuffix(a, "ls-remote --exit-code origin refs/heads/wip/a0") {
					asks++
				}
			}
			if asks != tc.asks {
				t.Errorf("ls-remote calls = %d, want %d: %q", asks, tc.asks, local.argvs())
			}
		})
	}
}
