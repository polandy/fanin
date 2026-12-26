package headless_test

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/runtime/quota"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	model   = "haiku"
	tools   = "Read,Grep"
	repoDir = "/repo"
	prompt  = "pick a task"
	timeout = 600 * time.Second
	okJSON  = `{"type":"result","is_error":false,"result":"PICK sonnet: fix it","usage":` +
		`{"input_tokens":10,"output_tokens":5,"cache_creation_input_tokens":3,"cache_read_input_tokens":2}}`
)

var wantArgv = []string{"claude", "-p", "--output-format", "json", "--model", model, "--allowedTools", tools}

func spec() headless.Spec {
	return headless.Spec{Model: model, Prompt: prompt, Dir: repoDir, AllowedTools: []string{"Read", "Grep"}, Timeout: timeout}
}

func newRuntime(r runtime.Runner, c clock.Clock) *headless.Runtime {
	return headless.New(runtime.Timed(r, c, slog.New(slog.DiscardHandler)))
}

func TestRunArgvOutputAndUsage(t *testing.T) {
	rr := testutil.NewRecordingRunner(t)
	rr.Expect(wantArgv, testutil.Reply{Stdout: okJSON})
	got, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(context.Background(), spec())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	rr.Done()
	want := headless.Result{Output: "PICK sonnet: fix it", Usage: headless.Usage{Input: 10, Output: 5, CacheCreation: 3, CacheRead: 2}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("result (-want +got):\n%s", diff)
	}
	if got.Usage.Total() != 20 {
		t.Errorf("Total = %d, want 20", got.Usage.Total())
	}
	calls := rr.Calls()
	if calls[0].Dir != repoDir || string(calls[0].Stdin) != prompt {
		t.Errorf("dir %q stdin %q, want %q and %q", calls[0].Dir, calls[0].Stdin, repoDir, prompt)
	}
}

func TestRunAnswerWithoutUsageIsMissing(t *testing.T) {
	t.Run("OB-6_an_answer_without_a_usage_object_is_reported_missing", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(wantArgv, testutil.Reply{Stdout: `{"type":"result","is_error":false,"result":"ok"}`})
		got, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(context.Background(), spec())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if !got.Usage.Missing || got.Usage.Total() != 0 {
			t.Errorf("usage = %+v, want Missing with no tokens", got.Usage)
		}
	})
	t.Run("OB-6_a_usage_object_is_not_missing", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(wantArgv, testutil.Reply{Stdout: okJSON})
		got, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(context.Background(), spec())
		if err != nil || got.Usage.Missing {
			t.Errorf("Run = %+v, %v; want a reading", got.Usage, err)
		}
	})
}

func TestRunPassesEnv(t *testing.T) {
	rr := testutil.NewRecordingRunner(t)
	rr.Expect(wantArgv, testutil.Reply{Stdout: okJSON})
	s := spec()
	s.Env = []string{"GIT_LFS_SKIP_SMUDGE=1"}
	if _, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(context.Background(), s); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if diff := cmp.Diff(s.Env, rr.Calls()[0].Env); diff != "" {
		t.Errorf("env (-want +got):\n%s", diff)
	}
}

func TestRunWithoutToolsOmitsAllowedTools(t *testing.T) {
	rr := testutil.NewRecordingRunner(t)
	rr.Expect([]string{"claude", "-p", "--output-format", "json", "--model", model}, testutil.Reply{Stdout: okJSON})
	s := spec()
	s.AllowedTools = nil
	if _, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(context.Background(), s); err != nil {
		t.Fatalf("Run: %v", err)
	}
	rr.Done()
}

func TestRunInvalidSpec(t *testing.T) {
	for name, mut := range map[string]func(*headless.Spec){
		"no model":   func(s *headless.Spec) { s.Model = "" },
		"no prompt":  func(s *headless.Spec) { s.Prompt = "" },
		"no timeout": func(s *headless.Spec) { s.Timeout = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			s := spec()
			mut(&s)
			_, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(context.Background(), s)
			if !errors.Is(err, runtime.ErrInvalidSpec) {
				t.Errorf("err = %v, want ErrInvalidSpec", err)
			}
			if len(rr.Calls()) != 0 {
				t.Errorf("runner was called for an invalid spec")
			}
		})
	}
}

