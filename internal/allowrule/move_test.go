package allowrule

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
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
	for _, d := range []string{tr.wt + "/sub", tr.wt + "/scripts", tr.wt + "/.git", tr.wt + "/nested/.git", tr.wt + "/other",
		tr.scratch + "/x", tr.out} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"a.txt", "b.txt", "sub/c.txt", "scripts/check-x", "other/d.txt"} {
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
	return Places{Cwd: tr.wt, Worktree: tr.wt, Scratch: tr.scratch, Guarded: []string{"scripts/check-*", "secrets/", "Makefile"}}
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
		{"PM-14_mv_into_existing_dir", "mv a.txt sub", false},
		{"PM-14_mv_f_into_existing_dir", "mv -f a.txt " + sc + "/x", false},
		{"PM-12_mv_dir", "mv other " + sc + "/other", true},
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
		{"PM-13_git_other_case", "rm -f .GIT", false},
		{"PM-13_git_dir_other_case", "rm -rf .Git", false},
		{"PM-13_dir_holding_git", "rm -r nested", false},
		{"PM-13_mv_dir_holding_git", "mv nested other/nested", false},
		{"PM-13_guarded_other_case", "rm -f makefile", false},
		{"PM-13_guarded_dir_other_case", "rm -rf SECRETS", false},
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
		{"PM-14_symlink_to_a_dir_itself", "rm link", false},
		{"PM-14_unresolvable_parent", "rm nodir/a.txt", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Moves(t.Context(), bashTool, tc.cmd, tr.places(), Local); got != tc.want {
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
		if Moves(ctx, "Write", "rm a.txt", tr.places(), Local) {
			t.Error("a Write prompt was allowed as an rm form")
		}
	})
	t.Run("PM-14_relative_path_without_a_cwd", func(t *testing.T) {
		pl := tr.places()
		pl.Cwd = ""
		if Moves(ctx, bashTool, "rm a.txt", pl, Local) {
			t.Error("a relative path without the hook's directory was allowed")
		}
		if !Moves(ctx, bashTool, "rm "+tr.wt+"/a.txt", pl, Local) {
			t.Error("an absolute path without the hook's directory was refused")
		}
	})
	t.Run("PM-14_relative_cwd_is_refused", func(t *testing.T) {
		pl := tr.places()
		pl.Cwd = "wt"
		if Moves(ctx, bashTool, "rm a.txt", pl, Local) {
			t.Error("a relative hook directory was used")
		}
	})
	t.Run("PM-14_no_worktree_leaves_the_scratch", func(t *testing.T) {
		pl := tr.places()
		pl.Worktree, pl.Cwd = "", tr.scratch
		if Moves(ctx, bashTool, "rm "+tr.wt+"/a.txt", pl, Local) {
			t.Error("a worktree path was allowed for a run without a worktree")
		}
		if !Moves(ctx, bashTool, "rm -r x", pl, Local) {
			t.Error("a scratch path was refused")
		}
	})
	t.Run("PM-14_symlinked_root_is_resolved", func(t *testing.T) {
		alias := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(tr.wt, alias); err != nil {
			t.Fatal(err)
		}
		real, err := filepath.EvalSymlinks(tr.wt)
		if err != nil {
			t.Fatal(err)
		}
		pl := tr.places()
		pl.Worktree, pl.Cwd = alias, alias
		if !Moves(ctx, bashTool, "rm "+real+"/a.txt", pl, Local) || !Moves(ctx, bashTool, "rm a.txt", pl, Local) {
			t.Error("the real path of a symlinked worktree was refused")
		}
	})
	t.Run("PM-14_a_resolver_error_refuses", func(t *testing.T) {
		fail := func(context.Context, []string) ([]string, error) { return nil, errors.New("host down") }
		if Moves(ctx, bashTool, "rm a.txt", tr.places(), Host{Resolve: fail}) {
			t.Error("a failed resolution allowed the command")
		}
	})
	t.Run("PM-14_a_short_answer_refuses", func(t *testing.T) {
		short := func(context.Context, []string) ([]string, error) { return []string{tr.wt}, nil }
		if Moves(ctx, bashTool, "rm a.txt", tr.places(), Host{Resolve: short}) {
			t.Error("a resolver answer with too few paths allowed the command")
		}
	})
	t.Run("PM-14_a_listing_error_refuses_a_tree", func(t *testing.T) {
		fail := func(context.Context, string, int) (Listing, error) { return Listing{}, errors.New("host down") }
		if !Moves(ctx, bashTool, "rm -r other", tr.places(), Local) {
			t.Fatal("rm -r other refused with a working listing")
		}
		if Moves(ctx, bashTool, "rm -r other", tr.places(), Host{Resolve: LocalResolve, List: fail}) {
			t.Error("a failed listing allowed the command")
		}
		if Moves(ctx, bashTool, "rm -r other", tr.places(), Host{Resolve: LocalResolve}) {
			t.Error("a host without a listing allowed a tree form")
		}
	})
}

