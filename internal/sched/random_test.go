package sched

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/store"
)

// The random-order driver's sizes (SCENARIOS RP-8).
const (
	orderSeedCount = 32
	// orderRaceSeeds and orderRaceSteps size a -race pass; the plain coverage pass of make ci runs the full size.
	orderRaceSeeds = 4
	orderRaceSteps = 50
	orderSteps     = 200
	// orderCoverFuzzSeeds is FuzzSchedOrder's corpus in the coverage run, where TestRandomOrder runs every seed.
	orderCoverFuzzSeeds = 4
	// orderRaceFuzzSeeds is its corpus under -race, where TestRandomOrder runs the same seeds.
	orderRaceFuzzSeeds = 1
	orderOpenTasks     = 3
	orderMaxAdvance    = 15
	orderFirstPR       = 100
	// orderSettleRounds bounds the loop steps settle waits for the scheduler's goroutines to end.
	orderSettleRounds = 10_000
)

var (
	orderSeedFlag  = flag.String("sched.seed", "", "replay one seed of TestRandomOrder instead of the fixed list")
	orderStepsFlag = flag.Int("sched.steps", 0, "steps per seed of TestRandomOrder; 0 is the default size")
)

// knownFailing are seeds that still break an invariant, each with why; the list only shrinks through fixes.
var knownFailing = map[uint64]string{}

var errNoPR = errors.New("no such PR")

// orderSeeds is the fixed seed list CI runs, cut to the first orderRaceSeeds under -race.
func orderSeeds() []uint64 {
	n := orderSeedCount
	if raceDetector {
		n = orderRaceSeeds
	}
	seeds := make([]uint64, n)
	for i := range seeds {
		seeds[i] = uint64(i + 1)
	}
	return seeds
}

// orderLength is the steps per seed: orderSteps, cut to orderRaceSteps under -race.
func orderLength() int {
	if raceDetector {
		return orderRaceSteps
	}
	return orderSteps
}

// orderWorld is the forge of the driver: one PR per task, read by the gate and merged by the merger.
type orderWorld struct {
	mu  sync.Mutex
	prs map[int]forge.PR
	log *mergeLog
	// merged counts the merge calls per PR and head.
	merged map[string]int
}

func (w *orderWorld) For(_ context.Context, _ config.Project, pr int) (gate.Reader, gate.Target, error) {
	return w, gate.Target{Kind: forge.KindGitHub, Repo: repoAlpha, Number: pr, Base: baseMain}, nil
}

func (w *orderWorld) PR(_ context.Context, _ string, number int) (forge.PR, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	pr, ok := w.prs[number]
	if !ok {
		return forge.PR{}, fmt.Errorf("%w: #%d", errNoPR, number)
	}
	pr.Checks = slices.Clone(pr.Checks)
	return pr, nil
}

func (w *orderWorld) Files(context.Context, string, int) ([]string, error) { return nil, nil }

func (w *orderWorld) Patches(context.Context, string, int) ([]forge.FilePatch, error) {
	return nil, nil
}

func (w *orderWorld) Merge(_ context.Context, _ config.Project, number int, head string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.merged[fmt.Sprintf("#%d@%s", number, head)]++
	pr := w.prs[number]
	pr.State = forge.StateMerged
	w.prs[number] = pr
	w.log.add("merge #" + strconv.Itoa(number))
	return nil
}

// edit changes the open PR number with fn; it reports false for a PR that is merged.
func (w *orderWorld) edit(number int, fn func(pr *forge.PR)) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	pr := w.prs[number]
	if pr.State != forge.StateOpen {
		return false
	}
	fn(&pr)
	w.prs[number] = pr
	return true
}

// setCheck sets the check name of pr to state, adding it when missing.
func setCheck(pr *forge.PR, name string, state forge.CheckState, at time.Time) {
	pr.Checks = slices.Clone(pr.Checks)
	for i := range pr.Checks {
		if pr.Checks[i].Name == name {
			pr.Checks[i].State, pr.Checks[i].UpdatedAt = state, at
			return
		}
	}
	pr.Checks = append(pr.Checks, forge.Check{Name: name, State: state, UpdatedAt: at})
}

