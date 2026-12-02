package pick_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const todoText = `# Todo

Some prose that is no item.

- [x] AP-1 done already
- [ ] AP-2 first open item
  - [ ] AP-2a nested step
* [ ] AP-3   third item, spaces kept out
- [ ] AP-10 tenth
`

// see SCENARIOS PK-9
func TestPickPK9_ParseTodo(t *testing.T) {
	got, err := pick.ParseTodo(todoText)
	if err != nil {
		t.Fatalf("ParseTodo: %v", err)
	}
	want := []pick.Item{
		{ID: "AP-1", Title: "done already", Done: true},
		{ID: "AP-2", Title: "first open item"},
		{ID: "AP-2a", Title: "nested step"},
		{ID: "AP-3", Title: "third item, spaces kept out"},
		{ID: "AP-10", Title: "tenth"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("items (-want +got):\n%s", diff)
	}
}

// see SCENARIOS PK-9
func TestPickPK9_ParseTodoFailures(t *testing.T) {
	tests := []struct{ name, text string }{
		{"prose only", "Just some notes.\nNothing to do.\n"},
		{"item without id", "- [ ]\n"},
		{"broken box", "- [ ] AP-1 fine\n- [?] AP-2 odd\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := pick.ParseTodo(tc.text); !errors.Is(err, pick.ErrTodo) {
				t.Errorf("err = %v, want ErrTodo", err)
			}
		})
	}
	for _, text := range []string{"", "\n  \n"} {
		items, err := pick.ParseTodo(text)
		if err != nil || len(items) != 0 {
			t.Errorf("ParseTodo(%q) = %v, %v; want no items and no error", text, items, err)
		}
	}
}

type fakeReads struct {
	taken pick.Taken
	err   error
	calls int
}

func (f *fakeReads) Taken(context.Context, pick.Request) (pick.Taken, error) {
	f.calls++
	return f.taken, f.err
}

type fakeFallback struct {
	res   pick.Result
	err   error
	calls int
}

func (f *fakeFallback) Pick(context.Context, pick.Request) (pick.Result, error) {
	f.calls++
	return f.res, f.err
}