// TestMovesAnyDepthGlob covers PM-12 and PM-13: a guarded glob of any depth refuses its own files, in any case, and a
// tree that holds one, not another file or a clean tree.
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
		{"PM-13_any_depth_other_case", "rm sub/C.TXT", false},
		{"PM-13_any_depth_rm_r_holding", "rm -r sub", false},
		{"PM-13_any_depth_mv_dir_holding", "mv sub other/sub", false},
		{"PM-13_any_depth_mv_onto", "mv a.txt other/c.txt", false},
		{"PM-13_any_depth_mv_into_dir", "mv sub/c.txt other", false},
		{"PM-12_any_depth_rm_r_clean_dir", "rm -r other", true},
		{"PM-12_any_depth_mv_file", "mv a.txt sub/a.txt", true},
		{"PM-12_any_depth_mv_clean_dir", "mv other sub/other", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Moves(t.Context(), bashTool, tc.cmd, pl, Local); got != tc.want {
				t.Errorf("Moves(%q) = %v, want %v", tc.cmd, got, tc.want)
			}
		})
	}
}

// TestMovesNegatedClass covers PM-13: a guard glob with a negated class still guards the path as written, though its
// lower-cased form no longer matches.
func TestMovesNegatedClass(t *testing.T) {
	tr := newTree(t)
	pl := tr.places()
	pl.Guarded = []string{"[^a-z]*.txt"}
	if !Moves(t.Context(), bashTool, "rm -f sub/c.txt", pl, Local) {
		t.Fatal("rm -f sub/c.txt refused; the glob guards only names at the root")
	}
	for _, cmd := range []string{"rm -f A.txt", "mv a.txt B.txt", "mv -f Zeta.txt sub/z.txt"} {
		if Moves(t.Context(), bashTool, cmd, pl, Local) {
			t.Errorf("PM-13: %q allowed, want it refused for [^a-z]*.txt", cmd)
		}
	}
}

// endMark starts the line the list script prints after a find that succeeded.
const endMark = "fanin-list-end-"

// classGlob guards upper-case Markdown names in docs; a case-insensitive host finds docs/Intro.md as docs/intro.md.
const classGlob = "docs/[^a-z]*.md"

