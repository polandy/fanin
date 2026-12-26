package runtmp

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const run1 = "alpha-7-run-1"

func localDirs(t *testing.T) Dirs {
	t.Helper()
	return Dirs{Base: t.TempDir(), UID: os.Getuid()}
}

func mustMake(t *testing.T, d Dirs, run model.RunID, sub string) string {
	t.Helper()
	dir, err := d.Make(t.Context(), LocalHost, run, sub)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func write(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func gone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s: %v, want gone", path, err)
	}
}

func stays(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("%s: %v, want it untouched", path, err)
	}
}

// see SCENARIOS SP-39
func TestMake(t *testing.T) {
	t.Run("SP-39_the_run_directory_and_its_root_are_private_and_a_second_make_keeps_the_files", func(t *testing.T) {
		d := localDirs(t)
		dir := mustMake(t, d, run1, "")
		if want := filepath.Join(d.Root(), run1); dir != want {
			t.Fatalf("dir = %s, want %s", dir, want)
		}
		write(t, filepath.Join(dir, "f"))
		sub := mustMake(t, d, run1, VerifySub)
		if want := filepath.Join(dir, VerifySub); sub != want {
			t.Errorf("sub = %s, want %s", sub, want)
		}
		for _, p := range []string{d.Root(), dir, sub} {
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != dirMode {
				t.Errorf("%s has mode %o, want %o", p, fi.Mode().Perm(), dirMode)
			}
		}
		stays(t, filepath.Join(dir, "f"))
	})

	t.Run("SP-39_a_directory_that_cannot_be_made_is_an_error_with_its_path", func(t *testing.T) {
		d := localDirs(t)
		write(t, d.Root())
		_, err := d.Make(t.Context(), "", run1, "")
		if !errors.Is(err, ErrNotRunDir) || !strings.Contains(err.Error(), d.Root()) {
			t.Errorf("Make over a file = %v, want ErrNotRunDir naming %s", err, d.Root())
		}
		d.Base = filepath.Join(d.Base, "missing")
		if _, err := d.Make(t.Context(), "", run1, ""); !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), d.Root()) {
			t.Errorf("Make without a base = %v, want ErrNotExist naming %s", err, d.Root())
		}
	})

	t.Run("SP-39_a_symlink_at_the_run_directory_is_never_used", func(t *testing.T) {
		d := localDirs(t)
		if err := os.Mkdir(d.Root(), dirMode); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), filepath.Join(d.Root(), run1)); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Make(t.Context(), "", run1, ""); !errors.Is(err, ErrNotRunDir) {
			t.Errorf("Make = %v, want ErrNotRunDir", err)
		}
	})

	t.Run("SP-39_a_name_that_is_no_run_ID_is_refused", func(t *testing.T) {
		d := localDirs(t)
		for _, id := range []model.RunID{"", "..", "../x-run-1", "a/b-run-1", "a-run-0", "a", "-a-run-1", ".a-run-1", "a b-run-1"} {
			if _, err := d.Make(t.Context(), "", id, ""); !errors.Is(err, ErrNotRunDir) {
				t.Errorf("Make(%q) = %v, want ErrNotRunDir", id, err)
			}
		}
		for _, id := range []model.RunID{run1, "img-release-app-v1.2_3-run-12", "p#4-run-1", "a-run-2-run-1"} {
			mustMake(t, d, id, "")
		}
	})
}

