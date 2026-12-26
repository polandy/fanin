package sshexec_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	hostName  = "worker1"
	hostAddr  = "worker.example"
	progGit   = "git"
	progEcho  = "echo"
	argStatus = "status"
)

func sshArgv(line string) []string {
	return []string{"ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=15", hostAddr, "--", line}
}

func newRunner(t *testing.T) (*sshexec.Runner, *testutil.RecordingRunner) {
	t.Helper()
	fake := testutil.NewRecordingRunner(t)
	t.Cleanup(fake.Done)
	return sshexec.New(fake, sshexec.Config{Name: hostName, Address: hostAddr}), fake
}

// see SCENARIOS RH-1
func TestRH1QuotesEveryArgument(t *testing.T) {
	tests := []struct {
		name string
		argv []string
		want string
	}{
		{"plain", []string{progGit, argStatus}, `'git' 'status'`},
		{"space", []string{"ls", "a b"}, `'ls' 'a b'`},
		{"quote", []string{progEcho, "it's"}, `'echo' 'it'\''s'`},
		{"dollar and backtick", []string{progEcho, "$HOME `id` $(id)"}, `'echo' '$HOME ` + "`id`" + ` $(id)'`},
		{"newline and glob", []string{progEcho, "a\nb*"}, "'echo' 'a\nb*'"},
		{"empty", []string{progEcho, ""}, `'echo' ''`},
		{"backslash", []string{progEcho, `a\b`}, `'echo' 'a'\\'b'`},
		{"two backslashes", []string{progEcho, `a\\b`}, `'echo' 'a'\\''\\'b'`},
		{"backslash and quote", []string{progEcho, `x\'; id; echo '`}, `'echo' 'x'\\''\''; id; echo '\'''`},
		{"all of it", []string{"sh", "-c", `echo "a b" 'c' $d`}, `'sh' '-c' 'echo "a b" '\''c'\'' $d'`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, fake := newRunner(t)
			fake.Expect(sshArgv(tc.want), testutil.Reply{Stdout: "ok"})
			res, err := r.Run(t.Context(), runtime.Cmd{Argv: tc.argv, Timeout: time.Minute})
			if err != nil || string(res.Stdout) != "ok" {
				t.Fatalf("Run = %q, %v", res.Stdout, err)
			}
		})
	}
}

func TestRH1ConnectTimeoutFromConfig(t *testing.T) {
	fake := testutil.NewRecordingRunner(t)
	defer fake.Done()
	r := sshexec.New(fake, sshexec.Config{Name: hostName, Address: hostAddr, ConnectTimeout: 7 * time.Second})
	fake.Expect([]string{"ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=7", hostAddr, "--", `'true'`}, testutil.Reply{})
	if _, err := r.Run(t.Context(), runtime.Cmd{Argv: []string{"true"}, Timeout: time.Minute}); err != nil {
		t.Fatal(err)
	}
}

// see SCENARIOS RH-2
func TestRH2ExitCodes(t *testing.T) {
	tests := []struct {
		name        string
		code        int
		unreachable bool
		missing     bool
	}{
		{"255 is unreachable", 255, true, false},
		{"1 passes through", 1, false, false},
		{"254 passes through", 254, false, false},
		{"127 is a missing program", 127, false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, fake := newRunner(t)
			fake.Expect(sshArgv(`'x'`), testutil.Reply{ExitCode: tc.code, Stderr: "boom"})
			_, err := r.Run(t.Context(), runtime.Cmd{Argv: []string{"x"}, Timeout: time.Minute})
			if got := errors.Is(err, sshexec.ErrHostUnreachable); got != tc.unreachable {
				t.Errorf("Is ErrHostUnreachable = %v, want %v (%v)", got, tc.unreachable, err)
			}
			if got := errors.Is(err, runtime.ErrProgramMissing); got != tc.missing {
				t.Errorf("Is ErrProgramMissing = %v, want %v (%v)", got, tc.missing, err)
			}
			var exit *runtime.ExitError
			if !errors.As(err, &exit) || exit.Code != tc.code {
				t.Fatalf("err = %v, want an *ExitError with code %d", err, tc.code)
			}
			if tc.unreachable {
				for _, w := range []string{hostName, hostAddr, "ssh access"} {
					if !strings.Contains(err.Error(), w) {
						t.Errorf("error %q does not name %q", err, w)
					}
				}
			}
		})
	}
}

