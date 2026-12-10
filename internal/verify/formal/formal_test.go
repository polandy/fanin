package formal

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/runtime"
)

const (
	covPath  = ".claude/skills/formal-verify-gate/coverage.md"
	syncSHA  = "0123abc"
	headSHA  = "fedcba9"
	srcFile  = "internal/gate/gate.go"
	areaGate = "gate"
	gateGlob = "internal/gate/**"
	gitDiff  = "diff"
)

func block(extra string) string {
	return "---\nproperty: p1\nstatement: s\nharm: h\ntool: tla\ntool_version: 1.8\ncommand: make tla\n" +
		"bounds: n<=3\nassumptions: none\nfiles:\n  - " + gateGlob + "\nfunctions:\n  - Gate.Run\nsync_commit: " + syncSHA + "\n" + extra + "---\n"
}

func without(key string) string {
	var out []string
	skip := false
	for _, l := range strings.Split(block(""), "\n") {
		if strings.HasPrefix(l, key+":") {
			skip = strings.HasSuffix(l, ":")
			continue
		}
		if skip && strings.HasPrefix(l, "  - ") {
			continue
		}
		skip = false
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// TestLoadFV3 (see SCENARIOS FV-3): coverage.md frontmatter is strict and names the key and the file.
func TestLoadFV3(t *testing.T) {
	second := strings.Replace(block(""), "property: p1", "property: p2", 1)
	tests := []struct {
		name    string
		data    string
		want    int
		wantErr error
		wantMsg string
	}{
		{name: "FV-3 one property then notes", data: block("") + "# Notes\n", want: 1},
		{name: "FV-3 two properties", data: block("") + second + "notes\n", want: 2},
		{name: "FV-3 unknown key", data: block("owner: me\n"), wantErr: ErrInvalid, wantMsg: "owner"},
		{name: "FV-3 missing key", data: without("bounds"), wantErr: ErrInvalid, wantMsg: "bounds"},
		{name: "FV-3 missing files list", data: without("files"), wantErr: ErrInvalid, wantMsg: "files"},
		{name: "FV-3 unknown tool", data: strings.Replace(block(""), "tool: tla", "tool: magic", 1), wantErr: ErrInvalid, wantMsg: "tool"},
		{name: "FV-3 bad glob", data: strings.Replace(block(""), gateGlob, "/abs", 1), wantErr: ErrInvalid, wantMsg: "files"},
		{name: "FV-3 bad sync commit", data: strings.Replace(block(""), syncSHA, "--all", 1), wantErr: ErrInvalid, wantMsg: "sync_commit"},
		{name: "FV-3 duplicate property", data: block("") + block(""), wantErr: ErrInvalid, wantMsg: "p1"},
		{name: "FV-3 no frontmatter", data: "# notes only\n", wantErr: ErrInvalid, wantMsg: covPath},
		{name: "FV-3 unterminated frontmatter", data: "---\nproperty: p1\n", wantErr: ErrInvalid, wantMsg: covPath},
		{name: "FV-3 malformed yaml", data: "---\nproperty: [oops\n---\n", wantErr: ErrInvalid, wantMsg: covPath},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recs, err := Load(fstest.MapFS{covPath: {Data: []byte(tt.data)}})
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) || !strings.Contains(err.Error(), tt.wantMsg) {
					t.Fatalf("Load error = %v, want %v naming %q", err, tt.wantErr, tt.wantMsg)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if len(recs) != tt.want {
				t.Fatalf("got %d records, want %d", len(recs), tt.want)
			}
			if recs[0].Area != areaGate || recs[0].File != covPath || recs[0].SyncCommit != syncSHA ||
				!cmp.Equal(recs[0].Files, []string{gateGlob}) {
				t.Errorf("record = %+v", recs[0])
			}
		})
	}
}

// TestLoadUnreadableFV7 (see SCENARIOS FV-7): an unreadable coverage file is an error, not an empty answer.
func TestLoadUnreadableFV7(t *testing.T) {
	fsys := fstest.MapFS{covPath: {Data: []byte("x"), Mode: 0}}
	bad := badFS{fsys}
	if _, err := Load(bad); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("Load error = %v, want ErrUnreadable", err)
	}
	if recs, err := Load(fstest.MapFS{}); err != nil || len(recs) != 0 {
		t.Fatalf("no skills = %v, %v; want none", recs, err)
	}
}

type badFS struct{ fstest.MapFS }