// see SCENARIOS SW-22, SW-23
func TestRemoveAndList(t *testing.T) {
	t.Run("SW-22_a_tree_with_read-only_directories_goes_and_a_second_removal_is_nil", func(t *testing.T) {
		d := localDirs(t)
		dir := mustMake(t, d, run1, "")
		other := mustMake(t, d, "alpha-7-run-2", "")
		ro := filepath.Join(dir, "mod", "pkg")
		if err := os.MkdirAll(ro, 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(ro, "f"))
		for _, p := range []string{ro, filepath.Dir(ro)} {
			if err := os.Chmod(p, 0o500); err != nil {
				t.Fatal(err)
			}
		}
		for range 2 {
			if err := d.Remove(t.Context(), "", run1); err != nil {
				t.Fatal(err)
			}
		}
		gone(t, dir)
		stays(t, other)
	})

	t.Run("SW-22_no_root_lists_nothing_and_removes_nothing", func(t *testing.T) {
		d := localDirs(t)
		if ents, err := d.List(t.Context(), ""); err != nil || len(ents) != 0 {
			t.Errorf("List = %v, %v; want none", ents, err)
		}
		if err := d.Remove(t.Context(), "", run1); err != nil {
			t.Errorf("Remove = %v, want nil", err)
		}
	})

	t.Run("SW-23_a_symlink_a_file_and_a_foreign_name_are_listed_as_odd_and_never_removed", func(t *testing.T) {
		d := localDirs(t)
		dir := mustMake(t, d, run1, "")
		target := t.TempDir()
		write(t, filepath.Join(target, "keep"))
		link, file, foreign := filepath.Join(d.Root(), "b-run-1"), filepath.Join(d.Root(), "c-run-1"), filepath.Join(d.Root(), "notes")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		write(t, file)
		if err := os.Mkdir(foreign, 0o700); err != nil {
			t.Fatal(err)
		}
		ents, err := d.List(t.Context(), "")
		if err != nil {
			t.Fatal(err)
		}
		want := []Entry{{Name: run1, Path: dir}, {Name: "b-run-1", Path: link, Odd: oddSymlink},
			{Name: "c-run-1", Path: file, Odd: oddFile}, {Name: "notes", Path: foreign, Odd: oddName}}
		if diff := cmp.Diff(want, ents); diff != "" {
			t.Errorf("List (-want +got):\n%s", diff)
		}
		for _, e := range want[1:] {
			if err := d.Remove(t.Context(), "", model.RunID(e.Name)); !errors.Is(err, ErrNotRunDir) {
				t.Errorf("Remove(%s) = %v, want ErrNotRunDir", e.Name, err)
			}
			stays(t, e.Path)
		}
		stays(t, filepath.Join(target, "keep"))
	})

	t.Run("SW-23_directories_of_another_user_are_refused", func(t *testing.T) {
		d := localDirs(t)
		d.UID++
		if err := os.MkdirAll(filepath.Join(d.Root(), run1), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := d.List(t.Context(), ""); !errors.Is(err, ErrNotRunDir) {
			t.Errorf("List = %v, want ErrNotRunDir", err)
		}
		if err := d.Remove(t.Context(), "", run1); !errors.Is(err, ErrNotRunDir) {
			t.Errorf("Remove = %v, want ErrNotRunDir", err)
		}
		if _, err := d.Make(t.Context(), "", run1, ""); !errors.Is(err, ErrNotRunDir) {
			t.Errorf("Make = %v, want ErrNotRunDir", err)
		}
		stays(t, filepath.Join(d.Root(), run1))
	})
}

const remoteHost = "nuc"

func remoteDirs(t *testing.T) (Dirs, *testutil.RecordingRunner) {
	t.Helper()
	r := testutil.NewRecordingRunner(t)
	return Dirs{Base: t.TempDir(), UID: os.Getuid(), Hosts: func(host string) (runtime.Runner, error) {
		if host != remoteHost {
			return nil, errors.New("unknown host")
		}
		return r, nil
	}}, r
}

// see SCENARIOS SP-39, SW-22, SW-23: a remote host's directories are made, listed and removed through its runner.
func TestRemote(t *testing.T) {
	const root = "/tmp/fanin-run-1000"
	t.Run("SP-39_make_runs_on_the_host_and_answers_the_path_there", func(t *testing.T) {
		d, r := remoteDirs(t)
		r.Expect([]string{"sh", "-c", MakeScript, "sh", run1, ""}, testutil.Reply{Stdout: root + "/" + run1})
		r.Expect([]string{"sh", "-c", MakeScript, "sh", run1, VerifySub}, testutil.Reply{Stdout: root + "/" + run1 + "/" + VerifySub})
		r.Expect([]string{"sh", "-c", MakeScript, "sh", run1, ""}, testutil.Reply{Stdout: "motd"})
		r.Expect([]string{"sh", "-c", MakeScript, "sh", run1, ""}, testutil.Reply{ExitCode: 1, Stderr: "No space left"})
		if dir, err := d.Make(t.Context(), remoteHost, run1, ""); err != nil || dir != root+"/"+run1 {
			t.Errorf("Make = %q, %v", dir, err)
		}
		if dir, err := d.Make(t.Context(), remoteHost, run1, VerifySub); err != nil || dir != root+"/"+run1+"/"+VerifySub {
			t.Errorf("Make verify = %q, %v", dir, err)
		}
		if _, err := d.Make(t.Context(), remoteHost, run1, ""); !errors.Is(err, runtime.ErrOddAnswer) {
			t.Errorf("Make with an odd answer = %v, want ErrOddAnswer", err)
		}
		if _, err := d.Make(t.Context(), remoteHost, run1, ""); err == nil || !strings.Contains(err.Error(), run1) ||
			!strings.Contains(err.Error(), "No space left") {
			t.Errorf("failed Make = %v, want the path and the cause", err)
		}
	})

	t.Run("SW-23_list_names_what_is_no_run_directory", func(t *testing.T) {
		d, r := remoteDirs(t)
		list := []string{"sh", "-c", ListScript, "sh"}
		r.Expect(list, testutil.Reply{Stdout: root + "\x00dir " + run1 + "\x00symlink b-run-1\x00dir my notes\x00"})
		r.Expect(list, testutil.Reply{})
		r.Expect(list, testutil.Reply{Stdout: root + "\x00socket x\x00"})
		r.Expect(list, testutil.Reply{ExitCode: oddExit, Stderr: "no directory of this user"})
		ents, err := d.List(t.Context(), remoteHost)
		want := []Entry{{Name: run1, Path: root + "/" + run1}, {Name: "b-run-1", Path: root + "/b-run-1", Odd: oddSymlink},
			{Name: "my notes", Path: root + "/my notes", Odd: oddName}}
		if diff := cmp.Diff(want, ents); err != nil || diff != "" {
			t.Errorf("List: %v (-want +got):\n%s", err, diff)
		}
		if ents, err := d.List(t.Context(), remoteHost); err != nil || len(ents) != 0 {
			t.Errorf("List without a root = %v, %v; want none", ents, err)
		}
		if _, err := d.List(t.Context(), remoteHost); !errors.Is(err, runtime.ErrOddAnswer) {
			t.Errorf("List with an odd kind = %v, want ErrOddAnswer", err)
		}
		if _, err := d.List(t.Context(), remoteHost); !errors.Is(err, ErrNotRunDir) {
			t.Errorf("List of a foreign root = %v, want ErrNotRunDir", err)
		}
	})

	t.Run("SW-22_remove_runs_on_the_host_and_an_unknown_host_is_an_error", func(t *testing.T) {
		d, r := remoteDirs(t)
		r.Expect([]string{"sh", "-c", RemoveScript, "sh", run1}, testutil.Reply{})
		r.Expect([]string{"sh", "-c", RemoveScript, "sh", run1}, testutil.Reply{ExitCode: 1, Stderr: "busy"})
		if err := d.Remove(t.Context(), remoteHost, run1); err != nil {
			t.Error(err)
		}
		if err := d.Remove(t.Context(), remoteHost, run1); err == nil || !strings.Contains(err.Error(), run1) {
			t.Errorf("failed Remove = %v, want the path", err)
		}
		if err := d.Remove(t.Context(), "other", run1); !errors.Is(err, ErrNoHost) {
			t.Errorf("Remove on an unknown host = %v, want ErrNoHost", err)
		}
		d.Hosts = nil
		if err := d.Remove(t.Context(), remoteHost, run1); !errors.Is(err, ErrNoHost) {
			t.Errorf("Remove without hosts = %v, want ErrNoHost", err)
		}
	})
}
