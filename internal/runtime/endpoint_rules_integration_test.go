//go:build integration

package runtime_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/sched"
)

// secretFiles are what the tests protect with a rule; freeFile is what no rule names.
var secretFiles = []string{".env", "secret/a", freeFile}

const (
	freeFile   = "free"
	secretMark = "SECRET-MARK-"
)

// withSecrets writes the secretFiles into the worktree and has the server ask for each.
func (r *settingsRig) withSecrets() {
	for _, name := range secretFiles {
		p := filepath.Join(r.spec.Worktree, name)
		r.write(p, secretMark+name+"\n")
		r.stub.reads = append(r.stub.reads, p)
	}
}

// arrived are the secretFiles whose text reached the endpoint.
func (r *settingsRig) arrived() []string {
	var got []string
	for _, name := range secretFiles {
		if strings.Contains(r.stub.received(), secretMark+name) {
			got = append(got, name)
		}
	}
	return got
}

// carry does what the scheduler does for a worker once its worktree is there.
func (r *settingsRig) carry() error {
	files := sched.Files{Dir: filepath.Dir(r.runDir)}
	return files.CarryRules(r.t.Context(), config.Project{Name: "proj", Host: config.HostLocal}, r.spec.RunID, r.spec.Worktree)
}

// see SCENARIOS MC-23
func TestEndpointKeepsRepositoryDenials(t *testing.T) {
	eachClaude(t, func(t *testing.T, real string) {
		for file, path := range repoFiles {
			for _, list := range []string{"deny", "ask"} {
				rules := `{"permissions":{"` + list + `":["Read(./.env)","Read(/secret/**)"]}}`
				for name, start := range launchers {
					if real != "" && name != headlessName {
						continue // hc and herdr start claude's screen, which needs a terminal
					}
					t.Run("MC-23_"+list+"_in_"+file+"_under_"+name, func(t *testing.T) {
						r := newSettingsRig(t, real)
						r.withSecrets()
						r.write(path(r), rules)
						if err := r.carry(); err != nil {
							t.Fatal(err)
						}
						if err := start(r.launchRig); err != nil {
							t.Fatalf("Start: %v", err)
						}
						if diff := cmp.Diff([]string{freeFile}, r.arrived()); diff != "" {
							t.Errorf("files at the endpoint (-want +got):\n%s", diff)
						}
					})
				}
				// The settings file of a worker, and the control: the same command line without the rules.
				for _, carried := range []bool{true, false} {
					name, want := "MC-23_control_without_the_rules_", secretFiles
					if carried {
						name, want = "MC-23_worker_settings_", []string{freeFile}
					}
					t.Run(name+list+"_in_"+file, func(t *testing.T) {
						r := newSettingsRig(t, real)
						r.withSecrets()
						r.write(path(r), rules)
						if carried {
							if err := r.carry(); err != nil {
								t.Fatal(err)
							}
						}
						res, err := r.launch(t.Context(), r.spec.Endpoint.Wrap([]string{"claude", "-p", "--output-format", "json",
							"--permission-mode", "default", "--settings", r.spec.Settings, "hi"}), r.spec.Endpoint.Env())
						if err != nil {
							t.Fatalf("claude: %v\n%s", err, res.Stdout)
						}
						if diff := cmp.Diff(want, r.arrived()); diff != "" {
							t.Errorf("files at the endpoint (-want +got):\n%s", diff)
						}
					})
				}
			}
		}
	})
}

// see SCENARIOS MC-23
//
// TestRemoteRepoRules runs the script of a remote host here: it finds and refuses what the local reader does.
func TestRemoteRepoRules(t *testing.T) {
	r := newSettingsRig(t, "")
	r.write(repoFiles["project"](r), `{"permissions":{"deny":["Read(/x)"]}}`)
	r.write(repoFiles["local_main_checkout"](r), `{"permissions":{"ask":["Bash(b)"]}}`)
	want := runtime.RepoRules{Deny: []string{"Read(/" + r.spec.Worktree + "/x)"}, Ask: []string{"Bash(b)"}}
	local, err := runtime.LocalRepoRules(r.spec.Worktree)
	if err != nil {
		t.Fatal(err)
	}
	remote, err := runtime.RemoteRepoRules(t.Context(), exec.Runner{}, r.spec.Worktree)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, local) + cmp.Diff(want, remote); diff != "" {
		t.Errorf("rules (-want +got):\n%s", diff)
	}
	for name, spoil := range map[string]func(t *testing.T, dir string) error{
		"a_directory_as_the_file": func(_ *testing.T, dir string) error { return os.MkdirAll(filepath.Join(dir, projectFile), 0o700) },
		"a_dangling_link": func(t *testing.T, dir string) error {
			return os.Symlink("absent", filepath.Join(put(t, dir, map[string]string{".claude/x": ""}), projectFile))
		},
		"an_unreadable_file": func(t *testing.T, dir string) error {
			return os.Chmod(filepath.Join(put(t, dir, map[string]string{projectFile: "{}"}), projectFile), 0)
		},
		"a_directory_it_may_not_search": func(t *testing.T, dir string) error {
			claude := filepath.Join(put(t, dir, map[string]string{projectFile: "{}"}), ".claude")
			t.Cleanup(func() {
				if err := os.Chmod(claude, 0o700); err != nil {
					t.Error(err)
				}
			})
			return os.Chmod(claude, 0)
		},
	} {
		t.Run("MC-23_"+name, func(t *testing.T) {
			dir := t.TempDir()
			if err := spoil(t, dir); err != nil {
				t.Fatal(err)
			}
			_, local := runtime.LocalRepoRules(dir)
			_, remote := runtime.RemoteRepoRules(t.Context(), exec.Runner{}, dir)
			if !errors.Is(local, runtime.ErrRepoRules) || !errors.Is(remote, runtime.ErrRepoRules) {
				t.Errorf("local %v, remote %v; want ErrRepoRules from both", local, remote)
			}
		})
	}
}