func todoReq(t *testing.T, text string) pick.Request {
	t.Helper()
	dir := t.TempDir()
	if text != "" {
		if err := os.WriteFile(filepath.Join(dir, pick.DefaultTodoFile), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return pick.Request{Project: "fanin", Forge: pick.ForgeGitHub, Dir: dir, BaseBranch: "main"}
}

func chooser(r pick.Reads, fb pick.Fallback) *pick.Chooser {
	return pick.NewChooser(r, fb, slog.New(slog.DiscardHandler))
}

// see SCENARIOS PK-10
func TestPickPK10_FirstOpenItemWins(t *testing.T) {
	fb := &fakeFallback{}
	got, err := chooser(&fakeReads{}, fb).Pick(context.Background(), todoReq(t, todoText))
	if err != nil {
		t.Fatalf("Pick: %v", err)
	}
	want := pick.Result{Task: "AP-2 first open item"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("result (-want +got):\n%s", diff)
	}
	if fb.calls != 0 {
		t.Errorf("model picker ran %d times, want none for a todo that parses", fb.calls)
	}
}

// see SCENARIOS PK-10
func TestPickPK10_SkipRules(t *testing.T) {
	tests := []struct {
		name  string
		taken pick.Taken
		task  string
	}{
		{"open PR head branch", pick.Taken{PRs: []string{"feat/ap-2-first-open"}}, "AP-2a nested step"},
		{"open PR title", pick.Taken{PRs: []string{"feat(x): AP-2 first open item"}}, "AP-2a nested step"},
		{"remote branch", pick.Taken{Branches: []string{"origin/fix/ap-2-first", "origin/main"}}, "AP-2a nested step"},
		{"owner decision issue", pick.Taken{OwnerIssues: []string{"Owner decision: AP-2 first open item"}}, "AP-2a nested step"},
		{"in-progress list", pick.Taken{InProgress: []string{"AP-2"}}, "AP-2a nested step"},
		{"an id is not a prefix match", pick.Taken{PRs: []string{"feat/ap-20-other"}}, "AP-2 first open item"},
		{"several rules", pick.Taken{PRs: []string{"feat/ap-2-x"}, Branches: []string{"ap-2a-y"},
			OwnerIssues: []string{"AP-3 question"}}, "AP-10 tenth"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := chooser(&fakeReads{taken: tc.taken}, &fakeFallback{}).Pick(context.Background(), todoReq(t, todoText))
			if err != nil {
				t.Fatalf("Pick: %v", err)
			}
			if got.Task != tc.task || got.Idle || got.Fallback {
				t.Errorf("result = %+v, want task %q", got, tc.task)
			}
		})
	}
}

// see SCENARIOS PK-10
func TestPickPK10_RequestInProgressSkips(t *testing.T) {
	r := todoReq(t, todoText)
	r.InProgress = []string{"AP-2", "AP-2a"}
	got, err := chooser(&fakeReads{}, &fakeFallback{}).Pick(context.Background(), r)
	if err != nil || got.Task != "AP-3 third item, spaces kept out" {
		t.Errorf("Pick = %+v, %v; want AP-3", got, err)
	}
}

// see SCENARIOS PK-3, PK-10
func TestPickPK10_NothingLeftIsIdle(t *testing.T) {
	taken := pick.Taken{PRs: []string{"ap-2 ap-2a ap-3 ap-10"}}
	for name, text := range map[string]string{"all taken": todoText, "all done": "- [x] AP-1 done\n", "empty": "\n"} {
		t.Run(name, func(t *testing.T) {
			fb := &fakeFallback{}
			r := todoReq(t, text)
			if name == "empty" {
				r = todoReq(t, "\n")
			}
			got, err := chooser(&fakeReads{taken: taken}, fb).Pick(context.Background(), r)
			if err != nil {
				t.Fatalf("Pick: %v", err)
			}
			if !got.Idle || got.Reason == "" || got.Task != "" || got.Fallback || fb.calls != 0 {
				t.Errorf("result = %+v (fallback calls %d), want idle with a reason", got, fb.calls)
			}
		})
	}
}

// see SCENARIOS PK-10: an unreadable forge answer is an error, never a verdict
func TestPickPK10_UnreadableReadsFailClosed(t *testing.T) {
	boom := errors.New("gh down")
	fb := &fakeFallback{}
	got, err := chooser(&fakeReads{err: boom}, fb).Pick(context.Background(), todoReq(t, todoText))
	if !errors.Is(err, boom) || !errors.Is(err, pick.ErrBadPick) {
		t.Errorf("err = %v, want the cause and ErrBadPick", err)
	}
	if got.Task != "" || got.Idle || fb.calls != 0 {
		t.Errorf("result = %+v, fallback calls %d; want no pick and no model run", got, fb.calls)
	}
}

// see SCENARIOS PK-11
func TestPickPK11_FallbackWhenTodoDoesNotParse(t *testing.T) {
	tests := []struct{ name, text string }{
		{"missing file", ""},
		{"prose only", "notes only\n"},
		{"broken item", "- [ ]\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fb := &fakeFallback{res: pick.Result{Task: "AP-9 by model", Model: pick.ModelOpus}}
			rd := &fakeReads{}
			got, err := chooser(rd, fb).Pick(context.Background(), todoReq(t, tc.text))
			if err != nil {
				t.Fatalf("Pick: %v", err)
			}
			want := pick.Result{Task: "AP-9 by model", Model: pick.ModelOpus, Fallback: true}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("result (-want +got):\n%s", diff)
			}
			if fb.calls != 1 {
				t.Errorf("model picker ran %d times, want 1", fb.calls)
			}
		})
	}
}

// see SCENARIOS PK-11: a failed fallback is still a counted fallback
func TestPickPK11_FailedFallbackStaysCounted(t *testing.T) {
	fb := &fakeFallback{err: pick.ErrBadPick}
	got, err := chooser(&fakeReads{}, fb).Pick(context.Background(), todoReq(t, "notes\n"))
	if !errors.Is(err, pick.ErrBadPick) || !got.Fallback {
		t.Errorf("Pick = %+v, %v; want Fallback and ErrBadPick", got, err)
	}
}

// see SCENARIOS PK-11: the real model picker behind the chooser
func TestPickPK11_ModelPickerBehindChooser(t *testing.T) {
	rr := testutil.NewRecordingRunner(t)
	rr.Expect(argv("Read,Glob,Grep,Bash(gh pr list:*),Bash(gh issue list:*)"), reply("PICK sonnet: AP-5 x"))
	got, err := chooser(&fakeReads{}, picker(rr, clock.NewManual(time.Unix(0, 0)))).Pick(context.Background(), todoReq(t, "notes\n"))
	if err != nil || got.Task != "AP-5 x" || !got.Fallback {
		t.Errorf("Pick = %+v, %v", got, err)
	}
	rr.Done()
}
