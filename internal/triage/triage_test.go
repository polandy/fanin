package triage_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/triage"
)

const (
	repoDir      = "/work/repo"
	pickerModel  = "haiku"
	projectModel = "sonnet"
)

func argv(model string) []string {
	return []string{"claude", "-p", "--output-format", "json", "--model", model, "--max-turns",
		strconv.Itoa(triage.MaxTurns), "--allowedTools", "Read,Glob,Grep"}
}

func reply(out string) testutil.Reply {
	return testutil.Reply{Stdout: fmt.Sprintf(`{"is_error":false,"result":%q,"usage":{"input_tokens":5,"output_tokens":2}}`, out)}
}

func triager(r runtime.Runner, clk clock.Clock) *triage.Triager {
	return triage.New(headless.New(runtime.Timed(r, clk, slog.New(slog.DiscardHandler))), pickerModel, 0)
}

func req() triage.Request {
	return triage.Request{Project: "fanin", Dir: repoDir, Task: "add the widget", Red: "#7 RED: test failed",
		Evidence: "test / go test: FAIL TestWidget"}
}

// see SCENARIOS TR-1
func TestTriageTR1_ReadOnlyRunOnThePickerModel(t *testing.T) {
	for _, tc := range []struct {
		name, answer string
		want         triage.Class
	}{
		{"brief", "looked at it\nTRIAGE brief: the task names no widget file", triage.ClassBrief},
		{"environment", "TRIAGE environment: the CI runner lacks go 1.26", triage.ClassEnvironment},
		{"flaky", "TRIAGE flaky: TestWidget races on a timer", triage.ClassFlaky},
		{"capability", "TRIAGE capability: the fix needs a schema change the run missed", triage.ClassCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			rr.Expect(argv(pickerModel), reply(tc.answer))
			got, err := triager(rr, clock.NewManual(time.Unix(0, 0))).Triage(context.Background(), req())
			if err != nil {
				t.Fatalf("Triage: %v", err)
			}
			rr.Done()
			_, diag, _ := strings.Cut(tc.answer[strings.LastIndex(tc.answer, "TRIAGE"):], ": ")
			want := triage.Result{Class: tc.want, Diagnosis: diag, Usage: headless.Usage{Input: 5, Output: 2}}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("result (-want +got):\n%s", diff)
			}
			c := rr.Calls()[0]
			if c.Dir != repoDir {
				t.Errorf("dir = %q, want %q", c.Dir, repoDir)
			}
			for _, s := range []string{"read-only", "add the widget", "#7 RED: test failed", "FAIL TestWidget",
				"TRIAGE brief|environment|flaky|capability: <diagnosis>"} {
				if !strings.Contains(string(c.Stdin), s) {
					t.Errorf("prompt lacks %q:\n%s", s, c.Stdin)
				}
			}
		})
	}
}

// see SCENARIOS TR-1
func TestTriageTR1_ProjectPickerModelWins(t *testing.T) {
	rr := testutil.NewRecordingRunner(t)
	rr.Expect(argv(projectModel), reply("TRIAGE flaky: a race"))
	r := req()
	r.Model = projectModel
	if _, err := triager(rr, clock.NewManual(time.Unix(0, 0))).Triage(context.Background(), r); err != nil {
		t.Fatalf("Triage: %v", err)
	}
	rr.Done()
}

// see SCENARIOS TR-5
func TestTriageTR5_JunkIsAnError(t *testing.T) {
	for _, tc := range []struct{ name, out string }{
		{"junk", "I am not sure"},
		{"unknown class", "TRIAGE luck: bad day"},
		{"failed is no answer", "TRIAGE failed: gave up"},
		{"not last", "TRIAGE flaky: race\nmore text"},
		{"no diagnosis", "TRIAGE brief: "},
		{"inside a line", "so TRIAGE brief: unclear"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			rr.Expect(argv(pickerModel), reply(tc.out))
			got, err := triager(rr, clock.NewManual(time.Unix(0, 0))).Triage(context.Background(), req())
			if !errors.Is(err, triage.ErrBadTriage) {
				t.Fatalf("err = %v, want ErrBadTriage", err)
			}
			if got.Class != "" || got.Usage.Input != 5 {
				t.Errorf("result = %+v, want no class and the usage", got)
			}
		})
	}
}

