//go:build integration

package runtime_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
	"github.com/polandy/fanin/internal/runtime/hc"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/runtime/herdr"
	"github.com/polandy/fanin/internal/sched"
)

const (
	dumpLimit = time.Minute
	// ownerKey stands for the owner's own credentials in the inherited environment.
	ownerKey = "sk-owner-9876543210"
)

// ownerVars are inherited and must not reach claude; the invented names stand for what a later claude may read.
var ownerVars = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_CUSTOM_HEADERS", "ANTHROPIC_UNIX_SOCKET", "ANTHROPIC_MODEL",
	"ANTHROPIC_INVENTED", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR",
	"CLAUDE_CODE_API_KEY_FILE_DESCRIPTOR", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_MANTLE",
	"CLAUDE_CODE_USE_ANTHROPIC_AWS", "CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD", "CLAUDE_CODE_USE_INVENTED",
	"CLAUDE_CODE_EXTRA_BODY", "CLAUDE_CODE_EXTRA_METADATA", "CLAUDE_CODE_EXTRA_INVENTED",
}

// launchRig has a fake claude that dumps its environment, a prepared run directory and every argv and log line fanind made.
type launchRig struct {
	t      *testing.T
	runDir string
	dump   string
	path   string
	spec   runtime.RunSpec
	argv   [][]string
	log    bytes.Buffer
	pane   []string
}

func newLaunchRig(t *testing.T, keyFile string) *launchRig {
	t.Helper()
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	r := &launchRig{t: t, dump: filepath.Join(root, "env"), path: bin + ":" + os.Getenv("PATH")}
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	fake := "#!/bin/sh\nenv >'" + r.dump + "'\nprintf '%s\\n' \"$@\" >'" + r.dump + ".argv'\n" +
		`echo '{"result":"ok","usage":{"input_tokens":1}}'` + "\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(fake), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", r.path)
	files := sched.Files{Dir: filepath.Join(root, "runs"), DaemonURL: "http://127.0.0.1:1"}
	run := model.Run{ID: "a1-run-1", TaskID: "a1", Token: "t"}
	paths, err := files.Prepare(t.Context(), config.Project{Name: "proj", Host: config.HostLocal}, run, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.runDir = files.RunDir(run.ID)
	r.spec = runtime.RunSpec{TaskID: "a1", RunID: run.ID, Project: "proj", Worktree: root, Agent: "proj-1", Prompt: "do it",
		Model: "coder", MCPConfig: paths.MCPConfig, Settings: paths.Settings, Endpoint: endpointWith(keyFile)}
	return r
}

func (r *launchRig) logger() *slog.Logger { return slog.New(slog.NewTextHandler(&r.log, nil)) }

// launch runs a command line for real, with env on top of what fanind and an owner's shell would pass on.
func (r *launchRig) launch(ctx context.Context, argv, env []string) (runtime.Result, error) {
	return r.launchWith(ctx, argv, env, nil)
}

func (r *launchRig) launchWith(ctx context.Context, argv, env []string, stdin []byte) (runtime.Result, error) {
	var owner []string
	for _, name := range ownerVars {
		owner = append(owner, name+"="+ownerKey+"\n second line")
	}
	return exec.Runner{}.Run(ctx, runtime.Cmd{Argv: argv, Dir: r.spec.Worktree, Env: append(owner, env...),
		Stdin: stdin, Timeout: dumpLimit})
}

// Run answers hc and herdr calls and starts the fake claude the way each of them does.
func (r *launchRig) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	r.argv = append(r.argv, cmd.Argv)
	out := func(s string) (runtime.Result, error) { return runtime.Result{Stdout: []byte(s)}, nil }
	args := cmd.Argv[1:]
	after := func() []string { return args[slices.Index(args, "--")+1:] }
	switch strings.Join(args[:min(2, len(args))], " ") {
	case "run --bg":
		if _, err := r.launch(ctx, after(), nil); err != nil {
			return runtime.Result{}, err
		}
		return out(`{"address":"t7","state":"live"}`)
	case "workspace list":
		return out(`{"result":{"workspaces":[{"label":"proj","workspace_id":"w1"}]}}`)
	case "tab create":
		return out(`{"result":{"tab":{"tab_id":"w1:t5"},"root_pane":{"pane_id":"w1:p9"}}}`)
	case "pane run":
		r.pane = append(r.pane, args[3])
		return out("")
	case "agent start":
		env := paneEnv(r.pane, r.path)
		_, err := r.launch(ctx, append([]string{"env"}, append(env, append([]string{"claude"}, after()...)...)...), nil)
		return runtime.Result{}, err
	case "agent get":
		return out(`{"result":{"agent":{"agent_status":"working","pane_id":"w1:p9"}}}`)
	case "pane read":
		return out("──────\n❯ \n──────\n")
	}
	return out("")
}