// TestMovesClassGlobLocal covers PM-13: a path that meets a guarded glob with its character class read as any
// character is refused for rm, rm -r and both ends of mv, as a case-insensitive host may hold it in another case.
func TestMovesClassGlobLocal(t *testing.T) {
	tr := newTree(t)
	if err := os.MkdirAll(tr.wt+"/docs", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tr.wt+"/docs/intro.md", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pl := tr.places()
	pl.Guarded = []string{classGlob}
	for _, cmd := range []string{"rm -f a.txt", "rm docs/notes.txt", "mv a.txt docs/notes.txt"} {
		if !Moves(t.Context(), bashTool, cmd, pl, Local) {
			t.Errorf("%q refused; it meets no guarded glob", cmd)
		}
	}
	for _, cmd := range []string{"rm docs/intro.md", "rm -r docs", "mv docs/intro.md b.txt", "mv a.txt docs/intro.md",
		"mv -n docs other"} {
		if Moves(t.Context(), bashTool, cmd, pl, Local) {
			t.Errorf("PM-13: %q allowed, want it refused for %s", cmd, classGlob)
		}
	}
}

// TestMovesClassGlobRemote covers PM-13 on a case-insensitive worker host: DOCS resolves to docs, which holds
// Intro.md, so a command in another case than the disk is refused for rm, rm -r and both ends of mv.
func TestMovesClassGlobRemote(t *testing.T) {
	const wt = "/srv/quill"
	host := OnHost(caseHost{wt: {"b.txt", "docs", "docs/Intro.md"}, wt + "/docs": {"Intro.md"}, "/srv/run": nil})
	pl := Places{Cwd: wt, Worktree: wt, Scratch: "/srv/run", Guarded: []string{classGlob}}
	for _, cmd := range []string{"rm b.txt", "rm docs/notes.txt", "mv b.txt /srv/run/b.txt"} {
		if !Moves(t.Context(), bashTool, cmd, pl, host) {
			t.Errorf("%q refused; it meets no guarded glob", cmd)
		}
	}
	for _, cmd := range []string{"rm docs/intro.md", "rm -r DOCS", "mv DOCS /srv/run/d", "mv b.txt docs/intro.md"} {
		if Moves(t.Context(), bashTool, cmd, pl, host) {
			t.Errorf("PM-13: %q allowed, want it refused for %s", cmd, classGlob)
		}
	}
}

// caseHost answers the host scripts like a case-insensitive worker host: a path resolves to the directory it names in
// any case, and a directory lists its entries, then the end mark.
type caseHost map[string][]string

func (h caseHost) Run(_ context.Context, c runtime.Cmd) (runtime.Result, error) {
	var b strings.Builder
	if c.Argv[2] == listScript {
		for _, e := range h[h.dir(c.Argv[4])] {
			b.WriteString("./" + e + "\n")
		}
		b.WriteString(c.Argv[len(c.Argv)-1] + "\n")
		return runtime.Result{Stdout: []byte(b.String())}, nil
	}
	for _, p := range c.Argv[4:] {
		b.WriteString(h.dir(p) + "\n")
	}
	return runtime.Result{Stdout: []byte(b.String())}, nil
}

// dir is the directory p names in any case, "" when it names none.
func (h caseHost) dir(p string) string {
	for d := range h {
		if strings.EqualFold(d, p) {
			return d
		}
	}
	return ""
}

// hostRunner answers the host scripts with out, {end} replaced by the last argument, or err and records the call.
type hostRunner struct {
	out  string
	err  error
	argv []string
}

func (h *hostRunner) Run(_ context.Context, c runtime.Cmd) (runtime.Result, error) {
	h.argv = c.Argv
	return runtime.Result{Stdout: []byte(strings.ReplaceAll(h.out, "{end}", c.Argv[len(c.Argv)-1]))}, h.err
}

// TestHostResolve covers PM-14: a remote host resolves the paths through its runner; no answer refuses.
func TestHostResolve(t *testing.T) {
	pl := Places{Cwd: "/srv/wt", Worktree: "/srv/wt", Scratch: "/tmp/fanin-run-1/quill-1-run-1"}
	t.Run("PM-14_host_answer_decides", func(t *testing.T) {
		r := &hostRunner{out: "/srv/wt\n/tmp/fanin-run-1/quill-1-run-1\n/srv/wt\n\n"}
		if !Moves(t.Context(), bashTool, "rm a.txt", pl, OnHost(r)) {
			t.Errorf("Moves = false, want true; argv %q", r.argv)
		}
		if len(r.argv) < 3 || r.argv[0] != "sh" || !strings.HasSuffix(strings.Join(r.argv, " "), " /srv/wt /srv/wt/a.txt") {
			t.Errorf("argv = %q, want a sh script with the paths", r.argv)
		}
	})
	t.Run("PM-14_host_parent_outside_refuses", func(t *testing.T) {
		r := &hostRunner{out: "/srv/wt\n/tmp/fanin-run-1/quill-1-run-1\n/srv/other\n\n"}
		if Moves(t.Context(), bashTool, "rm a.txt", pl, OnHost(r)) {
			t.Error("a parent that resolves outside was allowed")
		}
	})
	t.Run("PM-14_host_down_refuses", func(t *testing.T) {
		r := &hostRunner{err: errors.New("ssh: connect refused")}
		if Moves(t.Context(), bashTool, "rm a.txt", pl, OnHost(r)) {
			t.Error("an unreachable host allowed the command")
		}
	})
	t.Run("PM-14_host_symlink_source_refuses_an_mv", func(t *testing.T) {
		const head = "/srv/wt\n/tmp/fanin-run-1/quill-1-run-1\n/srv/wt\n"
		for out, want := range map[string]bool{head + "\n/srv/wt\n\n": true, head + "symlink\n/srv/wt\n\n": false,
			head + "symlnk\n/srv/wt\n\n": false} {
			if got := Moves(t.Context(), bashTool, "mv a.txt b.txt", pl, OnHost(&hostRunner{out: out})); got != want {
				t.Errorf("mv a.txt b.txt with answer %q = %v, want %v", out, got, want)
			}
		}
		if !Moves(t.Context(), bashTool, "rm a.txt", pl, OnHost(&hostRunner{out: head + "symlink\n"})) {
			t.Error("rm of a symlink to a file was refused")
		}
	})
	t.Run("PM-14_host_short_answer_refuses", func(t *testing.T) {
		r := &hostRunner{out: "/srv/wt\n"}
		if Moves(t.Context(), bashTool, "rm a.txt", pl, OnHost(r)) {
			t.Error("a short host answer allowed the command")
		}
	})
}

// TestHostList covers PM-13: a remote host lists a tree through its runner; an error line, a long or no answer refuses.
func TestHostList(t *testing.T) {
	tests := []struct {
		name, out string
		err       error
		want      []string
		wantErr   bool
		wantLink  bool
	}{
		{"PM-13_entries", "./a\n./b/c\n{end}\n", nil, []string{"a", "b/c"}, false, false},
		{"PM-14_symlink_to_a_file", "./a\n./b\nsymlink ./b\n{end}\n", nil, []string{"a", "b"}, false, true},
		{"PM-14_symlink_to_a_dir", "./a\n./b\nlink ./b\n{end}\n", nil, nil, true, false},
		{"PM-14_symlink_line_without_entry", "symlink b\n{end}\n", nil, nil, true, false},
		{"PM-13_empty_dir", "{end}\n", nil, nil, false, false},
		{"PM-13_find_killed_without_output", "", nil, nil, true, false},
		{"PM-13_find_killed_after_partial_output", "./a\n./b\n", nil, nil, true, false},
		{"PM-13_forged_end_mark", "./a\n" + endMark + "x\n", nil, nil, true, false},
		{"PM-13_error_line", "./a\nfind: ./b: Permission denied\n{end}\n", nil, nil, true, false},
		{"PM-13_newline_in_name", "./a\nCHANGELOG\n{end}\n", nil, nil, true, false},
		{"PM-13_over_the_limit", "./a\n./b\n./c\n{end}\n", nil, nil, true, false},
		{"PM-13_cut_at_the_limit", "./a\n./b\n./c\n./d\n", nil, nil, true, false},
		{"PM-13_no_final_newline", "./a\n{end}", nil, nil, true, false},
		{"PM-13_host_down", "", errors.New("ssh: connect refused"), nil, true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := &hostRunner{out: tc.out, err: tc.err}
			got, err := HostList(r)(t.Context(), "/srv/wt/sub", 2)
			if (err != nil) != tc.wantErr || !slices.Equal(got.Entries, tc.want) || got.Link != tc.wantLink {
				t.Errorf("HostList = %+v, %v; want %q, link %v, error %v", got, err, tc.want, tc.wantLink, tc.wantErr)
			}
			if len(r.argv) < 3 || r.argv[0] != "sh" || !slices.Contains(r.argv, "/srv/wt/sub") || !slices.Contains(r.argv, "4") ||
				!strings.HasPrefix(r.argv[len(r.argv)-1], endMark) {
				t.Errorf("argv = %q, want a sh script with the directory, the limit plus two and an end mark", r.argv)
			}
		})
	}
}

