package sched

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/atomicfile"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const promptBase = "base"

const (
	testRemote   = "gpu1"
	testWorkdir  = "/srv/fanin"
	testFanin    = "/opt/fanin/bin/fanin"
	testTunnel   = 18080
	testRunIDRem = "d1-run-7"
)

type hostWrite struct {
	data []byte
	perm uint32
}

// fakeHost is one worker host: a runner that records its commands and file helpers that keep their writes.
type fakeHost struct {
	cmds     []runtime.Cmd
	writes   map[string]hostWrite
	runErr   error
	writeErr error
}

func (h *fakeHost) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	h.cmds = append(h.cmds, cmd)
	return runtime.Result{}, h.runErr
}

func (h *fakeHost) WriteFile(_ context.Context, path string, data []byte, perm uint32) error {
	if h.writeErr != nil {
		return h.writeErr
	}
	if h.writes == nil {
		h.writes = map[string]hostWrite{}
	}
	h.writes[path] = hostWrite{data: data, perm: perm}
	return nil
}

func (h *fakeHost) ReadFile(context.Context, string) ([]byte, bool, error) { return nil, false, nil }

func remoteFiles(t *testing.T, h *fakeHost) (Files, config.Project) {
	t.Helper()
	f := Files{Dir: t.TempDir(), DaemonURL: testDaemonURL, Remotes: map[string]RemoteHost{
		testRemote: {FS: h, FaninPath: testFanin, Workdir: testWorkdir, TunnelPort: testTunnel}}}
	return f, config.Project{Name: "p", Host: testRemote, Loop: config.LoopFanin}
}

func remoteRun() model.Run { return model.Run{ID: testRunIDRem, Token: testToken} }

// see SCENARIOS RH-11
func TestRH11RemoteRunFilesAreWrittenOverTheHostRunner(t *testing.T) {
	h := &fakeHost{}
	f, p := remoteFiles(t, h)
	paths, err := f.Prepare(t.Context(), p, remoteRun(), nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := testWorkdir + "/runs/" + testRunIDRem
	if paths.MCPConfig != dir+"/mcp.json" || paths.Settings != dir+"/settings.json" || paths.OpencodeConfig != "" {
		t.Errorf("RH-11: paths = %+v, want mcp.json and settings.json under %s and no opencode config", paths, dir)
	}
	for _, path := range []string{paths.MCPConfig, paths.Settings} {
		w, ok := h.writes[path]
		if !ok || w.perm != 0o600 {
			t.Errorf("RH-11: %s written = %v with perm %o, want written with 0600", path, ok, w.perm)
		}
	}
	if len(h.writes) != 2 {
		t.Errorf("RH-11: %d files written on the host, want mcp.json and settings.json only", len(h.writes))
	}
	if len(h.cmds) != 1 || !slices.Contains(h.cmds[0].Argv, dir) {
		t.Errorf("RH-11: host commands = %v, want one that creates %s", h.cmds, dir)
	}
}

// see SCENARIOS RH-11
func TestRH11RemoteRunKeepsALocalCopyForLiveAndClosed(t *testing.T) {
	h := &fakeHost{}
	f, p := remoteFiles(t, h)
	if _, err := f.Prepare(t.Context(), p, remoteRun(), nil); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(f.RunDir(testRunIDRem), MCPConfigName)
	info, err := os.Stat(local)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("RH-11: local copy %s = %v, %v; want a 0600 file", local, info, err)
	}
	live, err := f.Live()
	if err != nil || !slices.Equal(live, []model.RunID{testRunIDRem}) {
		t.Errorf("RH-11: Live = %v, %v; want the remote run", live, err)
	}
	if err := f.Closed(testRunIDRem); err != nil {
		t.Fatal(err)
	}
	if live, err := f.Live(); err != nil || len(live) != 0 {
		t.Errorf("RH-11: Live after Closed = %v, %v, want none", live, err)
	}
}