// Stream says the hc terminal works.
func (r *launchRig) Stream(context.Context, runtime.Cmd) (<-chan string, error) {
	ch := make(chan string, 1)
	ch <- `{"channel":null,"seq":1,"terminals":[{"address":"t7","state":"live","exit_code":null,"reported":true,` +
		`"status":{"app":"claude-code","state":"working"},"labels":{},"turn":1}]}`
	return ch, nil
}

// paneEnv is what the pane's fish shell exports after lines.
func paneEnv(lines []string, path string) []string {
	var env []string
	for _, line := range lines {
		for cmd := range strings.SplitSeq(line, "; ") {
			name, value, _ := strings.Cut(strings.TrimPrefix(cmd, "set -gx "), " ")
			if name == "PATH" {
				path = strings.Trim(strings.TrimSuffix(value, " $PATH"), "'") + ":" + path
				continue
			}
			env = append(env, name+"="+strings.Trim(value, "'"))
		}
	}
	return append(env, "PATH="+path)
}

// launchers start the rig's run in each runtime.
var launchers = map[string]func(r *launchRig) error{
	"hc": func(r *launchRig) error {
		cfg := hc.DefaultConfig()
		cfg.StartTries = 1
		_, err := hc.New(r, r, clock.NewManual(time.Unix(0, 0)), r.logger(), cfg).Start(r.t.Context(), r.spec)
		return err
	},
	"herdr": func(r *launchRig) error {
		cfg := herdr.DefaultConfig()
		cfg.ShellPause, cfg.WorkCheckInterval, cfg.StartTries = 0, 0, 1
		cfg.ShimDir = filepath.Join(filepath.Dir(r.dump), "state dir", "claude-bin")
		_, err := herdr.New(r, clock.NewManual(time.Unix(0, 0)), r.logger(), cfg).Start(r.t.Context(), r.spec)
		return err
	},
	"headless": func(r *launchRig) error {
		_, err := headless.New(headlessRunner{r}).Run(r.t.Context(), headless.Spec{Model: r.spec.Model, Prompt: r.spec.Prompt,
			Dir: r.spec.Worktree, Timeout: dumpLimit, Endpoint: r.spec.Endpoint})
		return err
	},
}

// headlessRunner records and starts a headless command.
type headlessRunner struct{ r *launchRig }

func (h headlessRunner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	h.r.argv = append(h.r.argv, cmd.Argv)
	return h.r.launchWith(ctx, cmd.Argv, cmd.Env, cmd.Stdin)
}

// mustNotLeak fails when the key is in the run directory, an argv or the log.
func (r *launchRig) mustNotLeak() {
	r.t.Helper()
	files := 0
	err := filepath.WalkDir(r.runDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files++
		data, err := os.ReadFile(p)
		if bytes.Contains(data, []byte(endpointKey)) {
			r.t.Errorf("%s holds the key", p)
		}
		return err
	})
	if err != nil || files == 0 {
		r.t.Errorf("read %d files of the run directory: %v", files, err)
	}
	for _, a := range r.argv {
		if strings.Contains(strings.Join(a, " "), endpointKey) {
			r.t.Errorf("argv holds the key: %q", a)
		}
	}
	if strings.Contains(r.log.String(), endpointKey) {
		r.t.Errorf("the log holds the key:\n%s", r.log.String())
	}
}

