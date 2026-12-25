package allowrule

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
)

// tree is a worktree, a scratch directory and an outside directory with a symlink from the worktree to it.
type tree struct{ wt, scratch, out string }

func newTree(t *testing.T) tree {
	t.Helper()
	root := t.TempDir()
	tr := tree{wt: filepath.Join(root, "wt"), scratch: filepath.Join(root, "run"), out: filepath.Join(root, "out")}
	for _, d := range []string{tr.wt + "/sub", tr.wt + "/scripts", tr.wt + "/.git", tr.scratch + "/x", tr.out} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"a.txt", "b.txt", "sub/c.txt", "scripts/check-x"} {
		if err := os.WriteFile(filepath.Join(tr.wt, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(tr.out, filepath.Join(tr.wt, "link")); err != nil {
		t.Fatal(err)
	}
	return tr
}

func (tr tree) places() Places {
	return Places{Cwd: tr.wt, Worktree: tr.wt, Scratch: tr.scratch, Guarded: []string{"scripts/check-*", "secrets/"}}
}

// TestMoves covers PM-12, PM-13 and PM-14: the literal rm and mv forms inside the task's directories are allowed,
// every other shape, place and path that resolves outside is not.
func TestMoves(t *testing.T) {
	tr := newTree(t)
	wt, sc := tr.wt, tr.scratch
	tests := []struct {
		name, cmd string
		want      bool
	}{
		{"PM-12_rm_one_file", "rm " + wt + "/a.txt", true},
		{"PM-12_rm_f_relative", "rm -f a.txt", true},
		{"PM-12_rm_several", "rm a.txt sub/c.txt", true},
		{"PM-12_rm_r_dir", "rm -r sub", true},
		{"PM-12_rm_rf_scratch_dir", "rm -rf " + sc + "/x", true},
		{"PM-12_rm_missing_file", "rm -f sub/gone.txt", true},
		{"PM-12_mv_file", "mv a.txt b.txt", true},
		{"PM-12_mv_n", "mv -n a.txt sub/a.txt", true},
		{"PM-12_mv_f_to_scratch", "mv -f " + wt + "/a.txt " + sc + "/a.txt", true},
		{"PM-12_mv_into_dir", "mv a.txt sub", true},
		{"PM-13_semicolon", "rm a.txt; rm b.txt", false},
		{"PM-13_ampersand", "rm a.txt & rm b.txt", false},
		{"PM-13_and", "rm a.txt && rm b.txt", false},
		{"PM-13_pipe", "rm a.txt | cat", false},
		{"PM-13_newline", "rm a.txt\nrm b.txt", false},
		{"PM-13_redirect_out", "rm a.txt >/srv/log", false},
		{"PM-13_redirect_in", "rm a.txt </srv/log", false},
		{"PM-13_substitution", "rm $(cat list)", false},
		{"PM-13_backtick", "rm `cat list`", false},
		{"PM-13_process_substitution", "rm <(x)", false},
		{"PM-13_variable", "rm $HOME/a", false},
		{"PM-13_braced_variable", "rm ${X}", false},
		{"PM-13_glob_star", "rm *.txt", false},
		{"PM-13_glob_question", "rm a.tx?", false},
		{"PM-13_glob_class", "rm [ab].txt", false},
		{"PM-13_brace_expansion", "rm {a,b}.txt", false},
		{"PM-13_tilde", "rm ~/a.txt", false},
		{"PM-13_single_quote", "rm 'a.txt'", false},
		{"PM-13_double_quote", `rm "a.txt"`, false},
		{"PM-13_backslash", `rm a\.txt`, false},
		{"PM-13_tab", "rm\ta.txt", false},
		{"PM-13_double_space", "rm  a.txt", false},
		{"PM-13_leading_space", " rm a.txt", false},
		{"PM-13_trailing_space", "rm a.txt ", false},
		{"PM-13_dotdot_leaves", "rm ../out/x", false},
		{"PM-13_dotdot_absolute", "rm " + wt + "/../out/x", false},
		{"PM-13_dotdot_inside", "rm sub/../a.txt", false},
		{"PM-13_dot_segment", "rm ./a.txt", false},
		{"PM-13_trailing_slash", "rm -r sub/", false},
		{"PM-13_double_slash", "rm sub//c.txt", false},
		{"PM-13_worktree_root", "rm -rf " + wt, false},
		{"PM-13_scratch_root", "rm -rf " + sc, false},
		{"PM-13_dot_root", "rm -rf .", false},
		{"PM-13_git_dir", "rm -rf .git", false},
		{"PM-13_below_git", "rm .git/config", false},
		{"PM-13_mv_into_git", "mv a.txt .git/hooks", false},
		{"PM-13_guarded_file", "rm scripts/check-x", false},
		{"PM-13_dir_holding_guarded", "rm -r scripts", false},
		{"PM-13_mv_onto_guarded", "mv a.txt scripts/check-y", false},
		{"PM-13_mv_guarded_source", "mv scripts/check-x a.txt", false},
		{"PM-13_guarded_dir", "rm -rf secrets", false},
		{"PM-13_outside", "rm /srv/data/a", false},
		{"PM-13_mv_out", "mv a.txt /srv/a.txt", false},
		{"PM-13_option_R", "rm -R sub", false},
		{"PM-13_option_fr", "rm -fr sub", false},
		{"PM-13_option_i", "rm -i a.txt", false},
		{"PM-13_option_dashdash", "rm -- a.txt", false},
		{"PM-13_two_options", "rm -r -f sub", false},
		{"PM-13_option_after_path", "rm a.txt -f", false},
		{"PM-13_mv_t", "mv -t sub a.txt", false},
		{"PM-13_mv_three_paths", "mv a.txt b.txt sub", false},
		{"PM-13_mv_one_path", "mv a.txt", false},
		{"PM-13_rm_no_path", "rm -f", false},
		{"PM-13_other_command", "rmdir sub", false},
		{"PM-13_prefix_env", "X=1 rm a.txt", false},
		{"PM-13_sudo", "sudo rm a.txt", false},
		{"PM-13_full_path_binary", "/bin/rm a.txt", false},
		{"PM-14_through_symlink_outside", "rm link/x", false},
		{"PM-14_mv_through_symlink", "mv a.txt link/a.txt", false},
		{"PM-14_mv_onto_symlinked_dir", "mv a.txt link", false},
		{"PM-14_symlink_itself", "rm link", true},
		{"PM-14_unresolvable_parent", "rm nodir/a.txt", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Moves(t.Context(), bashTool, tc.cmd, tr.places(), LocalResolve); got != tc.want {
				t.Errorf("Moves(%q) = %v, want %v", tc.cmd, got, tc.want)
			}
		})
	}
}

// TestMovesPlaces covers PM-12 and PM-14: the tool, the hook's directory and the roots bound the forms.
func TestMovesPlaces(t *testing.T) {
	tr := newTree(t)
	ctx := t.Context()
	t.Run("PM-12_only_the_bash_tool", func(t *testing.T) {
		if Moves(ctx, "Write", "rm a.txt", tr.places(), LocalResolve) {
			t.Error("a Write prompt was allowed as an rm form")
		}
	})
	t.Run("PM-14_relative_path_without_a_cwd", func(t *testing.T) {
		pl := tr.places()
		pl.Cwd = ""
		if Moves(ctx, bashTool, "rm a.txt", pl, LocalResolve) {
			t.Error("a relative path without the hook's directory was allowed")
		}
		if !Moves(ctx, bashTool, "rm "+tr.wt+"/a.txt", pl, LocalResolve) {
			t.Error("an absolute path without the hook's directory was refused")
		}
	})
	t.Run("PM-14_relative_cwd_is_refused", func(t *testing.T) {
		pl := tr.places()
		pl.Cwd = "wt"
		if Moves(ctx, bashTool, "rm a.txt", pl, LocalResolve) {
			t.Error("a relative hook directory was used")
		}
	})
	t.Run("PM-14_no_worktree_leaves_the_scratch", func(t *testing.T) {
		pl := tr.places()
		pl.Worktree, pl.Cwd = "", tr.scratch
		if Moves(ctx, bashTool, "rm "+tr.wt+"/a.txt", pl, LocalResolve) {
			t.Error("a worktree path was allowed for a run without a worktree")
		}
		if !Moves(ctx, bashTool, "rm -r x", pl, LocalResolve) {
			t.Error("a scratch path was refused")
		}
	})
	t.Run("PM-14_symlinked_root_is_resolved", func(t *testing.T) {
		alias := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(tr.wt, alias); err != nil {
			t.Fatal(err)
		}
		pl := tr.places()
		pl.Worktree, pl.Cwd = alias, alias
		if !Moves(ctx, bashTool, "rm "+tr.wt+"/a.txt", pl, LocalResolve) {
			t.Error("the real path of a symlinked worktree was refused")
		}
	})
	t.Run("PM-14_a_resolver_error_refuses", func(t *testing.T) {
		fail := func(context.Context, []string) ([]string, error) { return nil, errors.New("host down") }
		if Moves(ctx, bashTool, "rm a.txt", tr.places(), fail) {
			t.Error("a failed resolution allowed the command")
		}
	})
	t.Run("PM-14_a_short_answer_refuses", func(t *testing.T) {
		short := func(context.Context, []string) ([]string, error) { return []string{tr.wt}, nil }
		if Moves(ctx, bashTool, "rm a.txt", tr.places(), short) {
			t.Error("a resolver answer with too few paths allowed the command")
		}
	})
}

// TestMovesAnyDepthGlob covers PM-13: a guarded glob of any depth refuses its own files and every tree form, not a
// plain rm of another file.
func TestMovesAnyDepthGlob(t *testing.T) {
	tr := newTree(t)
	pl := tr.places()
	pl.Guarded = []string{"**/c.txt"}
	tests := []struct {
		name, cmd string
		want      bool
	}{
		{"PM-13_any_depth_other_file", "rm a.txt", true},
		{"PM-13_any_depth_matching_file", "rm sub/c.txt", false},
		{"PM-13_any_depth_rm_r", "rm -r sub", false},
		{"PM-13_any_depth_mv", "mv a.txt sub/a.txt", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Moves(t.Context(), bashTool, tc.cmd, pl, LocalResolve); got != tc.want {
				t.Errorf("Moves(%q) = %v, want %v", tc.cmd, got, tc.want)
			}
		})
	}
}

