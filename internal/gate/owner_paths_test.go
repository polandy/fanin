package gate_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

const (
	ownerList = ".fanin/owner-paths"
	gateGo    = "internal/gate/gate.go"
)

// fileForge is a fakeForge that also reads repo files at a ref.
type fileForge struct {
	*fakeForge
	contents map[string]string
	err      error
	refs     []string
}

func (f *fileForge) File(_ context.Context, gotRepo, ref, p string) ([]byte, error) {
	f.refs = append(f.refs, ref)
	if f.err != nil {
		return nil, f.err
	}
	body, ok := f.contents[p]
	if !ok || gotRepo != repo {
		return nil, forge.ErrNotFound
	}
	return []byte(body), nil
}

func ownerTarget(t gate.Target) gate.Target {
	t.OwnerPathsFile = ownerList
	return t
}

func listing(body string) map[string]string { return map[string]string{ownerList: body} }

const fullList = "# fanind's guard code\ninternal/gate/\n\ninternal/scope/**\n"

func readOwner(t *testing.T, ff *fileForge, tg gate.Target) gate.Result {
	t.Helper()
	got, err := gate.Read(context.Background(), ff, tg)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestQL16OwnerPathsNeedGo: a green PR that changes a listed path, or the list itself, is RED with cause owner on
// both forges; the list is read from the base branch.
func TestQL16OwnerPathsNeedGo(t *testing.T) {
	tests := []struct {
		name   string
		files  []string
		reason string
	}{
		{"guard_code", []string{"main.go", gateGo}, "changes owner paths: " + gateGo},
		{"the_list_itself", []string{ownerList}, "changes owner paths: " + ownerList},
		{"several", []string{gateGo, "internal/scope/widen.go"}, "changes owner paths: " + gateGo + ", internal/scope/widen.go"},
	}
	forges := map[string]struct {
		pr     forge.PR
		target gate.Target
	}{
		forgeGH: {openPR(), githubTarget()},
		forgeGT: {openPR(check("ci", forge.CheckSuccess, 0), review(forge.CheckSuccess, 1, "")), giteaTarget()},
	}
	for fname, fg := range forges {
		for _, tc := range tests {
			t.Run(fname+"_"+tc.name, func(t *testing.T) {
				ff := &fileForge{fakeForge: answer(fg.pr), contents: listing(fullList)}
				ff.fakeForge.files = tc.files
				got := readOwner(t, ff, ownerTarget(fg.target))
				want := redAt(gate.CauseOwner, tc.reason, gate.OwnerPathsNeedGo)
				if diff := cmp.Diff(want, got); diff != "" {
					t.Fatalf("verdict (-want +got):\n%s", diff)
				}
				if diff := cmp.Diff([]string{base}, ff.refs); diff != "" {
					t.Errorf("list read at refs (-want +got):\n%s", diff)
				}
			})
		}
	}
}

// TestQL16OwnerPathsPass: a PR outside the list, a PR with the owner's go and a project without a list stay green.
func TestQL16OwnerPathsPass(t *testing.T) {
	tests := []struct {
		name  string
		tg    func(gate.Target) gate.Target
		reads bool
	}{
		{"outside_the_list", ownerTarget, true},
		{"owner_go", func(t gate.Target) gate.Target { t = ownerTarget(t); t.GuardGo = true; return t }, false},
		{"no_list_configured", func(t gate.Target) gate.Target { return t }, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ff := &fileForge{fakeForge: answer(openPR()), contents: listing(fullList)}
			ff.fakeForge.files = []string{"main.go", "docs/user/manual.md"}
			if tc.name != "outside_the_list" {
				ff.fakeForge.files = []string{gateGo}
			}
			got := readOwner(t, ff, tc.tg(githubTarget()))
			if !got.Verdict.IsGreen() {
				t.Fatalf("Read = %v; want green", got)
			}
			if (len(ff.refs) > 0) != tc.reads {
				t.Errorf("list reads = %d, want reads=%v", len(ff.refs), tc.reads)
			}
		})
	}
}

// TestQL16OwnerPathsFailClosed: a missing, invalid or unreadable list never lets the PR merge on its own.
func TestQL16OwnerPathsFailClosed(t *testing.T) {
	needsGo := []struct {
		name, reason string
		files        map[string]string
	}{
		{"missing", "owner path list " + ownerList + " not found on " + base, map[string]string{}},
		{"invalid_glob", "owner path list " + ownerList + " on " + base + " line 2: entry \"[\" is no valid glob", listing("ok/\n[\n")},
		{"absolute_entry", "owner path list " + ownerList + " on " + base + " line 1: entry \"/etc\" is absolute", listing("/etc\n")},
	}
	for _, tc := range needsGo {
		t.Run(tc.name, func(t *testing.T) {
			ff := &fileForge{fakeForge: answer(openPR()), contents: tc.files}
			ff.fakeForge.files = []string{"main.go"}
			got := readOwner(t, ff, ownerTarget(githubTarget()))
			if got.Verdict != gate.Red || got.Cause != gate.CauseOwner || len(got.Reasons) != 2 ||
				got.Reasons[1] != gate.OwnerPathsNeedGo {
				t.Fatalf("Read = %+v; want RED owner ending in %q", got, gate.OwnerPathsNeedGo)
			}
			if len(got.Reasons[0]) < len(tc.reason) || got.Reasons[0][:len(tc.reason)] != tc.reason {
				t.Errorf("reason = %q, want prefix %q", got.Reasons[0], tc.reason)
			}
		})
	}
	t.Run("forge_cannot_read_files", func(t *testing.T) {
		ff := answer(openPR())
		ff.files = []string{"main.go"}
		got, err := gate.Read(context.Background(), ff, ownerTarget(githubTarget()))
		if err != nil || got.Cause != gate.CauseOwner || got.Reasons[len(got.Reasons)-1] != gate.OwnerPathsNeedGo {
			t.Fatalf("Read = %+v, %v; want RED owner", got, err)
		}
	})
	t.Run("list_read_fails", func(t *testing.T) {
		ff := &fileForge{fakeForge: answer(openPR()), err: forge.ErrNetwork}
		ff.fakeForge.files = []string{"main.go"}
		if _, err := gate.Read(context.Background(), ff, ownerTarget(githubTarget())); !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("files_fail", func(t *testing.T) {
		ff := &fileForge{fakeForge: answer(openPR()), contents: listing(fullList)}
		ff.fakeForge.filesErr = forge.ErrNetwork
		if _, err := gate.Read(context.Background(), ff, ownerTarget(githubTarget())); !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("err = %v, want ErrUnreadable", err)
		}
	})
}

// TestQL16ShippedList: fanin's own owner-path list parses and every entry names a path that exists.
func TestQL16ShippedList(t *testing.T) {
	root := filepath.Join("..", "..")
	body, err := os.ReadFile(filepath.Join(root, ownerList))
	if err != nil {
		t.Fatal(err)
	}
	globs, err := gate.ParseOwnerPaths(body)
	if err != nil || len(globs) == 0 {
		t.Fatalf("ParseOwnerPaths = %v, %v; want entries", globs, err)
	}
	for _, g := range globs {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(g))); err != nil {
			t.Errorf("entry %s: %v", g, err)
		}
	}
}