// orderDriver steps one scheduler through actions a seeded PCG picks; the harness checks the invariants at each wait.
type orderDriver struct {
	r   *mergeRig
	w   *orderWorld
	rng *rand.Rand
	svc *owner.Service
	rep *report.Service
	// dropStall disarms every stall timer after each step: the test-only fault the driver must catch.
	dropStall bool
	// faults is the write fault of a crash or fault replay (crash_test.go); nil in a plain run.
	faults *faultState
	tasks  []model.TaskID
	heads  int
	trace  []string
	mu     sync.Mutex
	found  []string
}

// orderAction runs one action from two random draws and returns its trace line.
type orderAction func(d *orderDriver, x, y uint64) string

// orderActions are the driver's actions; every step draws the same three numbers whatever it picks.
var orderActions = []orderAction{
	(*orderDriver).addTask,
	(*orderDriver).result,
	(*orderDriver).push,
	(*orderDriver).ci,
	(*orderDriver).review,
	(*orderDriver).answer,
	(*orderDriver).advance,
	(*orderDriver).restart,
}

func newOrderDriver(t *testing.T, seed uint64, opts ...store.Option) *orderDriver {
	t.Helper()
	r := newMergeRig(t, mergeConfig(), opts...)
	w := &orderWorld{prs: map[int]forge.PR{}, log: r.log, merged: map[string]int{}}
	r.gates, r.merger = w, w
	d := &orderDriver{r: r, w: w, rng: rand.New(rand.NewPCG(seed, seed))}
	r.onViolation = d.violation
	d.svc = r.withOwner()
	return d
}

// runOrder runs seed for steps steps and returns the driver with its trace and the violations it found.
func runOrder(t *testing.T, seed uint64, steps int, dropStall bool) *orderDriver {
	t.Helper()
	d := newOrderDriver(t, seed)
	d.dropStall = dropStall
	d.r.start()
	d.rep = report.New(d.r.st, d.r.clk, slog.New(slog.DiscardHandler))
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("seed %d %s", seed, d.replay(seed, steps))
		}
	})
	for i := range steps {
		d.step(i)
	}
	return d
}

func (d *orderDriver) violation(v string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.found = append(d.found, v)
}

func (d *orderDriver) violations() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.found)
}

// replay is the command that replays the seed and the step trace, one line per action.
func (d *orderDriver) replay(seed uint64, steps int) string {
	return fmt.Sprintf("replay: go test ./internal/sched -run 'TestRandomOrder' -sched.seed=%d -sched.steps=%d\n%s",
		seed, steps, strings.Join(d.trace, "\n"))
}

func (d *orderDriver) step(i int) {
	d.r.t.Helper()
	a, x, y := d.rng.IntN(len(orderActions)), d.rng.Uint64(), d.rng.Uint64()
	d.trace = append(d.trace, fmt.Sprintf("%03d %s", i, orderActions[a](d, x, y)))
	d.settle()
	if d.dropStall {
		d.disarmStall()
		d.settle()
	}
}

// settle waits until the loop applied every step so far, has nothing in flight and no goroutine of the scheduler
// runs: its last wait checked the store.
func (d *orderDriver) settle() {
	d.r.t.Helper()
	for range orderSettleRounds {
		before := d.r.s.background.Load()
		d.r.quiet()
		d.r.until(d.r.idle.Load)
		if before == 0 && d.r.s.background.Load() == 0 {
			return
		}
	}
	d.r.t.Fatalf("%d goroutines of the scheduler still run after %d settle rounds", d.r.s.background.Load(),
		orderSettleRounds)
}

