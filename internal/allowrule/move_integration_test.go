//go:build integration

package allowrule

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

// pathFirst runs each command in the local sh with dir first on PATH, so a fake find there replaces the real one.
type pathFirst struct{ dir string }

func (p pathFirst) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	cmd.Argv = append([]string{"env", "PATH=" + p.dir + string(os.PathListSeparator) + os.Getenv("PATH")}, cmd.Argv...)
	return exec.Runner{}.Run(ctx, cmd)
}

// see SCENARIOS PM-14: the host scripts, run by a real sh, give the local resolver's answer for every symlink case.
func TestMovesSymlinkedDirRemote(t *testing.T) { checkSymCases(t, OnHost(exec.Runner{})) }

// see SCENARIOS PM-14: a directory whose name is a root's name plus a newline is no root: command substitution would
// drop the newline, so the resolve script keeps it and the answer has a line too many.
func TestHostResolveNewlineName(t *testing.T) {
	tr := newTree(t)
	twin := tr.wt + "\n"
	if err := os.MkdirAll(twin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(twin, "victim.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := HostResolve(exec.Runner{})(t.Context(), []string{twin}); err == nil {
		t.Errorf("HostResolve = %q, nil; want an error for a name that ends in a newline", got)
	}
	if err := os.Symlink(twin, filepath.Join(tr.wt, "l")); err != nil {
		t.Fatal(err)
	}
	if Moves(t.Context(), bashTool, "rm l/victim.txt", tr.places(), OnHost(exec.Runner{})) {
		t.Error("rm l/victim.txt allowed, with l pointing at a directory outside the worktree")
	}
}

// see SCENARIOS PM-13: the host listing script, run by a real sh, lists a tree and refuses a find that fails or is
// killed, also after partial output, because the end mark follows only a find that succeeded.
func TestHostListScript(t *testing.T) {
	tree := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tree, "sub/deep"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "sub/a.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Run("PM-13_real_find_lists_the_tree", func(t *testing.T) {
		got, err := HostList(pathFirst{t.TempDir()})(t.Context(), tree, MaxTreeEntries)
		slices.Sort(got.Entries)
		if err != nil || !slices.Equal(got.Entries, []string{"sub", "sub/a.txt", "sub/deep"}) || got.Link {
			t.Errorf("HostList = %+v, %v; want the three entries and no symlink", got, err)
		}
	})
	t.Run("PM-14_real_find_reports_a_symlink_to_a_file", func(t *testing.T) {
		linked := t.TempDir()
		if err := os.WriteFile(filepath.Join(linked, "s"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("s", filepath.Join(linked, "l")); err != nil {
			t.Fatal(err)
		}
		got, err := HostList(pathFirst{t.TempDir()})(t.Context(), linked, MaxTreeEntries)
		if err != nil || !got.Link || len(got.Entries) != 2 {
			t.Errorf("HostList = %+v, %v; want two entries and a symlink", got, err)
		}
	})
	for name, script := range map[string]string{
		"PM-13_find_killed_after_partial_output": "echo ./a\nkill -9 $$\n",
		"PM-13_find_killed_without_output":       "kill -9 $$\n",
		"PM-13_find_fails_after_partial_output":  "echo ./a\nexit 1\n",
		"PM-13_entry_find_fails_link_find_works": "case \"$*\" in *-type*) exit 0;; esac\necho ./a\nexit 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "find"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
				t.Fatal(err)
			}
			if got, err := HostList(pathFirst{bin})(t.Context(), tree, MaxTreeEntries); err == nil {
				t.Errorf("HostList = %+v, nil; want an error for a find that did not finish", got)
			}
		})
	}
}
