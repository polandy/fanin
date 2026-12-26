package verifymaintain_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/pathglob"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verifymaintain"
)

const (
	proj      = "alpha"
	skill     = "verify-web"
	skillRoot = ".claude/skills/" + skill
	loginFile = skillRoot + "/features/login.md"
	loginMap  = "---\nname: login\npaths: [\"web/login/**\"]\n---\n## User path\nsign in\n"
	weeklyOn  = "0 3 * * 1"
	loginCode = "web/login/form.go"
)

// monday0100 is a Monday, two hours before the default weekly time.
var monday0100 = time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)

var errGit = errors.New("fatal: not a git repository")

// fakeGit answers git ls-tree and show for files on origin/main; err fails every call.
type fakeGit struct {
	files map[string]string
	err   error
	calls int
}

func (g *fakeGit) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	g.calls++
	if g.err != nil {
		return runtime.Result{}, g.err
	}
	argv := cmd.Argv
	switch {
	case len(argv) == 7 && argv[1] == "ls-tree" && argv[4] == "origin/main":
		var out []string
		for f := range g.files {
			if strings.HasPrefix(f, argv[6]+"/") {
				out = append(out, f)
			}
		}
		slices.Sort(out)
		return runtime.Result{Stdout: []byte(strings.Join(out, "\n"))}, nil
	case len(argv) == 3 && argv[1] == "show":
		f, ok := strings.CutPrefix(argv[2], "origin/main:")
		if body, found := g.files[f]; ok && found {
			return runtime.Result{Stdout: []byte(body)}, nil
		}
	}
	return runtime.Result{}, fmt.Errorf("unexpected git call %q", argv)
}

// fakeForge answers the changed files of each PR; err fails every read.
type fakeForge struct {
	files map[int][]string
	err   error
}

func (f *fakeForge) PRFiles(_ context.Context, _ config.Project, pr int) ([]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.files[pr], nil
}

type rig struct {
	t     *testing.T
	ctx   context.Context
	clk   *clock.Manual
	st    *store.Store
	git   *fakeGit
	forge *fakeForge
	cfg   config.Config
	svc   *verifymaintain.Service
}

func maintainRun(schedule string, onMerge bool) *config.VerifyRun {
	return &config.VerifyRun{Skill: skill, Maintain: config.VerifyMaintain{Schedule: schedule, OnMappedMerge: onMerge}}
}

func testConfig(vr *config.VerifyRun) config.Config {
	return config.Config{
		Forges:      map[string]config.Forge{"gh": {Kind: config.ForgeGitHub}},
		WorkerKinds: map[string]config.WorkerKind{"claude": {Runtime: config.RuntimeHerdr, Models: []string{"sonnet"}, DefaultModel: "sonnet"}},
		Projects:    []config.Project{{Name: proj, Forge: "gh", WorkerKind: "claude", Base: "main", Path: "/srv/alpha", VerifyRun: vr}},
	}
}

func newRig(t *testing.T, vr *config.VerifyRun) *rig {
	t.Helper()
	clk := clock.NewManual(monday0100)
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "fanin.db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	r := &rig{t: t, ctx: context.Background(), clk: clk, st: st, cfg: testConfig(vr),
		git:   &fakeGit{files: map[string]string{skillRoot + "/SKILL.md": "# verify-web\n", loginFile: loginMap}},
		forge: &fakeForge{files: map[int][]string{}}}
	r.build()
	return r
}

func (r *rig) build() {
	r.t.Helper()
	svc, err := verifymaintain.New(verifymaintain.Deps{Config: r.cfg, Store: r.st, Runner: r.git, Intake: intake.New(r.cfg, r.st),
		Files: r.forge, Clock: r.clk})
	if err != nil {
		r.t.Fatal(err)
	}
	r.svc = svc
}

func (r *rig) pass() {
	r.t.Helper()
	if err := r.svc.Pass(r.ctx); err != nil {
		r.t.Fatalf("Pass: %v", err)
	}
}

func (r *rig) tasks() []model.Task {
	r.t.Helper()
	ts, err := r.st.ProjectTasks(r.ctx, proj)
	if err != nil {
		r.t.Fatal(err)
	}
	return ts
}

func (r *rig) taskIDs() []model.TaskID {
	var ids []model.TaskID
	for _, tk := range r.tasks() {
		ids = append(ids, tk.ID)
	}
	return ids
}

func (r *rig) dues() []time.Time {
	r.t.Helper()
	tms, err := r.st.ArmedTimers(r.ctx)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []time.Time
	for _, tm := range tms {
		if tm.Kind == verifymaintain.TimerKind {
			out = append(out, tm.DueAt)
		}
	}
	return out
}