func TestRunFailurePaths(t *testing.T) {
	tests := []struct {
		name  string
		reply testutil.Reply
		want  error
	}{
		{"exit code", testutil.Reply{Stderr: "boom", ExitCode: 1}, nil},
		{"not json", testutil.Reply{Stdout: "hello"}, runtime.ErrOddAnswer},
		{"is_error", testutil.Reply{Stdout: `{"is_error":true,"result":"rate limited"}`}, runtime.ErrOddAnswer},
		{"empty result", testutil.Reply{Stdout: `{"is_error":false,"result":""}`}, runtime.ErrOddAnswer},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			rr.Expect(wantArgv, tc.reply)
			_, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(context.Background(), spec())
			if err == nil {
				t.Fatal("Run succeeded, want an error")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			var ee *runtime.ExitError
			if tc.want == nil && !errors.As(err, &ee) {
				t.Errorf("err = %v, want *runtime.ExitError", err)
			}
		})
	}
}

// TestRunUsageLimit wraps quota.ErrLimited when claude -p stops on the usage limit (SCENARIOS GH-64).
func TestRunUsageLimit(t *testing.T) {
	tests := []struct {
		name  string
		reply testutil.Reply
	}{
		{"is_error answer", testutil.Reply{Stdout: `{"is_error":true,"result":"Claude AI usage limit reached|1765551600"}`}},
		{"exit with notice", testutil.Reply{Stderr: "5-hour limit reached ∙ resets 3pm", ExitCode: 1}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			rr.Expect(wantArgv, tc.reply)
			_, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(context.Background(), spec())
			if !errors.Is(err, quota.ErrLimited) {
				t.Errorf("err = %v, want quota.ErrLimited", err)
			}
		})
	}
}

// blockingRunner holds the process until its context ends, like a hung claude.
type blockingRunner struct {
	started chan struct{}
	stdout  string
}

func (b blockingRunner) Run(ctx context.Context, _ runtime.Cmd) (runtime.Result, error) {
	close(b.started)
	<-ctx.Done()
	return runtime.Result{Stdout: []byte(b.stdout)}, ctx.Err()
}

func TestRunTimeoutKillsTheProcess(t *testing.T) {
	clk := clock.NewManual(time.Unix(0, 0))
	br := blockingRunner{started: make(chan struct{}), stdout: "half an answer"}
	errc := make(chan error, 1)
	go func() {
		_, err := newRuntime(br, clk).Run(context.Background(), spec())
		errc <- err
	}()
	<-br.started
	clk.Advance(timeout - time.Second)
	select {
	case err := <-errc:
		t.Fatalf("Run returned before the timeout: %v", err)
	default:
	}
	clk.Advance(time.Second)
	err := <-errc
	if !errors.Is(err, headless.ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	if !strings.Contains(err.Error(), "half an answer") {
		t.Errorf("err %q lacks the output tail", err)
	}
}

func TestRunParentCancelIsNotATimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	br := blockingRunner{started: make(chan struct{})}
	errc := make(chan error, 1)
	go func() {
		_, err := newRuntime(br, clock.NewManual(time.Unix(0, 0))).Run(ctx, spec())
		errc <- err
	}()
	<-br.started
	cancel()
	err := <-errc
	if !errors.Is(err, context.Canceled) || errors.Is(err, headless.ErrTimeout) {
		t.Errorf("err = %v, want context.Canceled and not ErrTimeout", err)
	}
}

