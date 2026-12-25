package sched

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/mirror"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	lfsBlobA  = "1111111111111111111111111111111111111111"
	lfsBlobB  = "2222222222222222222222222222222222222222"
	lfsBlobC  = "3333333333333333333333333333333333333333"
	lfsPathA  = "e2e/base line.png"
	lfsPathB  = "e2e/b.png"
	lfsDataA  = "png a\x00\n"
	lfsDataB  = "png b\x00\n"
	lfsCommon = "/w/alpha/.git"
	lfsSrc    = "HEAD"
)

// lfsProbe answers the pointer read of a push without LFS files and hands every other call to the recording runner.
type lfsProbe struct{ runtime.Runner }

func (l lfsProbe) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	if slices.Contains(cmd.Argv, "rev-list") {
		return runtime.Result{Stdout: []byte(rhSHA + "\n")}, nil
	}
	return l.Runner.Run(ctx, cmd)
}

func lfsOid(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

func lfsPointerText(data string) string {
	return fmt.Sprintf("version https://git-lfs.github.com/spec/v1\noid sha256:%s\nsize %d\n", lfsOid(data), len(data))
}

// lfsBlob is one answer of git cat-file --batch.
func lfsBlob(sha, body string) string { return fmt.Sprintf("%s blob %d\n%s\n", sha, len(body), body) }

// lfsRig is a delivery whose mirror is a real directory and whose every command is scripted.
type lfsRig struct {
	rhDelivery
	t   *testing.T
	dir string
}

func newLFSRig(t *testing.T) lfsRig {
	t.Helper()
	h := newRHDelivery(t, &rhForge{})
	dir := t.TempDir()
	h.d.Local = h.d.Local.(lfsProbe).Runner
	h.d.Mirror = func(config.Project) string { return dir }
	return lfsRig{rhDelivery: h, t: t, dir: dir}
}

func (r lfsRig) git(args ...string) []string { return append([]string{gitBin, "-C", r.dir}, args...) }

func (r lfsRig) expectFetch(src string) {
	r.local.Expect(r.git("fetch", "-q", rhAddress+":"+rhWorktree, "+"+src+":"+rhRef), testutil.Reply{})
}

func (r lfsRig) expectList(reply testutil.Reply) {
	r.local.Expect(r.git("rev-list", "--objects", "--filter=blob:limit=1024", "--filter=object:type=blob", rhRef,
		"--not", "--remotes=origin"), reply)
}

func (r lfsRig) expectRead(reply testutil.Reply) { r.local.Expect(r.git("cat-file", "--batch"), reply) }

// expectPointers scripts the read of two pointers, one of them at two paths, and a small text file.
func (r lfsRig) expectPointers() {
	r.expectList(testutil.Reply{Stdout: rhSHA + "\n" + lfsBlobA + " " + lfsPathA + "\n" + lfsBlobB + " " + lfsPathB + "\n" +
		lfsBlobC + " notes.md\n"})
	r.expectRead(testutil.Reply{Stdout: lfsBlob(lfsBlobA, lfsPointerText(lfsDataA)) + lfsBlob(lfsBlobB, lfsPointerText(lfsDataB)) +
		lfsBlob(lfsBlobC, "oid sha256: is no pointer\n")})
}

func (r lfsRig) expectTool(reply testutil.Reply) { r.local.Expect(r.git("lfs", "version"), reply) }

func (r lfsRig) expectStore(reply testutil.Reply) {
	r.remote.Expect([]string{gitBin, "-C", rhWorktree, "rev-parse", "--path-format=absolute", "--git-common-dir"}, reply)
}

func (r lfsRig) expectObject(data string, reply testutil.Reply) {
	oid := lfsOid(data)
	r.remote.Expect([]string{"cat", "--", lfsCommon + "/lfs/objects/" + oid[:2] + "/" + oid[2:4] + "/" + oid}, reply)
}

func (r lfsRig) expectHistory(blob string, reply testutil.Reply) {
	r.local.Expect(r.git("log", "-1", "--format=%H", "--find-object="+blob, "--remotes=origin"), reply)
}

func (r lfsRig) expectUpload(reply testutil.Reply, data ...string) {
	args := strings.Fields("lfs push --object-id " + rhOrigin)
	for _, d := range data {
		args = append(args, lfsOid(d))
	}
	r.local.Expect(r.git(args...), reply)
}

func (r lfsRig) expectRefPush() {
	r.local.Expect(r.git("push", "-q", rhOrigin, rhRef+":refs/heads/"+rhBranch), testutil.Reply{})
}

func (r lfsRig) stored(data string) string {
	oid := lfsOid(data)
	return filepath.Join(r.dir, "lfs", "objects", oid[:2], oid[2:4], oid)
}

func (r lfsRig) store(data, content string) {
	r.t.Helper()
	if err := os.MkdirAll(filepath.Dir(r.stored(data)), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(r.stored(data), []byte(content), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r lfsRig) pushTree() error {
	return r.d.PushTree(r.t.Context(), rhProject(), rhWorktree, lfsSrc, rhBranch)
}

// done checks that every scripted call ran and that no command on the host got an env or a stdin.
func (r lfsRig) done() {
	r.t.Helper()
	r.local.Done()
	r.remote.Done()
	for _, c := range r.remote.Calls() {
		if len(c.Env) != 0 || len(c.Stdin) != 0 {
			r.t.Errorf("host call %q got env %q and stdin %q, want neither", c.Argv, c.Env, c.Stdin)
		}
	}
}

func (r lfsRig) assertNoRefPush() {
	r.t.Helper()
	for _, c := range r.local.Calls() {
		if slices.Contains(c.Argv, rhRef+":refs/heads/"+rhBranch) {
			r.t.Errorf("ref push %q recorded, want none", c.Argv)
		}
	}
	if len(r.feed.calls) != 0 {
		r.t.Errorf("feeds = %v, want none before a push", r.feed.calls)
	}
}

// see SCENARIOS RH-48
func TestRH48LFSFailureStopsThePushBeforeTheRef(t *testing.T) {
	boom := errors.New("boom")
	found := testutil.Reply{Stdout: lfsCommon + "\n"}
	noFile := testutil.Reply{ExitCode: 1, Stderr: "cat: No such file or directory"}
	for _, tc := range []struct {
		name  string
		setup func(r lfsRig)
		is    error
		want  []string
	}{
		{"missing_object", func(r lfsRig) {
			r.expectPointers()
			r.expectTool(testutil.Reply{})
			r.expectStore(found)
			r.expectObject(lfsDataA, noFile)
			r.expectHistory(lfsBlobA, testutil.Reply{})
		}, ErrLFSObject, []string{lfsOid(lfsDataA), lfsPathA, "git add and commit"}},
		{"wrong_checksum", func(r lfsRig) {
			r.expectPointers()
			r.expectTool(testutil.Reply{})
			r.expectStore(found)
			r.expectObject(lfsDataA, testutil.Reply{Stdout: lfsDataA})
			r.expectObject(lfsDataB, testutil.Reply{Stdout: "cut"})
		}, ErrLFSObject, []string{lfsOid(lfsDataB), lfsPathB, lfsOid("cut"), "git add"}},
		{"no_git_lfs", func(r lfsRig) {
			r.expectPointers()
			r.expectTool(testutil.Reply{ExitCode: 1, Stderr: "git: 'lfs' is not a git command."})
		}, ErrNoLFS, []string{"install git-lfs", "control host"}},
		{"refused_upload", func(r lfsRig) {
			r.expectPointers()
			r.expectTool(testutil.Reply{})
			r.expectStore(found)
			r.expectObject(lfsDataA, testutil.Reply{Stdout: lfsDataA})
			r.expectObject(lfsDataB, testutil.Reply{Stdout: lfsDataB})
			r.expectUpload(testutil.Reply{ExitCode: 2, Stderr: "batch response: quota"}, lfsDataA, lfsDataB)
		}, ErrLFSUpload, []string{lfsOid(lfsDataA), "quota", "credential"}},
		{"host_unreachable", func(r lfsRig) {
			r.expectPointers()
			r.expectTool(testutil.Reply{})
			r.expectStore(found)
			r.expectObject(lfsDataA, testutil.Reply{Err: sshexec.ErrHostUnreachable})
		}, sshexec.ErrHostUnreachable, []string{lfsOid(lfsDataA), rhHost}},
		{"origin_history_unreadable", func(r lfsRig) {
			r.expectPointers()
			r.expectTool(testutil.Reply{})
			r.expectStore(found)
			r.expectObject(lfsDataA, noFile)
			r.expectHistory(lfsBlobA, testutil.Reply{Err: boom})
		}, boom, []string{lfsOid(lfsDataA)}},
		{"store_unreadable", func(r lfsRig) {
			r.expectPointers()
			r.expectTool(testutil.Reply{})
			r.expectStore(testutil.Reply{Err: boom})
		}, boom, []string{rhWorktree, rhHost}},
		{"store_without_a_path", func(r lfsRig) {
			r.expectPointers()
			r.expectTool(testutil.Reply{})
			r.expectStore(testutil.Reply{Stdout: "\n"})
		}, ErrLFSObject, []string{rhWorktree, rhHost}},
		{"mirror_not_writable", func(r lfsRig) {
			if err := os.WriteFile(filepath.Join(r.dir, "lfs"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			r.expectPointers()
			r.expectTool(testutil.Reply{})
			r.expectStore(found)
		}, nil, []string{lfsOid(lfsDataA), "writable"}},
		{"mirror_store_not_creatable", func(r lfsRig) {
			if err := os.Symlink(filepath.Join(r.dir, "gone"), filepath.Join(r.dir, "lfs")); err != nil {
				t.Fatal(err)
			}
			r.expectPointers()
			r.expectTool(testutil.Reply{})
			r.expectStore(found)
			r.expectObject(lfsDataA, testutil.Reply{Stdout: lfsDataA})
		}, nil, []string{lfsOid(lfsDataA), "writable"}},
		{"commits_unreadable", func(r lfsRig) { r.expectList(testutil.Reply{Err: boom}) }, boom, []string{rhBranch}},
		{"files_unreadable", func(r lfsRig) {
			r.expectList(testutil.Reply{Stdout: lfsBlobA + " a\n"})
			r.expectRead(testutil.Reply{Err: boom})
		}, boom, []string{rhBranch}},
		{"file_missing_in_the_mirror", func(r lfsRig) {
			r.expectList(testutil.Reply{Stdout: lfsBlobA + " a\n"})
			r.expectRead(testutil.Reply{Stdout: lfsBlobA + " missing\n"})
		}, errLFSRead, []string{lfsBlobA}},
		{"file_cut_short", func(r lfsRig) {
			r.expectList(testutil.Reply{Stdout: lfsBlobA + " a\n"})
			r.expectRead(testutil.Reply{Stdout: lfsBlobA + " blob 99\nshort\n"})
		}, errLFSRead, []string{lfsBlobA}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newLFSRig(t)
			r.expectFetch(lfsSrc)
			tc.setup(r)
			err := r.pushTree()
			if err == nil || (tc.is != nil && !errors.Is(err, tc.is)) {
				t.Fatalf("PushTree = %v, want %v", err, tc.is)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("err = %v, want it to name %q", err, w)
				}
			}
			r.done()
			r.assertNoRefPush()
		})
	}
	t.Run("host_gone_after_the_fetch", func(t *testing.T) {
		r := newLFSRig(t)
		asked := 0
		r.d.Host = func(string) (mirror.Host, error) {
			if asked++; asked > 1 {
				return mirror.Host{}, boom
			}
			return mirror.Host{Name: rhHost, Address: rhAddress, Runner: r.remote, SSHCommand: rhSSH}, nil
		}
		r.expectFetch(lfsSrc)
		r.expectPointers()
		r.expectTool(testutil.Reply{})
		if err := r.pushTree(); !errors.Is(err, boom) {
			t.Errorf("PushTree = %v, want the host's error", err)
		}
		r.done()
		r.assertNoRefPush()
	})
	t.Run("fanin_push_pushes_no_ref_and_opens_no_PR", func(t *testing.T) {
		f := &rhForge{}
		r := newLFSRig(t)
		r.d.Forge = func(context.Context, config.Project) (PushForge, error) { return f, nil }
		r.expectFetch("refs/heads/" + rhBranch)
		r.local.Expect(r.git(rhRevParse, "--verify", rhRef+"^{commit}"), testutil.Reply{Stdout: rhSHA + "\n"})
		r.expectPointers()
		r.expectTool(testutil.Reply{ExitCode: 1})
		_, err := r.d.Deliver(t.Context(), rhRequest(rhProject()))
		if !errors.Is(err, ErrNoLFS) || errors.Is(err, ErrPushRejected) {
			t.Errorf("Deliver = %v, want ErrNoLFS and no rejected push", err)
		}
		r.done()
		r.assertNoRefPush()
		if len(f.opened) != 0 {
			t.Errorf("opened %+v, want no PR", f.opened)
		}
	})
}

// see SCENARIOS RH-47
func TestRH47LFSObjectsReachOriginBeforeTheRef(t *testing.T) {
	// The script is ordered, so the recorded calls prove upload before ref.
	expectAll := func(r lfsRig) {
		r.expectPointers()
		r.expectTool(testutil.Reply{})
		r.expectStore(testutil.Reply{Stdout: lfsCommon + "\n"})
		r.expectObject(lfsDataA, testutil.Reply{Stdout: lfsDataA})
		r.expectObject(lfsDataB, testutil.Reply{Stdout: lfsDataB})
		r.expectUpload(testutil.Reply{}, lfsDataA, lfsDataB)
		r.expectRefPush()
	}
	assertStored := func(t *testing.T, r lfsRig, data ...string) {
		t.Helper()
		for _, d := range data {
			got, err := os.ReadFile(r.stored(d))
			if diff := cmp.Diff(d, string(got)); err != nil || diff != "" {
				t.Errorf("object in the mirror: %v (-want +got):\n%s", err, diff)
			}
		}
	}
	t.Run("PushTree", func(t *testing.T) {
		r := newLFSRig(t)
		r.expectFetch(lfsSrc)
		expectAll(r)
		if err := r.pushTree(); err != nil {
			t.Fatalf("PushTree: %v", err)
		}
		r.done()
		assertStored(t, r, lfsDataA, lfsDataB)
		for _, c := range r.remote.Calls() {
			if c.Argv[0] == "cat" && c.Timeout != runtime.GitNetTimeout {
				t.Errorf("%q has limit %s, want %s", c.Argv, c.Timeout, runtime.GitNetTimeout)
			}
		}
		for _, c := range r.local.Calls() {
			if slices.Contains(c.Argv, "--object-id") && c.Timeout != runtime.GitNetTimeout {
				t.Errorf("%q has limit %s, want %s", c.Argv, c.Timeout, runtime.GitNetTimeout)
			}
			if want := lfsBlobA + "\n" + lfsBlobB + "\n" + lfsBlobC + "\n"; slices.Contains(c.Argv, "cat-file") && string(c.Stdin) != want {
				t.Errorf("cat-file read %q, want %q", c.Stdin, want)
			}
		}
	})
	t.Run("Deliver", func(t *testing.T) {
		r := newLFSRig(t)
		r.expectFetch("refs/heads/" + rhBranch)
		r.local.Expect(r.git(rhRevParse, "--verify", rhRef+"^{commit}"), testutil.Reply{Stdout: rhSHA + "\n"})
		expectAll(r)
		r.local.Expect(r.git("log", "-1", "--format=%s", rhRef), testutil.Reply{Stdout: rhTitle + "\n"})
		if ans, err := r.d.Deliver(t.Context(), rhRequest(rhProject())); err != nil || ans.PR != prNumber {
			t.Fatalf("Deliver = %+v, %v; want PR %d", ans, err, prNumber)
		}
		r.done()
		assertStored(t, r, lfsDataA, lfsDataB)
	})
	t.Run("an_object_in_the_mirror_is_not_read_again_and_a_broken_one_is_replaced", func(t *testing.T) {
		r := newLFSRig(t)
		r.store(lfsDataA, lfsDataA)
		r.store(lfsDataB, "cut")
		r.expectFetch(lfsSrc)
		r.expectPointers()
		r.expectTool(testutil.Reply{})
		r.expectStore(testutil.Reply{Stdout: lfsCommon + "\n"})
		r.expectObject(lfsDataB, testutil.Reply{Stdout: lfsDataB})
		r.expectUpload(testutil.Reply{}, lfsDataA, lfsDataB)
		r.expectRefPush()
		if err := r.pushTree(); err != nil {
			t.Fatalf("PushTree: %v", err)
		}
		r.done()
		assertStored(t, r, lfsDataA, lfsDataB)
	})
	t.Run("an_object_at_two_paths_is_moved_once", func(t *testing.T) {
		r := newLFSRig(t)
		r.expectFetch(lfsSrc)
		r.expectList(testutil.Reply{Stdout: lfsBlobA + " a\n" + lfsBlobB + " b\n"})
		r.expectRead(testutil.Reply{Stdout: lfsBlob(lfsBlobA, lfsPointerText(lfsDataA)) +
			lfsBlob(lfsBlobB, lfsPointerText(lfsDataA)+"\n")})
		r.expectTool(testutil.Reply{})
		r.expectStore(testutil.Reply{Stdout: lfsCommon + "\n"})
		r.expectObject(lfsDataA, testutil.Reply{Stdout: lfsDataA})
		r.expectUpload(testutil.Reply{}, lfsDataA)
		r.expectRefPush()
		if err := r.pushTree(); err != nil {
			t.Fatalf("PushTree: %v", err)
		}
		r.done()
	})
	t.Run("a_reverted_pointer_origin_has_needs_no_object", func(t *testing.T) {
		r := newLFSRig(t)
		r.expectFetch(lfsSrc)
		r.expectList(testutil.Reply{Stdout: lfsBlobA + " a\n"})
		r.expectRead(testutil.Reply{Stdout: lfsBlob(lfsBlobA, lfsPointerText(lfsDataA))})
		r.expectTool(testutil.Reply{})
		r.expectStore(testutil.Reply{Stdout: lfsCommon + "\n"})
		r.expectObject(lfsDataA, testutil.Reply{ExitCode: 1})
		r.expectHistory(lfsBlobA, testutil.Reply{Stdout: rhSHA + "\n"})
		r.expectRefPush()
		if err := r.pushTree(); err != nil {
			t.Fatalf("PushTree: %v", err)
		}
		r.done()
	})
}

// see SCENARIOS RH-47
func TestRH47ABranchWithoutPointersRunsNoLFSCommand(t *testing.T) {
	for name, files := range map[string]string{
		"no_small_file": "",
		"no_pointer":    "docs\n",
		"no_oid":        "version https://git-lfs.github.com/spec/v1\nsize 3\n",
		"short_oid":     "version https://git-lfs.github.com/spec/v1\noid sha256:abc\nsize 3\n",
		"odd_oid":       "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("/", 64) + "\nsize 3\n",
		"quoted_later":  "example:\n" + lfsPointerText(lfsDataA),
	} {
		t.Run(name, func(t *testing.T) {
			r := newLFSRig(t)
			r.expectFetch(lfsSrc)
			if files == "" {
				r.expectList(testutil.Reply{Stdout: rhSHA + "\n"})
			} else {
				r.expectList(testutil.Reply{Stdout: rhSHA + "\n" + lfsBlobA + " a\n"})
				r.expectRead(testutil.Reply{Stdout: lfsBlob(lfsBlobA, files)})
			}
			r.expectRefPush()
			if err := r.pushTree(); err != nil {
				t.Fatalf("PushTree: %v", err)
			}
			r.done()
			if calls := r.remote.Calls(); len(calls) != 0 {
				t.Errorf("host ran %q, want nothing", calls)
			}
		})
	}
}