func (r *rig) skipped() []model.Event {
	r.t.Helper()
	evs, err := r.st.EventsFiltered(r.ctx, store.EventsQuery{Type: model.EventVerifyMaintainSkipped, Limit: 100})
	if err != nil {
		r.t.Fatal(err)
	}
	return evs
}

// merged appends a merged event of pr ("" leaves the pr attr out) and returns its seq.
func (r *rig) merged(pr string) int64 {
	r.t.Helper()
	attrs := model.Attrs{model.AttrHead: "abc123"}
	if pr != "" {
		attrs[model.AttrPR] = pr
	}
	var seq int64
	err := r.st.Transition(r.ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		seq, err = tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: proj, Detail: "merged #" + pr, Attrs: attrs})
		return err
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return seq
}

func (r *rig) end(id model.TaskID) {
	r.t.Helper()
	if err := r.st.Transition(r.ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskState(ctx, id, model.TaskCanceled, "test")
	}); err != nil {
		r.t.Fatal(err)
	}
}

func weeklyID(due time.Time) model.TaskID {
	return model.TaskID(fmt.Sprintf("%s-verify-maintain-%d", proj, due.Unix()))
}

func mergeID(seq int64) model.TaskID {
	return model.TaskID(fmt.Sprintf("%s-verify-maintain-m%d", proj, seq))
}

func checkTask(t *testing.T, tk model.Task, why string) {
	t.Helper()
	if tk.Shape != model.ShapePR || tk.State != model.TaskQueued {
		t.Errorf("task = %+v, want a queued PR task", tk)
	}
	if diff := cmp.Diff([]string{skillRoot + "/**"}, tk.AllowedPaths); diff != "" {
		t.Errorf("allowed_paths (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{model.LabelVerifyMaintain}, tk.Labels); diff != "" {
		t.Errorf("labels (-want +got):\n%s", diff)
	}
	for _, want := range []string{"chore(verify): maintain the verify-web skill of alpha", "maintain-verify-skill",
		"at most one PR", "fanin_task_add", "Scope: only " + skillRoot + "/", why,
		"EVIDENCE_DIR is set", "no VAR=value prefix",
		fmt.Sprintf("at most %d paths or globs", pathglob.MaxPaths), "no other frontmatter key", "name of its own",
		"wider globs or a second feature file", "No command checks"} {
		if !strings.Contains(tk.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, tk.Prompt)
		}
	}
}

// see SCENARIOS VF-29: a week passing queues one verify-maintain task on the weekly cron of the injected clock.
func TestVF29WeeklyQueuesOneTask(t *testing.T) {
	r := newRig(t, maintainRun(weeklyOn, true))
	r.pass()
	due := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	if diff := cmp.Diff([]time.Time{due}, r.dues(), cmp.Comparer(time.Time.Equal)); diff != "" {
		t.Fatalf("armed (-want +got):\n%s", diff)
	}
	if got := r.tasks(); len(got) != 0 {
		t.Fatalf("tasks before the due date = %v, want none", r.taskIDs())
	}
	r.clk.Advance(2 * time.Hour)
	r.pass()
	got := r.tasks()
	if len(got) != 1 || got[0].ID != weeklyID(due) {
		t.Fatalf("tasks = %v, want exactly %s", r.taskIDs(), weeklyID(due))
	}
	checkTask(t, got[0], "the weekly upkeep")
	if diff := cmp.Diff([]time.Time{due.AddDate(0, 0, 7)}, r.dues(), cmp.Comparer(time.Time.Equal)); diff != "" {
		t.Errorf("rearmed (-want +got):\n%s", diff)
	}
	r.pass()
	if got := r.taskIDs(); len(got) != 1 {
		t.Errorf("tasks after a second pass = %v, want still one", got)
	}
}

// see SCENARIOS VF-29: an open verify-maintain task of the skill (queued, running or with an open PR) makes a trigger
// queue none; once it ended the next week queues again; missed weeks fire once.
func TestVF29DedupeOpenTask(t *testing.T) {
	r := newRig(t, maintainRun(weeklyOn, true))
	r.pass()
	first := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	r.clk.Advance(2 * time.Hour)
	r.pass()
	for _, state := range []model.TaskState{model.TaskQueued, model.TaskRunning, model.TaskGating} {
		t.Run(string(state), func(t *testing.T) {
			if state != model.TaskQueued {
				if err := r.st.Transition(r.ctx, func(ctx context.Context, tx *store.Tx) error {
					return tx.SetTaskState(ctx, weeklyID(first), state, "test")
				}); err != nil {
					t.Fatal(err)
				}
			}
			r.clk.Advance(7 * 24 * time.Hour)
			r.pass()
			if got := r.taskIDs(); len(got) != 1 {
				t.Errorf("tasks with one %s = %v, want still one", state, got)
			}
		})
	}
	r.end(weeklyID(first))
	r.clk.Advance(3 * 7 * 24 * time.Hour)
	r.pass()
	missed := first.AddDate(0, 0, 4*7) // the timer armed after the last subtest; now is three weeks later
	if got := r.taskIDs(); !slices.Contains(got, weeklyID(missed)) || len(got) != 2 {
		t.Errorf("tasks = %v, want %s added once for the missed weeks", got, weeklyID(missed))
	}
	if diff := cmp.Diff([]time.Time{first.AddDate(0, 0, 7*7)}, r.dues(), cmp.Comparer(time.Time.Equal)); diff != "" {
		t.Errorf("rearmed after now (-want +got):\n%s", diff)
	}
}