func TestRH2OtherErrorsPassThrough(t *testing.T) {
	r, fake := newRunner(t)
	fake.Expect(sshArgv(`'x'`), testutil.Reply{Err: runtime.ErrTimeout})
	_, err := r.Run(t.Context(), runtime.Cmd{Argv: []string{"x"}, Timeout: time.Minute})
	if !errors.Is(err, runtime.ErrTimeout) || errors.Is(err, sshexec.ErrHostUnreachable) {
		t.Fatalf("err = %v, want the timeout unchanged", err)
	}
	if _, err := r.Run(t.Context(), runtime.Cmd{}); !errors.Is(err, runtime.ErrEmptyArgv) {
		t.Fatalf("empty argv err = %v", err)
	}
}

// see SCENARIOS RH-4
func TestRH4DirEnvStdin(t *testing.T) {
	r, fake := newRunner(t)
	fake.Expect(sshArgv(`cd '/w t/it' && 'env' 'A=b c' 'git' 'log'`), testutil.Reply{})
	_, err := r.Run(t.Context(), runtime.Cmd{Argv: []string{progGit, "log"}, Dir: "/w t/it", Env: []string{"A=b c"},
		Stdin: []byte("in"), Timeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(fake.Calls()[0].Stdin); got != "in" {
		t.Errorf("stdin = %q, want in", got)
	}
}

func TestRH1TimeoutPolicy(t *testing.T) {
	tests := []struct {
		name string
		cmd  runtime.Cmd
		want time.Duration
	}{
		{"git local", runtime.Cmd{Argv: []string{progGit, argStatus}}, runtime.GitTimeout},
		{"git net", runtime.Cmd{Argv: []string{progGit, "fetch", "origin"}}, runtime.GitNetTimeout},
		{"other tool", runtime.Cmd{Argv: []string{"hc", "x"}}, runtime.ToolTimeout},
		{"caller's own", runtime.Cmd{Argv: []string{progGit, argStatus}, Timeout: 3 * time.Second}, 3 * time.Second},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, fake := newRunner(t)
			quoted := make([]string, len(tc.cmd.Argv))
			for i, a := range tc.cmd.Argv {
				quoted[i] = sshexec.Quote(a)
			}
			fake.Expect(sshArgv(strings.Join(quoted, " ")), testutil.Reply{})
			if _, err := r.Run(t.Context(), tc.cmd); err != nil {
				t.Fatal(err)
			}
			if got := fake.Calls()[0].Timeout; got != tc.want {
				t.Errorf("timeout = %s, want %s", got, tc.want)
			}
		})
	}
}

// captureRunner records calls and answers each with out and err.
type captureRunner struct {
	calls []runtime.Cmd
	out   string
	err   error
}

func (c *captureRunner) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	c.calls = append(c.calls, cmd)
	return runtime.Result{Stdout: []byte(c.out)}, c.err
}

// see SCENARIOS RH-11
func TestRH11WriteFileWritesTmpThenMoves(t *testing.T) {
	rec := &captureRunner{}
	r := sshexec.New(rec, sshexec.Config{Name: hostName, Address: hostAddr})
	if err := r.WriteFile(t.Context(), "/w/it's/mcp.json", []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if len(rec.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(rec.calls))
	}
	c := rec.calls[0]
	line := c.Argv[len(c.Argv)-1]
	if !strings.HasSuffix(line, `' 'sh' '/w/it'\''s/mcp.json' '0600'`) {
		t.Errorf("target and mode must be positional arguments, got %s", line)
	}
	fill, move := strings.Index(line, `cat > "$tmp"`), strings.Index(line, `mv -f "$tmp" "$1"`)
	if fill < 0 || move < fill || strings.Contains(line, `> "$1"`) {
		t.Errorf("script must fill a tmp file, then mv it over the target: %s", line)
	}
	for _, want := range []string{"'sh' '-c' 'umask 077;", `chmod "$2" "$tmp"`} {
		if !strings.Contains(line, want) {
			t.Errorf("line %s lacks %s", line, want)
		}
	}
	if string(c.Stdin) != "{}" {
		t.Errorf("stdin = %q", c.Stdin)
	}
}