// see SCENARIOS MC-18
func TestEndpointReachesClaude(t *testing.T) {
	for name, start := range launchers {
		for _, tc := range []struct{ what, keyText, token string }{
			{"with_a_key", endpointKey + "\n", endpointKey},
			{"without_a_newline", endpointKey, endpointKey},
			{"with_crlf", endpointKey + "\r\n", endpointKey},
			{"without_a_key", "", runtime.NoEndpointKey},
		} {
			t.Run("MC-18_"+name+"_"+tc.what, func(t *testing.T) {
				keyFile := ""
				if tc.keyText != "" {
					keyFile = writeKey(t, tc.keyText)
				}
				r := newLaunchRig(t, keyFile)
				if err := start(r); err != nil {
					t.Fatalf("Start: %v", err)
				}
				data, err := os.ReadFile(r.dump)
				if err != nil {
					t.Fatal(err)
				}
				env := strings.Split(strings.TrimSpace(string(data)), "\n")
				want := slices.DeleteFunc(append(r.spec.Endpoint.Env(), "ANTHROPIC_AUTH_TOKEN="+tc.token), func(kv string) bool {
					return strings.HasPrefix(kv, runtime.EnvEndpointKeyFile+"=")
				})
				for _, kv := range want {
					if !slices.Contains(env, kv) {
						t.Errorf("claude's environment lacks %s", strings.SplitN(kv, "=", 2)[0])
					}
				}
				if strings.Contains(string(data), ownerKey) {
					t.Error("claude's environment holds the owner's own credentials or provider")
				}
				args, err := os.ReadFile(r.dump + ".argv")
				if err != nil || !strings.Contains(string(args), "--model\n"+endpointModel+"\n") {
					t.Errorf("claude's argv = %q (%v), want the endpoint's model", args, err)
				}
				mode := string(model.PermissionDontAsk)
				if name == "headless" {
					mode = runtime.PermissionDefault
				}
				if !strings.Contains(string(args), "--permission-mode\n"+mode+"\n") {
					t.Errorf("claude's argv = %q, want permission mode %s", args, mode)
				}
				if !strings.HasPrefix(string(args), "--setting-sources\nuser\n") {
					t.Errorf("claude's argv = %q, want only the user settings", args)
				}
				r.mustNotLeak()
			})
		}
	}
}

// see SCENARIOS MC-24
func TestEndpointWrapperNeedsTheEnvironmentList(t *testing.T) {
	r := newLaunchRig(t, "")
	empty := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(empty, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	env := append(r.spec.Endpoint.Env(), "PATH="+filepath.Dir(empty)+":"+r.path)
	_, err := r.launch(t.Context(), r.spec.Endpoint.Wrap([]string{"claude"}), env)
	var exit *runtime.ExitError
	if !errors.As(err, &exit) || !strings.Contains(exit.StderrTail, "cannot list the environment") {
		t.Errorf("wrapper = %v, want a refusal without the list of variables", err)
	}
	if _, err := os.Stat(r.dump); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("claude started: %v", err)
	}
}

// see SCENARIOS MC-24
//
// TestEndpointWrapperFailsClosed runs the wrapper alone, as on a remote host, where no check runs before it.
func TestEndpointWrapperFailsClosed(t *testing.T) {
	unreadable := writeKey(t, endpointKey)
	if err := os.Chmod(unreadable, 0); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, file, want string }{
		{"missing", filepath.Join(t.TempDir(), "absent"), "missing or unreadable"},
		{"unreadable", unreadable, "missing or unreadable"},
		{"empty", writeKey(t, ""), keyEmpty},
		{"blank", writeKey(t, " \r\n"), keyEmpty},
		{"carriage_returns", writeKey(t, "\r\r\n"), keyEmpty},
		{"form_feed", writeKey(t, "\f\n"), keyEmpty},
		{"no_break_space", writeKey(t, "\u00a0\n"), keyEmpty},
		{"zero_width_space", writeKey(t, "\u200b\n"), keyEmpty},
	} {
		t.Run("MC-24_"+tc.name, func(t *testing.T) {
			r := newLaunchRig(t, tc.file)
			_, err := r.launch(t.Context(), r.spec.Endpoint.Wrap([]string{"claude"}), r.spec.Endpoint.Env())
			var exit *runtime.ExitError
			if !errors.As(err, &exit) || !strings.Contains(exit.StderrTail, tc.want) || !strings.Contains(exit.StderrTail, tc.file) {
				t.Errorf("wrapper = %v, want a failure naming %s and %q", err, tc.file, tc.want)
			}
			if _, err := os.Stat(r.dump); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("claude started: %v", err)
			}
		})
	}
}