// TestLocalList covers PM-13: a local tree is listed below its root; a missing root or one over the limit refuses.
// nonASCIINames are names a case-insensitive file system may fold onto an ASCII one, one per kind.
var nonASCIINames = map[string]string{"long_s": "check-ſ", "sharp_s": "straße", "ligature": "ﬁle", "zero_width": "a\u200bb"}

// TestMovesNonASCIIName covers PM-13: a tree that holds a name with a non-ASCII character is refused, locally and
// through the host listing, since a case-insensitive host may fold it onto a guarded name; a plain tree stays allowed.
func TestMovesNonASCIIName(t *testing.T) {
	for kind, name := range nonASCIINames {
		t.Run("PM-13_"+kind, func(t *testing.T) {
			tr := newTree(t)
			if err := os.MkdirAll(filepath.Join(tr.wt, "uni"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tr.wt, "uni", name), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if !Moves(t.Context(), bashTool, "rm -r other", tr.places(), Local) {
				t.Fatal("rm -r other refused; the rig allows no plain tree")
			}
			for _, cmd := range []string{"rm -r uni", "mv uni fresh"} {
				if Moves(t.Context(), bashTool, cmd, tr.places(), Local) {
					t.Errorf("%q allowed with %q in the tree", cmd, name)
				}
			}
			if _, err := LocalList(t.Context(), tr.wt+"/uni", 2); !errors.Is(err, ErrNonASCII) {
				t.Errorf("LocalList err = %v, want ErrNonASCII", err)
			}
			r := &hostRunner{out: "./" + name + "\n{end}\n"}
			if _, err := HostList(r)(t.Context(), "/srv/wt/uni", 2); !errors.Is(err, ErrNonASCII) {
				t.Errorf("HostList err = %v, want ErrNonASCII", err)
			}
		})
	}
}

func TestLocalList(t *testing.T) {
	tr := newTree(t)
	got, err := LocalList(t.Context(), tr.wt+"/nested", 2)
	if err != nil || !slices.Equal(got.Entries, []string{".git"}) || got.Link {
		t.Errorf("LocalList = %+v, %v; want [.git] without a symlink", got, err)
	}
	if err := os.Symlink("../a.txt", tr.wt+"/other/la"); err != nil {
		t.Fatal(err)
	}
	if got, err := LocalList(t.Context(), tr.wt+"/other", 3); err != nil || !got.Link || len(got.Entries) != 2 {
		t.Errorf("LocalList = %+v, %v; want two entries and a symlink to a file", got, err)
	}
	if _, err := LocalList(t.Context(), tr.wt, 2); err == nil {
		t.Error("a tree over the limit was listed")
	}
	if _, err := LocalList(t.Context(), tr.wt+"/gone", 2); err == nil {
		t.Error("a missing directory was listed")
	}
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
		if !Moves(t.Context(), bashTool, cmd, pl, Local) {
			return
		}
		if strings.ContainsAny(cmd, ";&|<>$`(){}[]*?~'\"\\\n\r\t!#") || hasDotDot(cmd) {
			t.Errorf("Moves allowed %q", cmd)
		}
	})
}