func (b badFS) ReadFile(string) ([]byte, error) { return nil, errors.New("denied") }

// TestSelectFV6 (see SCENARIOS FV-6): areas whose files globs match a changed file.
func TestSelectFV6(t *testing.T) {
	gate := Record{Area: areaGate, Property: "a", Files: []string{gateGlob}}
	gate2 := Record{Area: areaGate, Property: "b", Files: []string{srcFile}}
	store := Record{Area: "store", Property: "c", Files: []string{"internal/store/*.go"}}
	all := []Record{gate, gate2, store}
	tests := []struct {
		name    string
		changed []string
		want    []Record
	}{
		{"FV-6 glob match", []string{"internal/gate/x/y.go"}, []Record{gate}},
		{"FV-6 exact and glob", []string{srcFile}, []Record{gate, gate2}},
		{"FV-6 two areas", []string{srcFile, "internal/store/s.go"}, []Record{gate, gate2, store}},
		{"FV-6 no match", []string{"README.md", "internal/store/sub/s.go"}, nil},
		{"FV-6 no files", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if diff := cmp.Diff(tt.want, Select(all, tt.changed)); diff != "" {
				t.Errorf("Select mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

type call struct {
	out string
	err error
}

type fakeRunner struct {
	calls [][]string
	dirs  []string
	by    map[string]call
}

func (f *fakeRunner) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	f.calls = append(f.calls, cmd.Argv)
	f.dirs = append(f.dirs, cmd.Dir)
	c, ok := f.by[cmd.Argv[1]]
	if !ok {
		return runtime.Result{}, errors.New("unexpected git " + cmd.Argv[1])
	}
	return runtime.Result{Stdout: []byte(c.out)}, c.err
}

func exit(code int) error { return &runtime.ExitError{Code: code} }

// TestStalenessFV6 (see SCENARIOS FV-6): stale when covered files changed past sync_commit.
func TestStalenessFV6(t *testing.T) {
	rec := Record{Area: areaGate, Property: "p1", Files: []string{gateGlob}, SyncCommit: syncSHA, Repo: "/repo"}
	ok := call{out: syncSHA + "\n"}
	tests := []struct {
		name       string
		by         map[string]call
		head       string
		want       Verdict
		wantErr    error
		wantReason string
	}{
		{"FV-6 covered file changed", map[string]call{"rev-parse": ok, gitDiff: {out: srcFile + "\nREADME.md\n"}}, headSHA,
			Verdict{Stale: true, Files: []string{srcFile}}, nil, "changed"},
		{"FV-6 only other files changed", map[string]call{"rev-parse": ok, gitDiff: {out: "README.md\n"}}, headSHA, Verdict{}, nil, ""},
		{"FV-6 nothing changed", map[string]call{"rev-parse": ok, gitDiff: {}}, headSHA, Verdict{}, nil, ""},
		{"FV-6 unknown sync commit is stale", map[string]call{"rev-parse": {err: exit(1)}}, headSHA,
			Verdict{Stale: true}, nil, "sync_commit"},
		{"FV-7 git missing is an error", map[string]call{"rev-parse": {err: errors.New("no git")}}, headSHA, Verdict{}, ErrGit, ""},
		{"FV-7 not a repo is an error", map[string]call{"rev-parse": {err: exit(128)}}, headSHA, Verdict{}, ErrGit, ""},
		{"FV-7 diff fails", map[string]call{"rev-parse": ok, gitDiff: {err: exit(128)}}, headSHA, Verdict{}, ErrGit, ""},
		{"FV-7 bad head ref", map[string]call{}, "--all", Verdict{}, ErrGit, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fr := &fakeRunner{by: tt.by}
			got, err := Staleness(context.Background(), fr, rec, tt.head)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("error = %v, want %v", err, tt.wantErr)
				}
				if got.Stale {
					t.Error("an error must not carry a Stale verdict")
				}
				return
			}
			if err != nil {
				t.Fatalf("Staleness: %v", err)
			}
			if !strings.Contains(got.Reason, tt.wantReason) {
				t.Errorf("reason %q lacks %q", got.Reason, tt.wantReason)
			}
			got.Reason = ""
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("verdict mismatch (-want +got):\n%s", diff)
			}
			for _, d := range fr.dirs {
				if d != "/repo" {
					t.Errorf("git ran in %q, want /repo", d)
				}
			}
		})
	}
}