// see SCENARIOS VF-45
func TestRunPassesPermissionsAndReadsDenials(t *testing.T) {
	t.Run("VF-45_added_dirs_permission_mode_and_denied_tools_reach_claude", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(append(slices.Clone(wantArgv[:6]), "--permission-mode", headless.PermissionAcceptEdits,
			"--add-dir", "/ev", "--add-dir", "/more", "--allowedTools", tools, "--disallowedTools",
			"Bash(rm:*),Bash(gh:*)"), testutil.Reply{Stdout: okJSON})
		s := spec()
		s.PermissionMode = headless.PermissionAcceptEdits
		s.AddDirs = []string{"/ev", "/more"}
		s.DisallowedTools = []string{"Bash(rm:*)", "Bash(gh:*)"}
		if _, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(context.Background(), s); err != nil {
			t.Fatalf("Run: %v", err)
		}
		rr.Done()
	})
	t.Run("VF-45_the_answer's_permission_denials_are_read", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(wantArgv, testutil.Reply{Stdout: `{"is_error":false,"result":"blocked","permission_denials":[` +
			`{"tool_name":"Bash","tool_input":{"command":"bash start.sh"}},{"tool_name":"Write","tool_input":{}}]}`})
		got, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(context.Background(), spec())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		want := []headless.Denial{{Tool: "Bash", Command: "bash start.sh"}, {Tool: "Write"}}
		if diff := cmp.Diff(want, got.Denials); diff != "" {
			t.Errorf("denials (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS SF-93, SF-94, SF-96
func TestRunUsageReading(t *testing.T) {
	const zero = `"usage":{"input_tokens":0,"output_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}`
	const models = `"modelUsage":{"a":{"inputTokens":7,"outputTokens":4,"cacheReadInputTokens":2,"cacheCreationInputTokens":3},` +
		`"b":{"inputTokens":3,"outputTokens":1}}`
	read := headless.Usage{Input: 10, Output: 5, CacheCreation: 3, CacheRead: 2}
	tests := []struct {
		name  string
		reply testutil.Reply
		want  headless.Usage
		fails bool
	}{
		{"SF-93_a_zero_usage_is_read_from_modelUsage",
			testutil.Reply{Stdout: `{"result":"ok",` + zero + `,` + models + `}`}, read, false},
		{"SF-93_a_usage_with_tokens_wins_over_modelUsage",
			testutil.Reply{Stdout: strings.TrimSuffix(okJSON, "}") + `,"modelUsage":{"a":{"inputTokens":999}}}`}, read, false},
		{"SF-94_a_zero_usage_without_modelUsage_is_missing",
			testutil.Reply{Stdout: `{"result":"ok",` + zero + `}`}, headless.Usage{Missing: true}, false},
		{"SF-96_an_error_answer_keeps_its_usage",
			testutil.Reply{Stdout: `{"is_error":true,"result":"x",` + models + `}`}, read, true},
		{"SF-96_a_non_zero_exit_keeps_the_usage_of_its_answer",
			testutil.Reply{Stdout: `{"is_error":true,"result":"x",` + models + `}`, ExitCode: 1}, read, true},
		{"SF-96_a_usage_limit_keeps_the_usage_of_its_answer",
			testutil.Reply{Stdout: `{"is_error":true,"result":"Claude AI usage limit reached|1765551600",` + models + `}`}, read, true},
		{"SF-96_an_answer_that_is_no_JSON_is_missing", testutil.Reply{Stdout: "hello"}, headless.Usage{Missing: true}, true},
		{"SF-96_a_program_that_never_started_has_no_usage",
			testutil.Reply{Err: runtime.ErrProgramMissing}, headless.Usage{}, true},
		{"SF-96_a_missing_working_directory_has_no_usage",
			testutil.Reply{Err: runtime.ErrDirMissing}, headless.Usage{}, true},
		{"SF-96_a_program_that_cannot_be_executed_has_no_usage",
			testutil.Reply{Err: &fs.PathError{Op: "fork/exec", Path: "claude", Err: fs.ErrPermission}}, headless.Usage{}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			rr.Expect(wantArgv, tc.reply)
			got, err := newRuntime(rr, clock.NewManual(time.Unix(0, 0))).Run(context.Background(), spec())
			if (err != nil) != tc.fails {
				t.Fatalf("Run err = %v, want an error: %t", err, tc.fails)
			}
			if diff := cmp.Diff(tc.want, got.Usage); diff != "" {
				t.Errorf("usage (-want +got):\n%s", diff)
			}
		})
	}
	t.Run("SF-96_a_run_canceled_before_it_started_has_no_usage", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		rr := testutil.NewRecordingRunner(t)
		got, err := headless.New(rr).Run(ctx, spec())
		if !errors.Is(err, context.Canceled) || got.Usage != (headless.Usage{}) {
			t.Errorf("Run = %+v, %v; want context.Canceled without usage", got.Usage, err)
		}
		if n := len(rr.Calls()); n != 0 {
			t.Errorf("claude was started %d times, want none", n)
		}
	})
}