func (d *orderDriver) disarmStall() {
	d.r.t.Helper()
	timers, err := d.r.st.ArmedTimers(d.r.t.Context())
	if err != nil {
		d.r.t.Fatal(err)
	}
	d.r.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, tm := range timers {
			if tm.Kind == TimerStall {
				if err := tx.DisarmTimer(ctx, tm.ID); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func prOf(i int) int { return orderFirstPR + i }

// openPRs lists the index of each open task whose PR is still open.
func (d *orderDriver) openPRs() []int {
	var out []int
	for i, id := range d.tasks {
		if d.r.task(id).State.Terminal() {
			continue
		}
		d.w.mu.Lock()
		open := d.w.prs[prOf(i)].State == forge.StateOpen
		d.w.mu.Unlock()
		if open {
			out = append(out, i)
		}
	}
	return out
}

// addTask adds an owner PR task with its open PR while fewer than orderOpenTasks are open.
func (d *orderDriver) addTask(_, _ uint64) string {
	open, err := d.r.st.OpenTasks(d.r.t.Context())
	if err != nil {
		d.r.t.Fatal(err)
	}
	if len(open) >= orderOpenTasks {
		return "add: full"
	}
	i := len(d.tasks)
	id := model.TaskID(fmt.Sprintf("t%d", i+1))
	d.w.mu.Lock()
	d.w.prs[prOf(i)] = forge.PR{Repo: repoAlpha, Number: prOf(i), Title: "feat: " + string(id), State: forge.StateOpen,
		Mergeable: forge.MergeableYes, HeadSHA: string(id) + "-0", HeadBranch: "feat/" + string(id), BaseBranch: baseMain,
		Checks: []forge.Check{{Name: "ci", State: forge.CheckPending, UpdatedAt: d.r.clk.Now()}}}
	d.w.mu.Unlock()
	d.tasks = append(d.tasks, id)
	d.r.addTask(ownerTask(id))
	return fmt.Sprintf("add %s #%d", id, prOf(i))
}

// orderResults are the result shapes a worker reports; done_pr is listed thrice so PRs reach the gate.
var orderResults = []model.ResultKind{model.ResultDonePR, model.ResultDonePR, model.ResultDonePR, model.ResultPushed,
	model.ResultCommitted, model.ResultIssue, model.ResultNothing, model.ResultBlocked}

// orderRefusals name the refusals of a report in the trace.
var orderRefusals = []error{report.ErrStaleRun, report.ErrResultStands, report.ErrCommitRefused, report.ErrToken,
	model.ErrInvalidResult}

// result reports a random result through the report service for any run so far, ended runs too; the latest run
// of an open task is picked four times as often.
func (d *orderDriver) result(x, y uint64) string {
	type pick struct {
		i   int
		run model.Run
	}
	var runs []pick
	for i, id := range d.tasks {
		all := d.r.runs(id)
		for _, run := range all {
			runs = append(runs, pick{i, run})
		}
		if len(all) > 0 && !d.r.task(id).State.Terminal() {
			for range 3 {
				runs = append(runs, pick{i, all[len(all)-1]})
			}
		}
	}
	if len(runs) == 0 {
		return "result: no run"
	}
	p := runs[x%uint64(len(runs))]
	kind := orderResults[y%uint64(len(orderResults))]
	res := model.Result{Kind: kind}
	switch kind {
	case model.ResultDonePR:
		res.PR = prOf(p.i)
	case model.ResultPushed, model.ResultCommitted:
		res.Branch = "feat/" + string(p.run.TaskID)
	case model.ResultIssue:
		res.Issue = 7
	case model.ResultNothing:
		res.Text = textNoTodo
	case model.ResultBlocked:
		res.Text, res.Reason = whichWay, model.ReasonNeedsDecision
	}
	err := d.rep.Report(d.r.t.Context(), p.run.ID, string(p.run.Token), res)
	return fmt.Sprintf("result %s %s: %s", p.run.ID, kind, outcome(err, orderRefusals))
}

// outcome names err in the trace: ok, the refusal it wraps, or its text.
func outcome(err error, refusals []error) string {
	if err == nil {
		return "ok"
	}
	for _, r := range refusals {
		if errors.Is(err, r) {
			return "refused (" + r.Error() + ")"
		}
	}
	return "error (" + err.Error() + ")"
}

// push moves an open PR to a new head with CI pending and no review.
func (d *orderDriver) push(x, _ uint64) string {
	open := d.openPRs()
	if len(open) == 0 {
		return "push: no open PR"
	}
	i := open[x%uint64(len(open))]
	d.heads++
	head := fmt.Sprintf("%s-%d", d.tasks[i], d.heads)
	d.w.edit(prOf(i), func(pr *forge.PR) {
		pr.HeadSHA = head
		pr.Checks = []forge.Check{{Name: "ci", State: forge.CheckPending, UpdatedAt: d.r.clk.Now()}}
	})
	return fmt.Sprintf("push #%d %s", prOf(i), head)
}

var orderCIStates = []forge.CheckState{forge.CheckSuccess, forge.CheckFailure, forge.CheckPending}

// ci posts a CI result on an open PR's head.
func (d *orderDriver) ci(x, y uint64) string {
	return d.check(x, "ci", orderCIStates[y%uint64(len(orderCIStates))])
}

var orderReviewStates = []forge.CheckState{forge.CheckSuccess, forge.CheckFailure}

// review posts a review verdict on an open PR's head.
func (d *orderDriver) review(x, y uint64) string {
	return d.check(x, gate.ReviewContext, orderReviewStates[y%uint64(len(orderReviewStates))])
}

func (d *orderDriver) check(x uint64, name string, state forge.CheckState) string {
	open := d.openPRs()
	if len(open) == 0 {
		return name + ": no open PR"
	}
	i := open[x%uint64(len(open))]
	d.w.edit(prOf(i), func(pr *forge.PR) { setCheck(pr, name, state, d.r.clk.Now()) })
	return fmt.Sprintf("%s #%d %s", name, prOf(i), state)
}

var orderAnswerRefusals = []error{owner.ErrStaleAnswer, owner.ErrDelivery}

// answer answers the newest open question of a task with a random option.
func (d *orderDriver) answer(x, y uint64) string {
	var asked []model.TaskID
	for _, id := range d.tasks {
		if _, err := d.r.st.OpenTaskQuestion(d.r.t.Context(), id); err == nil {
			asked = append(asked, id)
		} else if !errors.Is(err, store.ErrNotFound) {
			d.r.t.Fatal(err)
		}
	}
	if len(asked) == 0 {
		return "answer: no open question"
	}
	id := asked[x%uint64(len(asked))]
	q, err := d.r.st.OpenTaskQuestion(d.r.t.Context(), id)
	if err != nil {
		d.r.t.Fatal(err)
	}
	raw := "1"
	if len(q.Options) > 0 {
		raw = strconv.Itoa(1 + int(y%uint64(len(q.Options))))
	}
	_, err = d.svc.Answer(d.r.t.Context(), id, raw, owner.Ref{})
	return fmt.Sprintf("answer %s %s %s: %s", id, q.Kind, raw, outcome(err, orderAnswerRefusals))
}

// advance moves the clock by a random multiple of the reconcile interval.
func (d *orderDriver) advance(x, _ uint64) string {
	by := time.Duration(1+x%orderMaxAdvance) * ReconcileEvery
	d.r.clk.Advance(by)
	return "advance " + by.String()
}

// restart stops fanind and starts it again on the same store.
func (d *orderDriver) restart(_, _ uint64) string {
	d.r.stop()
	d.r.restartWith(func(*fakeRuntime) { d.svc = d.r.withOwner() })
	d.rep = report.New(d.r.st, d.r.clk, slog.New(slog.DiscardHandler))
	return "restart"
}

// judgeSeed fails a seed that broke an invariant unless known lists it, and a listed seed that no longer does.
func judgeSeed(known map[uint64]string, seed uint64, found []string) error {
	why, listed := known[seed]
	switch {
	case listed && len(found) == 0:
		return fmt.Errorf("seed %d passes now but knownFailing lists it (%s): remove it from the list", seed, why)
	case !listed && len(found) > 0:
		return fmt.Errorf("seed %d broke the scheduler invariants:\n%s", seed, strings.Join(found, "\n"))
	}
	return nil
}

// orderRun runs one seed and fails t with the seed and its trace when judgeSeed does.
func orderRun(t *testing.T, seed uint64, steps int) {
	d := runOrder(t, seed, steps, false)
	if err := judgeSeed(knownFailing, seed, d.violations()); err != nil {
		t.Error(err)
	}
}

// see SCENARIOS RP-8
func TestRandomOrder(t *testing.T) {
	parallel(t)
	seeds := orderSeeds()
	if *orderSeedFlag != "" {
		seed, err := strconv.ParseUint(*orderSeedFlag, 10, 64)
		if err != nil {
			t.Fatalf("-sched.seed=%q: %v; give a decimal seed", *orderSeedFlag, err)
		}
		seeds = []uint64{seed}
	}
	steps := orderLength()
	if *orderStepsFlag > 0 {
		steps = *orderStepsFlag
	}
	for _, seed := range seeds {
		t.Run(fmt.Sprintf("RP-8_seed_%d_holds_the_invariants", seed), func(t *testing.T) {
			orderRun(t, seed, steps)
		})
	}
}

// see SCENARIOS RP-8
func FuzzSchedOrder(f *testing.F) {
	seeds := orderSeeds()
	switch {
	case raceDetector:
		seeds = seeds[:orderRaceFuzzSeeds]
	case testing.CoverMode() != "":
		seeds = seeds[:orderCoverFuzzSeeds]
	}
	for _, seed := range seeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, seed uint64) {
		orderRun(t, seed, orderLength())
	})
}

// see SCENARIOS RP-9..RP-11
func TestRandomOrderDriver(t *testing.T) {
	parallel(t)
	t.Run("RP-9_a_dropped_stall_timer_fails_the_seed", func(t *testing.T) {
		d := runOrder(t, 1, 30, true)
		found := d.violations()
		if !slices.ContainsFunc(found, func(v string) bool { return strings.Contains(v, violationNoTimers) }) {
			t.Fatalf("violations = %q, want one naming %q", found, violationNoTimers)
		}
		if err := judgeSeed(map[uint64]string{}, 1, found); err == nil {
			t.Error("judgeSeed = nil, want the seed to fail")
		}
	})

	t.Run("RP-10_the_same_seed_yields_the_same_trace", func(t *testing.T) {
		first, second := runOrder(t, 7, orderLength(), false), runOrder(t, 7, orderLength(), false)
		if diff := cmp.Diff(first.trace, second.trace); diff != "" {
			t.Errorf("trace of the second run (-first +second):\n%s", diff)
		}
		if other := runOrder(t, 8, orderLength(), false); cmp.Equal(first.trace, other.trace) {
			t.Error("seeds 7 and 8 gave the same trace, want the seed to drive the order")
		}
	})

	t.Run("RP-48_stored_phase_always_equals_the_derived_one", func(t *testing.T) {
		d := runOrder(t, 7, orderLength(), false)
		if found := d.violations(); slices.ContainsFunc(found, func(v string) bool { return strings.Contains(v, "stored phase") }) {
			t.Fatalf("violations = %q, want none about the stored phase", found)
		}
		d.r.stop()
		d.r.phaseMu.Lock()
		seen := maps.Clone(d.r.phasesSeen)
		d.r.phaseMu.Unlock()
		if len(seen) < 3 || seen[""] > 0 {
			t.Fatalf("phases compared = %v, want at least 3 phases and no task without one", seen)
		}
		// A phase the store wrote but DerivePhase would not give is reported.
		d.r.st.SetPhaser(fixedPhaser(model.PhaseDone))
		if err := d.r.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "phase-odd", Project: projAlpha, Title: "t", Shape: model.ShapePR})
		}); err != nil {
			t.Fatal(err)
		}
		var got []string
		d.r.onViolation = func(v string) { got = append(got, v) }
		d.r.checkPhases(t.Context())
		want := []string{`task phase-odd (queued): stored phase "done", derived "queued"`}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("violations of a wrong stored phase (-want +got):\n%s", diff)
		}
	})

	t.Run("RP-11_a_known_failing_seed_that_passes_fails_the_test", func(t *testing.T) {
		known := map[uint64]string{3: "a second result after a restart"}
		if err := judgeSeed(known, 3, nil); err == nil || !strings.Contains(err.Error(), "remove it") {
			t.Errorf("judgeSeed of a passing listed seed = %v, want an error to remove it", err)
		}
		if err := judgeSeed(known, 3, []string{violationNoRun}); err != nil {
			t.Errorf("judgeSeed of a failing listed seed = %v, want nil", err)
		}
		for seed, why := range knownFailing {
			if why == "" {
				t.Errorf("knownFailing seed %d has no reason", seed)
			}
		}
	})
}