func TestRH11WriteFileFailureNamesHostAndPath(t *testing.T) {
	rec := &captureRunner{err: &runtime.ExitError{Code: 255, StderrTail: "refused"}}
	r := sshexec.New(rec, sshexec.Config{Name: hostName, Address: hostAddr})
	err := r.WriteFile(t.Context(), "/p", nil, 0o644)
	if !errors.Is(err, sshexec.ErrHostUnreachable) || !strings.Contains(err.Error(), "/p") {
		t.Fatalf("err = %v", err)
	}
}

func TestRH11ReadFile(t *testing.T) {
	tests := []struct {
		name     string
		out      string
		err      error
		wantData string
		wantOK   bool
		wantErr  bool
	}{
		{"present", "hello", nil, "hello", true, false},
		{"missing", "", &runtime.ExitError{Code: 66}, "", false, false},
		{"other exit", "", &runtime.ExitError{Code: 1}, "", false, true},
		{"unreachable", "", &runtime.ExitError{Code: 255}, "", false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := &captureRunner{err: tc.err, out: tc.out}
			r := sshexec.New(rec, sshexec.Config{Name: hostName, Address: hostAddr})
			data, ok, err := r.ReadFile(t.Context(), "/w/x y")
			if (err != nil) != tc.wantErr || ok != tc.wantOK || string(data) != tc.wantData {
				t.Fatalf("ReadFile = %q, %v, %v", data, ok, err)
			}
			if got := rec.calls[0].Argv[len(rec.calls[0].Argv)-1]; !strings.HasSuffix(got, `'sh' '/w/x y'`) {
				t.Errorf("remote line = %s", got)
			}
		})
	}
}

// see SCENARIOS RH-3
func TestRH3ControlMaster(t *testing.T) {
	sock := sshexec.ControlPath(t.TempDir(), hostName)
	if want := filepath.Join(filepath.Dir(filepath.Dir(sock)), "ssh", hostName+".sock"); sock != want {
		t.Errorf("ControlPath = %s, want %s", sock, want)
	}
	for _, tc := range []struct {
		name string
		path string
		want []string
	}{
		{"on", sock, []string{"-o", "ControlMaster=auto", "-o", "ControlPath=" + sock, "-o", "ControlPersist=10m"}},
		{"off", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &captureRunner{}
			r := sshexec.New(rec, sshexec.Config{Name: hostName, Address: hostAddr, ControlPath: tc.path})
			if _, err := r.Run(t.Context(), runtime.Cmd{Argv: []string{"true"}, Timeout: time.Minute}); err != nil {
				t.Fatal(err)
			}
			want := append([]string{"ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=15"}, tc.want...)
			want = append(want, hostAddr, "--", `'true'`)
			if diff := cmp.Diff(want, rec.calls[0].Argv); diff != "" {
				t.Errorf("argv (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("socket directory is private", func(t *testing.T) {
		info, err := os.Stat(filepath.Dir(sock))
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("socket dir = %v, %v; want 0700", info, err)
		}
	})
	t.Run("an unusable socket directory is an error before ssh", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "f")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		rec := &captureRunner{}
		r := sshexec.New(rec, sshexec.Config{Name: hostName, Address: hostAddr, ControlPath: filepath.Join(file, "ssh", "h.sock")})
		if _, err := r.Run(t.Context(), runtime.Cmd{Argv: []string{"true"}}); err == nil || len(rec.calls) != 0 {
			t.Fatalf("Run = %v with %d calls, want an error and no ssh", err, len(rec.calls))
		}
	})
}