// see SCENARIOS RH-12
func TestRH12RemoteMCPConfigNamesFaninPathAndTunnelURL(t *testing.T) {
	h := &fakeHost{}
	f, p := remoteFiles(t, h)
	paths, err := f.Prepare(t.Context(), p, remoteRun(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var mcp faninmcp.MCPConfig
	if err := json.Unmarshal(h.writes[paths.MCPConfig].data, &mcp); err != nil {
		t.Fatal(err)
	}
	s := mcp.Servers[MCPServerName]
	if s.Command != testFanin || s.Env[faninmcp.EnvURL] != "http://127.0.0.1:18080" ||
		s.Env[faninmcp.EnvRunToken] != testToken {
		t.Errorf("RH-12: server = %+v, want command %s, FANIN_URL the tunnel and the run token", s, testFanin)
	}
	var st claudeSettings
	if err := json.Unmarshal(h.writes[paths.Settings].data, &st); err != nil {
		t.Fatal(err)
	}
	cmds := []string{st.StatusLine.Command}
	for _, groups := range st.Hooks {
		for _, g := range groups {
			for _, c := range g.Hooks {
				cmds = append(cmds, c.Command)
			}
		}
	}
	for _, c := range cmds {
		if !strings.HasPrefix(c, sshexec.Quote(testFanin)+" ") || !strings.Contains(c, sshexec.Quote(paths.MCPConfig)) {
			t.Errorf("RH-12: command %q, want the host's fanin_path and the remote mcp.json", c)
		}
		if strings.Contains(c, testToken) {
			t.Errorf("RH-12: command %q carries the run token", c)
		}
	}
	if len(cmds) < 2 {
		t.Errorf("RH-12: %d commands checked, want the status line and the hooks", len(cmds))
	}
}

// see SCENARIOS RH-21
func TestRH21RemoteSettingsDenyPushAndGhLocalUnchanged(t *testing.T) {
	remoteDeny := []string{"Bash(git push *)", "Bash(gh *)", "Bash(git remote *)"}
	h := &fakeHost{}
	f, p := remoteFiles(t, h)
	paths, err := f.Prepare(t.Context(), p, remoteRun(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var st claudeSettings
	if err := json.Unmarshal(h.writes[paths.Settings].data, &st); err != nil {
		t.Fatal(err)
	}
	if want := append(slices.Clone(deniedClaude), remoteDeny...); !cmp.Equal(st.Permissions.Deny, want) {
		t.Errorf("RH-21: remote deny = %v, want the usual list plus %v", st.Permissions.Deny, remoteDeny)
	}
	local, err := Files{Dir: t.TempDir(), DaemonURL: testDaemonURL}.Prepare(t.Context(), config.Project{}, remoteRun(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var ls claudeSettings
	readJSONFile(t, local.Settings, &ls)
	if !cmp.Equal(ls.Permissions.Deny, deniedClaude) {
		t.Errorf("RH-21: local deny = %v, want the usual list unchanged", ls.Permissions.Deny)
	}
}

var errUnreachable = errors.New("fake: " + sshexec.ErrHostUnreachable.Error())

// see SCENARIOS RH-11
func TestRH11UnreachableHostFailsPrepareAndLeavesNoLocalRun(t *testing.T) {
	cases := []struct {
		name string
		host *fakeHost
	}{
		{"mkdir_fails", &fakeHost{runErr: errUnreachable}},
		{"write_fails", &fakeHost{writeErr: errUnreachable}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, p := remoteFiles(t, tc.host)
			_, err := f.Prepare(t.Context(), p, remoteRun(), nil)
			if !errors.Is(err, errUnreachable) {
				t.Fatalf("RH-11: Prepare = %v, want the host error", err)
			}
			if live, err := f.Live(); err != nil || len(live) != 0 {
				t.Errorf("RH-11: Live = %v, %v after a failed remote Prepare, want none", live, err)
			}
		})
	}
}

// see SCENARIOS RP-12
func TestRP12RunFilesGoThroughTheGivenWriter(t *testing.T) {
	var wrote []string
	write := func(path string, data []byte, perm os.FileMode) error {
		wrote = append(wrote, filepath.Base(path))
		return atomicfile.WriteUnsynced(path, data, perm)
	}
	f := Files{Dir: t.TempDir(), DaemonURL: testDaemonURL, Write: write}
	run := remoteRun()
	if _, err := f.Prepare(t.Context(), config.Project{}, run, nil); err != nil {
		t.Fatal(err)
	}
	if err := f.Closed(run.ID); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{MCPConfigName, SettingsName, OpencodeConfigName, ClosedName}, wrote); diff != "" {
		t.Errorf("RP-12: files of a local run through Write (-want +got):\n%s", diff)
	}
	wrote = nil
	remote, p := remoteFiles(t, &fakeHost{})
	remote.Write = write
	if _, err := remote.Prepare(t.Context(), p, run, nil); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{MCPConfigName}, wrote); diff != "" {
		t.Errorf("RP-12: local copy of a remote run through Write (-want +got):\n%s", diff)
	}
}

// see SCENARIOS RH-11
func TestRH11UnknownRemoteHostFailsClosed(t *testing.T) {
	f := Files{Dir: t.TempDir(), DaemonURL: testDaemonURL}
	_, err := f.Prepare(t.Context(), config.Project{Name: "p", Host: "nowhere"}, remoteRun(), nil)
	if !errors.Is(err, ErrNoRemoteHost) {
		t.Errorf("RH-11: Prepare = %v, want ErrNoRemoteHost", err)
	}
}

// see SCENARIOS RH-11
func TestRH11SkillDirIsCopiedToTheHostAsTar(t *testing.T) {
	local := t.TempDir()
	skill := filepath.Join(local, ".claude", "skills", "x")
	if err := os.MkdirAll(skill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := &fakeHost{}
	f, p := remoteFiles(t, h)
	got, err := f.CopySkills(t.Context(), p, local, "/srv/wt/a")
	if err != nil {
		t.Fatal(err)
	}
	if got != "/srv/wt/a-skills" {
		t.Errorf("RH-11: remote skill dir = %q, want /srv/wt/a-skills", got)
	}
	if len(h.cmds) != 1 || !slices.Contains(h.cmds[0].Argv, got) {
		t.Fatalf("RH-11: host commands = %v, want one extracting into %s", h.cmds, got)
	}
	files := map[string]string{}
	tr := tar.NewReader(bytes.NewReader(h.cmds[0].Stdin))
	for {
		hd, err := tr.Next()
		if err != nil {
			break
		}
		if hd.Typeflag == tar.TypeReg {
			b, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			files[hd.Name] = string(b)
		}
	}
	if diff := cmp.Diff(map[string]string{".claude/skills/x/SKILL.md": "hello"}, files); diff != "" {
		t.Errorf("RH-11: tar (-want +got):\n%s", diff)
	}
}

func TestRH11SkillCopyFailures(t *testing.T) {
	f, p := remoteFiles(t, &fakeHost{runErr: errUnreachable})
	if _, err := f.CopySkills(t.Context(), p, t.TempDir(), "/srv/wt/a"); !errors.Is(err, errUnreachable) {
		t.Errorf("RH-11: CopySkills on a failing host = %v, want its error", err)
	}
	f, p = remoteFiles(t, &fakeHost{})
	if _, err := f.CopySkills(t.Context(), p, filepath.Join(t.TempDir(), "missing"), "/srv/wt/a"); err == nil {
		t.Error("RH-11: CopySkills of a missing local dir = nil, want an error")
	}
	if _, err := f.CopySkills(t.Context(), config.Project{Host: "nowhere"}, t.TempDir(), "/srv/wt/a"); !errors.Is(err, ErrNoRemoteHost) {
		t.Errorf("RH-11: CopySkills on an unknown host = %v, want ErrNoRemoteHost", err)
	}
}

// see SCENARIOS RH-21
func TestRH21RemotePromptPointsAtFaninPush(t *testing.T) {
	if !strings.Contains(RemotePromptNote, PushToolName) || PushToolName != "fanin_push" {
		t.Errorf("RH-21: note %q does not name %q", RemotePromptNote, PushToolName)
	}
	if got := withRemoteNote(config.Project{Host: testRemote}, promptBase); got != "base\n\n"+RemotePromptNote {
		t.Errorf("RH-21: remote prompt = %q, want the note appended", got)
	}
	for _, host := range []string{"", config.HostLocal} {
		if got := withRemoteNote(config.Project{Host: host}, promptBase); got != promptBase {
			t.Errorf("RH-21: local prompt (host %q) = %q, want it unchanged", host, got)
		}
	}
}