// hostRunner answers HostResolve's script with out or err and records the call.
type hostRunner struct {
	out  string
	err  error
	argv []string
}

func (h *hostRunner) Run(_ context.Context, c runtime.Cmd) (runtime.Result, error) {
	h.argv = c.Argv
	return runtime.Result{Stdout: []byte(h.out)}, h.err
}

// TestHostResolve covers PM-14: a remote host resolves the paths through its runner; no answer refuses.
func TestHostResolve(t *testing.T) {
	pl := Places{Cwd: "/srv/wt", Worktree: "/srv/wt", Scratch: "/tmp/fanin-run-1/quill-1-run-1"}
	t.Run("PM-14_host_answer_decides", func(t *testing.T) {
		r := &hostRunner{out: "/srv/wt\n/tmp/fanin-run-1/quill-1-run-1\n/srv/wt\n"}
		if !Moves(t.Context(), bashTool, "rm a.txt", pl, HostResolve(r)) {
			t.Errorf("Moves = false, want true; argv %q", r.argv)
		}
		if len(r.argv) < 3 || r.argv[0] != "sh" || !strings.HasSuffix(strings.Join(r.argv, " "), " /srv/wt") {
			t.Errorf("argv = %q, want a sh script with the paths", r.argv)
		}
	})
	t.Run("PM-14_host_parent_outside_refuses", func(t *testing.T) {
		r := &hostRunner{out: "/srv/wt\n/tmp/fanin-run-1/quill-1-run-1\n/srv/other\n"}
		if Moves(t.Context(), bashTool, "rm a.txt", pl, HostResolve(r)) {
			t.Error("a parent that resolves outside was allowed")
		}
	})
	t.Run("PM-14_host_down_refuses", func(t *testing.T) {
		r := &hostRunner{err: errors.New("ssh: connect refused")}
		if Moves(t.Context(), bashTool, "rm a.txt", pl, HostResolve(r)) {
			t.Error("an unreachable host allowed the command")
		}
	})
	t.Run("PM-14_host_short_answer_refuses", func(t *testing.T) {
		r := &hostRunner{out: "/srv/wt\n"}
		if Moves(t.Context(), bashTool, "rm a.txt", pl, HostResolve(r)) {
			t.Error("a short host answer allowed the command")
		}
	})
}

// FuzzMoves covers PM-13: no allowed command holds a shell metacharacter, a quote, a backslash or a .. segment.
func FuzzMoves(f *testing.F) {
	for _, s := range []string{"rm a.txt", "rm -rf sub", "mv a.txt b.txt", "rm a;b", "mv -n a $(b)", "rm ~/x", "rm 'a'"} {
		f.Add(s)
	}
	root := f.TempDir()
	for _, d := range []string{"wt/sub", "run"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			f.Fatal(err)
		}
	}
	pl := Places{Cwd: root + "/wt", Worktree: root + "/wt", Scratch: root + "/run"}
	f.Fuzz(func(t *testing.T, cmd string) {
		if !Moves(t.Context(), bashTool, cmd, pl, LocalResolve) {
			return
		}
		if strings.ContainsAny(cmd, ";&|<>$`(){}[]*?~'\"\\\n\r\t!#") || hasDotDot(cmd) {
			t.Errorf("Moves allowed %q", cmd)
		}
	})
}