// see SCENARIOS TR-5
func TestTriageTR5_TimeoutIsAnError(t *testing.T) {
	clk := clock.NewManual(time.Unix(0, 0))
	br := &hangRunner{started: make(chan struct{})}
	errc := make(chan error, 1)
	go func() {
		_, err := triager(br, clk).Triage(context.Background(), req())
		errc <- err
	}()
	<-br.started
	clk.Advance(triage.DefaultTimeout)
	if err := <-errc; !errors.Is(err, headless.ErrTimeout) || !errors.Is(err, triage.ErrBadTriage) {
		t.Errorf("err = %v, want ErrTimeout and ErrBadTriage", err)
	}
}

// see SCENARIOS TR-5
func TestTriageTR5_RequestNeedsDirAndTask(t *testing.T) {
	r := req()
	r.Dir = ""
	_, err := triager(testutil.NewRecordingRunner(t), clock.NewManual(time.Unix(0, 0))).Triage(context.Background(), r)
	if !errors.Is(err, runtime.ErrInvalidSpec) {
		t.Errorf("err = %v, want ErrInvalidSpec", err)
	}
}

type hangRunner struct{ started chan struct{} }

func (h *hangRunner) Run(ctx context.Context, _ runtime.Cmd) (runtime.Result, error) {
	close(h.started)
	<-ctx.Done()
	return runtime.Result{}, ctx.Err()
}

// see SCENARIOS TR-10
func TestTriageTR10_RecordedDecisionsAreNeverOwnerOnly(t *testing.T) {
	rq := req()
	rq.Decisions = []string{"accessible name: chose label (matches the package)"}
	p := triage.Prompt(rq)
	for _, want := range []string{rq.Decisions[0], "never `brief`"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q:\n%s", want, p)
		}
	}
	if strings.Contains(triage.Prompt(req()), "recorded") {
		t.Errorf("a request without decisions must not name any")
	}
}

// see SCENARIOS MC-18
func TestTriageRunsAgainstTheEndpoint(t *testing.T) {
	ep := &runtime.Endpoint{BaseURL: "http://127.0.0.1:8080", Model: "qwen", ConfigDir: "/srv/claude-local"}
	rr := testutil.NewRecordingRunner(t)
	want := argv("qwen")
	want = slices.Insert(want, slices.Index(want, "--allowedTools"), "--permission-mode", "default")
	rr.Expect(ep.Wrap(want), reply("TRIAGE flaky: a race"))
	r := req()
	r.Endpoint = ep
	if _, err := triager(rr, clock.NewManual(time.Unix(0, 0))).Triage(context.Background(), r); err != nil {
		t.Fatalf("Triage: %v", err)
	}
	rr.Done()
}

// see SCENARIOS MC-23
func TestTriageRefusesARepositorySandbox(t *testing.T) {
	for _, tc := range []struct {
		name, settings string
		starts         int
	}{
		{"MC-23_a_repository_with_a_sandbox_is_refused", `{"sandbox":{"enabled":true}}`, 0},
		{"MC-23_a_repository_without_one_starts", `{"model":"opus"}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, ".claude"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, ".claude", "settings.json"), []byte(tc.settings), 0o600); err != nil {
				t.Fatal(err)
			}
			rr := testutil.NewRecordingRunner(t)
			ep := &runtime.Endpoint{BaseURL: "http://127.0.0.1:8080", Model: "qwen", ConfigDir: "/srv/claude-local"}
			if tc.starts > 0 {
				want := argv("qwen")
				want = slices.Insert(want, slices.Index(want, "--allowedTools"), "--permission-mode", "default")
				rr.Expect(ep.Wrap(want), reply("TRIAGE flaky: a race"))
			}
			r := req()
			r.Dir, r.Endpoint = dir, ep
			_, err := triager(rr, clock.NewManual(time.Unix(0, 0))).Triage(t.Context(), r)
			if refused := errors.Is(err, runtime.ErrRepoRules); refused != (tc.starts == 0) || len(rr.Calls()) != tc.starts {
				t.Errorf("Triage = %v with %d starts, want %d", err, len(rr.Calls()), tc.starts)
			}
		})
	}
}
