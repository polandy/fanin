//go:build integration && linux

package runtmp

import (
	"context"
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

// movedBase runs the scripts in the local sh with base in the place of RemoteBase.
type movedBase struct{ base string }

func (m movedBase) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	argv := append([]string{}, cmd.Argv...)
	argv[2] = strings.Replace(argv[2], "r="+RemoteBase+"/", "r="+m.base+"/", 1)
	cmd.Argv = argv
	return exec.Runner{}.Run(ctx, cmd)
}

// see SCENARIOS SP-39, SW-22, SW-23: the scripts a remote host runs keep the rules of the local code.
func TestRemoteScripts(t *testing.T) {
	setup := func(t *testing.T) (Dirs, string) {
		t.Helper()
		base := t.TempDir()
		d := Dirs{UID: os.Getuid(), Hosts: func(string) (runtime.Runner, error) { return movedBase{base}, nil }}
		return d, Dirs{Base: base, UID: d.UID}.Root()
	}

	t.Run("SP-39_make_list_and_remove", func(t *testing.T) {
		d, root := setup(t)
		if ents, err := d.List(t.Context(), remoteHost); err != nil || len(ents) != 0 {
			t.Fatalf("List without a root = %v, %v", ents, err)
		}
		dir := filepath.Join(root, run1)
		for sub, want := range map[string]string{"": dir, VerifySub: filepath.Join(dir, VerifySub)} {
			if got, err := d.Make(t.Context(), remoteHost, run1, sub); err != nil || got != want {
				t.Fatalf("Make(%q) = %q, %v; want %q", sub, got, err, want)
			}
			fi, err := os.Stat(want)
			if err != nil || fi.Mode().Perm() != dirMode {
				t.Errorf("%s: %v, %v; want mode %o", want, fi, err, dirMode)
			}
		}
		ro := filepath.Join(dir, "mod")
		if err := os.Mkdir(ro, 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(ro, "f"))
		if err := os.Chmod(ro, 0o500); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := d.Remove(t.Context(), remoteHost, run1); err != nil {
				t.Fatal(err)
			}
		}
		gone(t, dir)
	})

	t.Run("SP-39_a_directory_another_call_made_first_is_taken", func(t *testing.T) {
		d, root := setup(t)
		mkdir, err := osexec.LookPath("mkdir")
		if err != nil {
			t.Fatal(err)
		}
		bin := t.TempDir()
		// The other call wins between the check and this mkdir, so the real one answers "File exists".
		racing := "#!/bin/sh\n" + mkdir + " \"$1\"\nexec " + mkdir + " \"$1\"\n"
		if err := os.WriteFile(filepath.Join(bin, "mkdir"), []byte(racing), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		want := filepath.Join(root, run1, VerifySub)
		if got, err := d.Make(t.Context(), remoteHost, run1, VerifySub); err != nil || got != want {
			t.Errorf("Make = %q, %v; want %q", got, err, want)
		}
	})

	t.Run("SW-23_a_symlink_a_file_and_a_foreign_name_stay", func(t *testing.T) {
		d, root := setup(t)
		if _, err := d.Make(t.Context(), remoteHost, run1, ""); err != nil {
			t.Fatal(err)
		}
		target := t.TempDir()
		write(t, filepath.Join(target, "keep"))
		link, file := filepath.Join(root, "b-run-1"), filepath.Join(root, "c-run-1")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		write(t, file)
		if err := os.Mkdir(filepath.Join(root, ".my notes"), 0o700); err != nil {
			t.Fatal(err)
		}
		ents, err := d.List(t.Context(), remoteHost)
		want := []Entry{{Name: run1, Path: filepath.Join(root, run1)}, {Name: "b-run-1", Path: link, Odd: oddSymlink},
			{Name: "c-run-1", Path: file, Odd: oddFile}, {Name: ".my notes", Path: filepath.Join(root, ".my notes"), Odd: oddName}}
		if diff := cmp.Diff(want, ents); err != nil || diff != "" {
			t.Errorf("List: %v (-want +got):\n%s", err, diff)
		}
		if err := d.Remove(t.Context(), remoteHost, "b-run-1"); !errors.Is(err, ErrNotRunDir) {
			t.Errorf("Remove of a symlink = %v, want ErrNotRunDir", err)
		}
		if err := d.Remove(t.Context(), remoteHost, "c-run-1"); !errors.Is(err, ErrNotRunDir) {
			t.Errorf("Remove of a file = %v, want ErrNotRunDir", err)
		}
		if _, err := d.Make(t.Context(), remoteHost, "b-run-1", ""); !errors.Is(err, ErrNotRunDir) {
			t.Errorf("Make over a symlink = %v, want ErrNotRunDir", err)
		}
		stays(t, link)
		stays(t, file)
		stays(t, filepath.Join(target, "keep"))
	})
}