// see SCENARIOS VF-29: schedule off arms no timer and disarms one; a changed schedule re-arms on the new time; a
// project without verify_run gets none.
func TestVF29ScheduleOffAndChange(t *testing.T) {
	r := newRig(t, maintainRun(weeklyOn, true))
	r.pass()
	r.cfg = testConfig(maintainRun("30 22 * * 0", true))
	r.build()
	r.pass()
	want := time.Date(2026, 12, 20, 22, 30, 0, 0, time.UTC)
	if diff := cmp.Diff([]time.Time{want}, r.dues(), cmp.Comparer(time.Time.Equal)); diff != "" {
		t.Errorf("re-armed (-want +got):\n%s", diff)
	}
	r.cfg = testConfig(maintainRun(config.MaintainOff, true))
	r.build()
	r.pass()
	if got := r.dues(); len(got) != 0 {
		t.Errorf("armed with schedule off = %v, want none", got)
	}
	r.cfg = testConfig(nil)
	r.build()
	r.clk.Advance(30 * 24 * time.Hour)
	r.pass()
	if got := r.dues(); len(got) != 0 || len(r.tasks()) != 0 {
		t.Errorf("without verify_run: armed %v, tasks %v; want none", got, r.taskIDs())
	}
}

// see SCENARIOS VF-29: a merge whose changed files match a feature's paths queues one task, unless the map changed
// too, the files match no feature, a task is open, or on_mapped_merge is off.
func TestVF29MappedMergeQueuesOneTask(t *testing.T) {
	r := newRig(t, maintainRun(config.MaintainOff, true))
	r.merged("1")
	r.forge.files[1] = []string{loginCode}
	r.pass()
	if got := r.tasks(); len(got) != 0 {
		t.Fatalf("a merge before the first pass queued %v; want the scan to start at the newest event", r.taskIDs())
	}
	r.forge.files[2] = []string{"api/other.go", "README.md"}
	r.forge.files[3] = []string{loginCode, loginFile}
	r.forge.files[4] = []string{"docs/x.md", loginCode}
	r.forge.files[5] = []string{"web/login/page.go"}
	r.merged("2")
	r.merged("3")
	r.pass()
	if got := r.tasks(); len(got) != 0 {
		t.Fatalf("unmapped and map-updating merges queued %v; want none", r.taskIDs())
	}
	seq := r.merged("4")
	r.merged("5")
	r.pass()
	got := r.tasks()
	if len(got) != 1 || got[0].ID != mergeID(seq) {
		t.Fatalf("tasks = %v, want exactly %s (the second mapped merge dedupes)", r.taskIDs(), mergeID(seq))
	}
	checkTask(t, got[0], "the merge of PR #4 changed paths of the features login")

	r.end(got[0].ID)
	r.cfg = testConfig(maintainRun(config.MaintainOff, false))
	r.build()
	r.merged("5")
	r.pass()
	if got := r.taskIDs(); len(got) != 1 {
		t.Errorf("tasks with on_mapped_merge off = %v, want still one", got)
	}
}

// see SCENARIOS VF-29: a merged event without a PR number, a skill without a feature map and an invalid map are
// passed over: no task, and the scan moves on.
func TestVF29MergesPassedOver(t *testing.T) {
	r := newRig(t, maintainRun(config.MaintainOff, true))
	r.pass()
	r.forge.files[6] = []string{loginCode}
	r.merged("")
	r.git.files[loginFile] = "no frontmatter"
	r.merged("6")
	r.pass()
	delete(r.git.files, loginFile)
	r.merged("6")
	r.pass()
	if got := r.tasks(); len(got) != 0 {
		t.Fatalf("tasks = %v, want none", r.taskIDs())
	}
	r.git.files[loginFile] = loginMap
	seq := r.merged("6")
	r.pass()
	if got := r.taskIDs(); len(got) != 1 || got[0] != mergeID(seq) {
		t.Errorf("tasks = %v, want only %s: the passed-over merges are not read again", got, mergeID(seq))
	}
}