// symTree is a tree with symlinks: to a directory in the worktree, into the scratch, to a file, a dangling one, one
// as the hook's cwd, links to directories inside trees, at depth one and three, and the relative links of the mv
// reports on PR #985.
func symTree(t *testing.T) tree {
	t.Helper()
	tr := newTree(t)
	for _, d := range []string{"tree", "deep/a/b", "deploy", "real", "k", "d/e", "k2", "plain"} {
		if err := os.MkdirAll(filepath.Join(tr.wt, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"tree/f.txt", "prod", "k/s", "t", "plain/p.txt"} {
		if err := os.WriteFile(filepath.Join(tr.wt, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{"deploy/prod": "../real", "k/l": "s", "k2/prod": "../t"} {
		if err := os.Symlink(target, filepath.Join(tr.wt, link)); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{"ldir": tr.wt + "/sub", "lscr": tr.scratch + "/x", "lfile": tr.wt + "/a.txt",
		"dangling": tr.wt + "/gone", "cwdl": tr.wt + "/sub", "tree/inner": tr.wt + "/sub", "deep/a/b/inner": tr.out} {
		if err := os.Symlink(target, filepath.Join(tr.wt, link)); err != nil {
			t.Fatal(err)
		}
	}
	return tr
}

// symCase is one command with the hook's cwd below the worktree and whether a person is spared.
type symCase struct {
	cmd, cwd string
	want     bool
}

// symCases are the PM-14 symlink cases: a symlink to a directory, or one that does not resolve, as source,
// destination, parent component, cwd or anywhere in a moved or removed tree asks a person; an mv also asks for an
// existing directory as destination and for a symlink of any kind as source or anywhere in its tree.
func symCases(tr tree) []symCase {
	return []symCase{
		{"rm ldir", "", false}, {"rm -f ldir", "", false}, {"rm -r ldir", "", false},
		{"mv ldir scripts", "", false}, {"mv ldir moved", "", false}, {"mv lscr moved", "", false},
		{"mv a.txt ldir", "", false}, {"mv a.txt ldir/a.txt", "", false}, {"rm ldir/c.txt", "", false},
		{"rm " + tr.wt + "/ldir/c.txt", "", false}, {"rm c.txt", "cwdl", false},
		{"rm dangling", "", false}, {"mv dangling d2", "", false}, {"mv a.txt dangling", "", false},
		{"rm -r tree", "", false}, {"mv tree moved", "", false}, {"rm -r deep", "", false},
		{"mv deep " + tr.scratch + "/deep", "", false},
		{"rm lfile", "", true}, {"mv lfile l2", "", false}, {"rm -rf sub", "", true}, {"mv sub moved", "", true},
		{"rm c.txt", "sub", true},
		{"mv prod deploy", "", false}, {"mv prod deploy/prod", "", false}, {"mv prod prod2", "", true},
		{"mv k/l scripts", "", false}, {"mv k/l moved", "", false}, {"mv k/s moved", "", true},
		{"mv k d/e/deploy", "", false}, {"mv k2 d/e/deploy", "", false}, {"mv plain d/e/deploy", "", true},
		{"mv a.txt d/e/a.txt", "", true}, {"mv a.txt d/e", "", false}, {"mv plain d", "", false},
		{"rm k/l", "", true}, {"rm -r k", "", true}, {"rm -r k2", "", true},
	}
}

// checkSymCases runs the symlink cases through host.
func checkSymCases(t *testing.T, host Host) {
	t.Helper()
	tr := symTree(t)
	for _, tc := range symCases(tr) {
		pl := tr.places()
		pl.Cwd = filepath.Join(tr.wt, tc.cwd)
		if got := Moves(t.Context(), bashTool, tc.cmd, pl, host); got != tc.want {
			t.Errorf("PM-14: %q in %q = %v, want %v", tc.cmd, tc.cwd, got, tc.want)
		}
	}
}

// TestMovesSymlinkedDirLocal covers PM-14 on fanind's own host: a symlink to a directory asks a person.
func TestMovesSymlinkedDirLocal(t *testing.T) { checkSymCases(t, Local) }

// TestMovesUncleanCwd covers PM-14: a hook cwd that is no literal path word, such as one with a backslash and a quote
// that a fish login shell would end the quoted word at, is refused before anything reaches the worker host.
func TestMovesUncleanCwd(t *testing.T) {
	const wt, scratch = "/srv/fanin", "/srv/fanin-run"
	for _, cwd := range []string{wt + `/x\'; id; echo '`, wt + `/a\\b`, wt + "/a b"} {
		t.Run("PM-14_"+cwd, func(t *testing.T) {
			r := &hostRunner{out: wt + "\n" + scratch + "\n" + wt + "\n\n"}
			pl := Places{Cwd: cwd, Worktree: wt, Scratch: scratch}
			if Moves(t.Context(), bashTool, "rm a.txt", pl, OnHost(r)) {
				t.Errorf("rm a.txt allowed with cwd %q", cwd)
			}
			if r.argv != nil {
				t.Errorf("the host was asked with cwd %q: %q", cwd, r.argv)
			}
		})
	}
}

// TestMovesDestinationRoot covers PM-13 and PM-14: an mv is judged where it lands, a file by its new path and a
// directory by each entry below the destination, so a guarded glob that meets only the destination refuses; an
// existing directory as destination asks a person.
func TestMovesDestinationRoot(t *testing.T) {
	tr := newTree(t)
	pl := tr.places()
	pl.Guarded = []string{"sub/a.txt", "moved/d.txt"}
	for _, cmd := range []string{"mv a.txt other/a.txt", "mv other elsewhere"} {
		if !Moves(t.Context(), bashTool, cmd, pl, Local) {
			t.Errorf("%q refused; its destination meets no guarded glob", cmd)
		}
	}
	for _, cmd := range []string{"mv a.txt sub", "mv a.txt sub/a.txt", "mv a.txt other", "mv other moved",
		"mv -n other " + tr.wt + "/moved"} {
		if Moves(t.Context(), bashTool, cmd, pl, Local) {
			t.Errorf("PM-13: %q allowed, want it refused for %q", cmd, pl.Guarded)
		}
	}
}