// see SCENARIOS VF-29: a skill dir missing on the base queues no weekly task and records one owner-visible
// verify_maintain_skipped event naming the fix; a merge then maps nothing and records none.
func TestVF29SkillDirMissing(t *testing.T) {
	r := newRig(t, maintainRun(weeklyOn, true))
	r.git.files = map[string]string{}
	r.pass()
	r.forge.files[9] = []string{loginCode}
	r.merged("9")
	r.clk.Advance(2 * time.Hour)
	r.pass()
	r.pass()
	if got := r.tasks(); len(got) != 0 {
		t.Fatalf("tasks = %v, want none", r.taskIDs())
	}
	evs := r.skipped()
	if len(evs) != 1 {
		t.Fatalf("verify_maintain_skipped events = %d, want one", len(evs))
	}
	ev := evs[0]
	if ev.Project != proj || !owner.NeedsAttention(ev) {
		t.Errorf("event = %+v, want one of project %s the owner is woken for", ev, proj)
	}
	for _, want := range []string{skillRoot, "origin/main", "fanin verify init alpha", "schedule: off"} {
		if !strings.Contains(ev.Detail, want) {
			t.Errorf("detail %q lacks %q", ev.Detail, want)
		}
	}
}

// see SCENARIOS VF-29: an unreadable git or forge is an error, never a verdict: nothing is queued or recorded, the
// due timer and the merge stay, and the next pass after the fix queues.
func TestVF29ReadFailures(t *testing.T) {
	t.Run("git_unreadable", func(t *testing.T) {
		r := newRig(t, maintainRun(weeklyOn, true))
		r.pass()
		r.git.err = errGit
		due := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
		r.clk.Advance(2 * time.Hour)
		r.forge.files[3] = []string{loginCode}
		r.merged("3")
		err := r.svc.Pass(r.ctx)
		if !errors.Is(err, errGit) {
			t.Fatalf("Pass = %v, want the git error", err)
		}
		if len(r.tasks()) != 0 || len(r.skipped()) != 0 {
			t.Fatalf("tasks %v, skipped %d; want none: an unreadable git is no verdict", r.taskIDs(), len(r.skipped()))
		}
		if diff := cmp.Diff([]time.Time{due}, r.dues(), cmp.Comparer(time.Time.Equal)); diff != "" {
			t.Errorf("the due timer moved (-want +got):\n%s", diff)
		}
		r.git.err = nil
		r.pass()
		if got := r.taskIDs(); len(got) != 1 || got[0] != weeklyID(due) {
			t.Errorf("tasks after the fix = %v, want %s (the merge dedupes behind it)", got, weeklyID(due))
		}
	})
	t.Run("forge_unreadable", func(t *testing.T) {
		r := newRig(t, maintainRun(config.MaintainOff, true))
		r.pass()
		r.forge.err = errors.New("HTTP 502")
		r.forge.files[3] = []string{loginCode}
		seq := r.merged("3")
		if err := r.svc.Pass(r.ctx); err == nil || !strings.Contains(err.Error(), "PR #3") {
			t.Fatalf("Pass = %v, want the forge error naming PR #3", err)
		}
		r.forge.err = nil
		r.pass()
		if got := r.taskIDs(); len(got) != 1 || got[0] != mergeID(seq) {
			t.Errorf("tasks = %v, want %s", got, mergeID(seq))
		}
	})
}

// see SCENARIOS VF-29: New refuses missing dependencies; Run passes on the clock until its context ends.
func TestVF29NewAndRun(t *testing.T) {
	if _, err := verifymaintain.New(verifymaintain.Deps{}); err == nil {
		t.Error("New without deps = nil, want an error")
	}
	r := newRig(t, maintainRun(weeklyOn, true))
	wc := &waitClock{Manual: r.clk, waits: make(chan time.Duration)}
	svc, err := verifymaintain.New(verifymaintain.Deps{Config: r.cfg, Store: r.st, Runner: r.git, Intake: intake.New(r.cfg, r.st),
		Clock: wc})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(r.ctx)
	done := make(chan struct{})
	safego.Go(ctx, slog.New(slog.DiscardHandler), func(ctx context.Context) {
		defer close(done)
		svc.Run(ctx)
	})
	if got := <-wc.waits; got != verifymaintain.PollEvery {
		t.Errorf("wait after a pass = %s, want %s", got, verifymaintain.PollEvery)
	}
	if got := r.dues(); len(got) != 1 {
		t.Errorf("armed after the first pass = %v, want one", got)
	}
	r.git.err = errGit
	r.clk.Advance(2 * time.Hour)
	if got := <-wc.waits; got != verifymaintain.RetryWait {
		t.Errorf("wait after a failed pass = %s, want %s", got, verifymaintain.RetryWait)
	}
	cancel()
	<-done
}

// waitClock is a manual clock that reports every After call, so a test sees each wait of Run.
type waitClock struct {
	*clock.Manual
	waits chan time.Duration
}

func (c *waitClock) After(d time.Duration) <-chan time.Time {
	ch := c.Manual.After(d)
	c.waits <- d
	return ch
}
