package gate_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	faninreview "github.com/polandy/fanin/internal/review"
)

// The check names and the word the phase tests use.
const (
	chkTest    = "test"
	chkE2E     = "e2e"
	chkLint    = "lint"
	chkRender  = "render"
	wordFixing = "Being fixed"
)

var phaseNow = time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

// mergingFacts is a green, reviewed head that merges now: the lowest row of the precedence table.
func mergingFacts() gate.Facts {
	return gate.Facts{PR: number, Read: true, Now: phaseNow, Turn: model.GateTurnMerging,
		Reading: model.GateReading{Head: headSHA, BaseBranch: base, Base: model.GateBaseUpToDate, CI: model.GateCIGreen,
			Green: 3, Total: 3, Review: model.GateReviewReady}}
}

// phaseRows sets the fact of each phase on top of facts, in precedence order (SCENARIOS GH-85).
var phaseRows = []struct {
	phase model.GatePhase
	set   func(f *gate.Facts)
}{
	{model.GatePhaseUndriven, func(f *gate.Facts) { f.Undriven = "a reported run nobody took" }},
	{model.GatePhaseGo, func(f *gate.Facts) { f.Go = true }},
	{model.GatePhaseUnreadable, func(f *gate.Facts) {
		f.Reading = gate.UnreadableReading(f.Reading, errors.New("forge 502"))
	}},
	{model.GatePhaseFixing, func(f *gate.Facts) { f.Reading.CI, f.Reading.Failed = model.GateCIRed, []string{chkTest} }},
	{model.GatePhaseCatchUp, func(f *gate.Facts) { f.Reading.Base, f.Reading.Behind = model.GateBaseBehind, 3 }},
	{model.GatePhaseCI, func(f *gate.Facts) { f.Reading.CI, f.Reading.Open = model.GateCIRunning, []string{chkE2E} }},
	{model.GatePhaseReview, func(f *gate.Facts) { f.Reading.Review = model.GateReviewRuns }},
	{model.GatePhaseHeld, func(f *gate.Facts) { f.Held = "release hold" }},
	{model.GatePhaseTurn, func(f *gate.Facts) { f.Turn, f.Position, f.Ahead = model.GateTurnQueued, 2, "t-1" }},
	{model.GatePhaseMerging, func(*gate.Facts) {}},
}

// see SCENARIOS GH-85
// TestGH85PhaseRows checks one row of the precedence table at a time.
func TestGH85PhaseRows(t *testing.T) {
	if len(phaseRows) != len(model.AllGatePhases) {
		t.Fatalf("%d rows for %d phases", len(phaseRows), len(model.AllGatePhases))
	}
	for i, row := range phaseRows {
		t.Run(string(row.phase), func(t *testing.T) {
			if row.phase != model.AllGatePhases[i] {
				t.Fatalf("row %d is %s, precedence says %s", i, row.phase, model.AllGatePhases[i])
			}
			f := mergingFacts()
			row.set(&f)
			if got := gate.PhaseOf(f); got != row.phase {
				t.Errorf("PhaseOf = %s, want %s", got, row.phase)
			}
		})
	}
}

// see SCENARIOS GH-85
// TestGH85PhaseNeighbours checks every pair of neighbouring rows: the higher one wins, whichever is set first.
func TestGH85PhaseNeighbours(t *testing.T) {
	for i := 0; i+1 < len(phaseRows); i++ {
		hi, lo := phaseRows[i], phaseRows[i+1]
		t.Run(string(hi.phase)+"_over_"+string(lo.phase), func(t *testing.T) {
			for _, order := range [][2]func(*gate.Facts){{hi.set, lo.set}, {lo.set, hi.set}} {
				f := mergingFacts()
				order[0](&f)
				order[1](&f)
				if got := gate.PhaseOf(f); got != hi.phase {
					t.Errorf("PhaseOf = %s, want %s", got, hi.phase)
				}
			}
		})
	}
}

// see SCENARIOS GH-85
// TestGH85CIAndReviewInParallel: a review that runs while CI still runs is the phase "CI runs".
func TestGH85CIAndReviewInParallel(t *testing.T) {
	f := mergingFacts()
	f.Reading.CI, f.Reading.Open, f.Reading.Review = model.GateCIRunning, []string{chkTest}, model.GateReviewRuns
	if got := gate.PhaseOf(f); got != model.GatePhaseCI {
		t.Errorf("PhaseOf = %s, want %s", got, model.GatePhaseCI)
	}
}

// see SCENARIOS GH-85
// TestGH85FixingCauses: a conflict and a review that is not ready are fixed by the worker as a CI red is.
func TestGH85FixingCauses(t *testing.T) {
	for name, set := range map[string]func(*model.GateReading){
		string(model.GateBaseConflict): func(r *model.GateReading) { r.Base = model.GateBaseConflict },
		"not ready":                    func(r *model.GateReading) { r.Review = model.GateReviewNotReady },
	} {
		t.Run(name, func(t *testing.T) {
			f := mergingFacts()
			set(&f.Reading)
			v := gate.ViewOf(f)
			if v.Phase != model.GatePhaseFixing || v.WaitsOn != gate.WaitsOnWorker {
				t.Errorf("view = %+v, want being fixed by the worker", v)
			}
		})
	}
}

// see SCENARIOS GH-88
// TestGH88UnreadableNeverGreen: an unreadable forge answer or a missing reading is the phase unreadable, whatever
// else holds below it, and the sentence names the cause.
func TestGH88UnreadableNeverGreen(t *testing.T) {
	f := mergingFacts()
	f.Reading = gate.UnreadableReading(f.Reading, errors.New("gate: unreadable: PR acme/widget#42: 502"))
	v := gate.ViewOf(f)
	want := gate.View{Phase: model.GatePhaseUnreadable, Word: "Gate unreadable", WaitsOn: gate.WaitsOnForge,
		Sentence: "The gate of #42 could not be read: gate: unreadable: PR acme/widget#42: 502."}
	if diff := cmp.Diff(want, v); diff != "" {
		t.Errorf("view (-want +got):\n%s", diff)
	}
	if r := f.Reading; r.CI != model.GateCIUnknown || r.Review != model.GateReviewUnknown ||
		r.Base != model.GateBaseUnknown || r.Head != headSHA {
		t.Errorf("reading = %+v, want every condition unknown on the head before", r)
	}
	missing := gate.Facts{PR: number, Turn: model.GateTurnMerging}
	if v := gate.ViewOf(missing); v.Phase != model.GatePhaseUnreadable ||
		v.Sentence != "The gate of #42 has not been read yet." {
		t.Errorf("view without a reading = %+v", v)
	}
	noCI := mergingFacts()
	noCI.Reading.CI = model.GateCIUnknown
	if v := gate.ViewOf(noCI); v.Phase != model.GatePhaseUnreadable || v.Sentence !=
		"The CI state of abc123d on #42 is unreadable." {
		t.Errorf("view with an unknown CI = %+v", v)
	}
}

// see SCENARIOS GH-89
// TestGH89ReviewUnknown: a fanin/review status of no known state is the condition unknown, never ready.
func TestGH89ReviewUnknown(t *testing.T) {
	pr := forge.PR{HeadSHA: headSHA, Mergeable: forge.MergeableYes, Checks: []forge.Check{
		{Name: chkTest, State: forge.CheckSuccess},
		{Name: gate.ReviewContext, State: forge.CheckCancelled},
	}}
	r := gate.NewReading(pr, gate.Result{Verdict: gate.Red, Cause: gate.CauseReview}, base, false, false)
	if r.Review != model.GateReviewUnknown {
		t.Fatalf("review = %s, want %s", r.Review, model.GateReviewUnknown)
	}
	f := mergingFacts()
	f.Reading = r
	v := gate.ViewOf(f)
	if v.Phase != model.GatePhaseUnreadable || v.Sentence != "The review state of abc123d on #42 is unreadable." {
		t.Errorf("view = %+v, want the phase unreadable naming the review", v)
	}
}

// see SCENARIOS GH-84
// TestGH84NewReading derives the four conditions from one read.
func TestGH84NewReading(t *testing.T) {
	started := phaseNow.Add(-7 * time.Minute)
	cases := []struct {
		name       string
		pr         forge.PR
		res        gate.Result
		reviewing  bool
		catchingUp bool
		want       model.GateReading
	}{
		{name: "checks running", pr: forge.PR{HeadSHA: headSHA, Mergeable: forge.MergeableYes, Checks: []forge.Check{
			{Name: chkLint, State: forge.CheckSuccess},
			{Name: chkTest, State: forge.CheckPending, UpdatedAt: started},
			{Name: chkE2E, State: forge.CheckPending, UpdatedAt: started.Add(time.Minute)},
		}}, res: gate.Result{Verdict: gate.Pending, Unposted: []string{chkRender}},
			want: model.GateReading{Head: headSHA, BaseBranch: base, Base: model.GateBaseUpToDate, CI: model.GateCIRunning,
				Green: 1, Total: 4, Open: []string{chkTest, chkE2E, chkRender}, Running: 2, CIStarted: started,
				Review: model.GateReviewNone}},
		{name: "red and conflict", pr: forge.PR{HeadSHA: headSHA, Mergeable: forge.MergeableConflicted,
			Checks: []forge.Check{{Name: chkTest, State: forge.CheckFailure},
				{Name: gate.ReviewContext, State: forge.CheckFailure}}},
			res: gate.Result{Verdict: gate.Red, Cause: gate.CauseConflict},
			want: model.GateReading{Head: headSHA, BaseBranch: base, Base: model.GateBaseConflict, CI: model.GateCIRed,
				Total: 1, Failed: []string{chkTest}, Review: model.GateReviewNotReady}},
		{name: "sticky red", pr: forge.PR{HeadSHA: headSHA, Mergeable: forge.MergeableYes,
			Checks: []forge.Check{{Name: chkTest, State: forge.CheckSuccess}}},
			res: gate.Result{Verdict: gate.Red, Cause: gate.CauseCI, Failed: []string{chkTest}},
			want: model.GateReading{Head: headSHA, BaseBranch: base, Base: model.GateBaseUpToDate, CI: model.GateCIRed,
				Green: 1, Total: 1, Failed: []string{chkTest}, Review: model.GateReviewNone}},
		{name: "behind with review run", pr: forge.PR{HeadSHA: headSHA, Mergeable: forge.MergeableYes,
			Checks: []forge.Check{{Name: chkTest, State: forge.CheckSuccess}}},
			res:       gate.Result{Verdict: gate.Red, Cause: gate.CauseBehind, Behind: 3},
			reviewing: true,
			want: model.GateReading{Head: headSHA, BaseBranch: base, Base: model.GateBaseBehind, Behind: 3,
				CI: model.GateCIGreen, Green: 1, Total: 1, Review: model.GateReviewRuns}},
		{name: "catching up, verify to come", pr: forge.PR{HeadSHA: headSHA, Mergeable: forge.MergeableUnknown,
			Checks: []forge.Check{{Name: chkTest, State: forge.CheckSuccess},
				{Name: gate.ReviewContext, State: forge.CheckPending}}},
			res:        gate.Result{Verdict: gate.Red, Cause: gate.CauseNoVerify},
			catchingUp: true,
			want: model.GateReading{Head: headSHA, BaseBranch: base, Base: model.GateBaseBehind, CI: model.GateCIRunning,
				Green: 1, Total: 1, Open: []string{gate.VerifyContext}, Review: model.GateReviewRuns}},
		{name: "no checks, adopted", pr: forge.PR{Mergeable: forge.MergeableYes, Checks: []forge.Check{
			{Name: gate.ReviewContext, State: forge.CheckSuccess, Description: faninreview.SkipText}}},
			res: gate.Result{Verdict: gate.Green, Head: headSHA},
			want: model.GateReading{Head: headSHA, BaseBranch: base, Base: model.GateBaseUpToDate, CI: model.GateCINone,
				Review: model.GateReviewAdopted}},
		{name: "ready", pr: forge.PR{HeadSHA: headSHA, Mergeable: forge.MergeableYes, Checks: []forge.Check{
			{Name: chkTest, State: forge.CheckSkipped},
			{Name: gate.ReviewContext, State: forge.CheckFailure, UpdatedAt: started},
			{Name: gate.ReviewContext, State: forge.CheckSuccess, Description: faninreview.DescriptionReady, UpdatedAt: phaseNow},
			{Name: gate.ReviewContext, State: forge.CheckPending, Expected: true}}},
			res: gate.Result{Verdict: gate.Green, Head: headSHA},
			want: model.GateReading{Head: headSHA, BaseBranch: base, Base: model.GateBaseUpToDate, CI: model.GateCIGreen,
				Green: 1, Total: 1, Review: model.GateReviewReady}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := gate.NewReading(c.pr, c.res, base, c.reviewing, c.catchingUp)
			if diff := cmp.Diff(c.want, got); diff != "" {
				t.Errorf("reading (-want +got):\n%s", diff)
			}
		})
	}
}

// see SCENARIOS GH-84
// TestGH84ReviewAdopted: each ready text internal/review posts without a review run of the head reads as adopted.
func TestGH84ReviewAdopted(t *testing.T) {
	for _, desc := range []string{faninreview.SkipText, faninreview.AcceptText, faninreview.BaseMergeText("0123456789abcdef")} {
		if !gate.ReviewAdopted(desc) {
			t.Errorf("ReviewAdopted(%q) = false", desc)
		}
	}
	if gate.ReviewAdopted("ready: 3 findings, none blocking") {
		t.Error("a reviewed head reads as adopted")
	}
}

// see SCENARIOS GH-84
// TestGH84Sentences checks the word, sentence and party of each phase.
func TestGH84Sentences(t *testing.T) {
	cases := []struct {
		name     string
		set      func(f *gate.Facts)
		word     string
		sentence string
		waitsOn  string
	}{
		{"undriven", phaseRows[0].set, "Nothing drives this", "Nothing drives this task: a reported run nobody took.",
			gate.WaitsOnOwner},
		{"go", phaseRows[1].set, "Waits for your go", "Green on abc123d; it merges on your go.", gate.WaitsOnOwner},
		{"question", func(f *gate.Facts) { f.Question = "Merge the release?" }, "Waits for your go",
			"Waits for your answer: Merge the release?", gate.WaitsOnOwner},
		{"ci red", func(f *gate.Facts) {
			f.Reading.CI, f.Reading.Failed = model.GateCIRed, []string{chkTest, chkE2E, chkLint, chkRender}
		}, wordFixing, "CI is red on abc123d: test, e2e, lint and 1 more failed. The worker fixes it.",
			gate.WaitsOnWorker},
		{"conflict", func(f *gate.Facts) { f.Reading.Base = model.GateBaseConflict }, wordFixing,
			"abc123d conflicts with main. The worker resolves it.", gate.WaitsOnWorker},
		{"not ready", func(f *gate.Facts) { f.Reading.Review = model.GateReviewNotReady }, wordFixing,
			"The review of abc123d is not ready. The worker fixes the findings.", gate.WaitsOnWorker},
		{"behind", phaseRows[4].set, "Catching up with main",
			"abc123d is 3 commits behind main; fanin merges main into the branch.", gate.WaitsOnFanin},
		{"behind unknown", func(f *gate.Facts) { f.Reading.Base = model.GateBaseBehind }, "Catching up with main",
			"abc123d is behind main; fanin merges main into the branch.", gate.WaitsOnFanin},
		{"ci none done", func(f *gate.Facts) {
			f.Reading.CI, f.Reading.Green, f.Reading.Total, f.Reading.Open = model.GateCIRunning, 0, 1, []string{chkTest}
		}, "CI runs", "CI runs on abc123d: test is not done yet.", gate.WaitsOnCI},
		{"review", phaseRows[6].set, "Review runs", "Review runs on abc123d; CI is green (3 of 3).", gate.WaitsOnReview},
		{"review next", func(f *gate.Facts) { f.Reading.Review, f.Reading.Total = model.GateReviewNone, 0 }, "Review runs",
			"CI is green on abc123d; the review starts next.", gate.WaitsOnReview},
		{"held", phaseRows[7].set, "Held", "Green on abc123d, but a hold stops the merge: release hold.", gate.WaitsOnHold},
		{"turn", phaseRows[8].set, "Waits for merge turn", "Green on abc123d; place 2 in the merge line, t-1 merges first.",
			gate.WaitsOnTurn},
		{"merging", phaseRows[9].set, "Merging", "fanin merges #42 at abc123d.", gate.WaitsOnFanin},
		{"next", func(f *gate.Facts) { f.Turn = model.GateTurnNext }, "Merging", "Green on abc123d; fanin merges it next.",
			gate.WaitsOnFanin},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := mergingFacts()
			c.set(&f)
			v := gate.ViewOf(f)
			if v.Word != c.word || v.Sentence != c.sentence || v.WaitsOn != c.waitsOn {
				t.Errorf("view = %q / %q / %q, want %q / %q / %q", v.Word, v.Sentence, v.WaitsOn, c.word, c.sentence,
					c.waitsOn)
			}
			if gate.Word(v.Phase) != v.Word {
				t.Errorf("Word(%s) = %q, view says %q", v.Phase, gate.Word(v.Phase), v.Word)
			}
		})
	}
}

// see SCENARIOS GH-84
// TestGH84Since: the phase starts at the fact that set it, else at the stored phase's start.
func TestGH84Since(t *testing.T) {
	at := func(m int) time.Time { return phaseNow.Add(-time.Duration(m) * time.Minute) }
	f := mergingFacts()
	f.ReadSince, f.UndrivenSince, f.GoSince, f.HeldSince, f.TurnSince = at(1), at(2), at(3), at(4), at(5)
	want := map[model.GatePhase]time.Time{model.GatePhaseUndriven: at(2), model.GatePhaseGo: at(3),
		model.GatePhaseHeld: at(4), model.GatePhaseTurn: at(5), model.GatePhaseCI: at(1), model.GatePhaseMerging: at(1)}
	for _, row := range phaseRows {
		w, ok := want[row.phase]
		if !ok {
			continue
		}
		g := f
		row.set(&g)
		if v := gate.ViewOf(g); !v.Since.Equal(w) {
			t.Errorf("%s since %s, want %s", row.phase, v.Since, w)
		}
	}
}

// see SCENARIOS GH-90
// TestGH90ETA: CI with history names the usual time and what is left; without history there is no ETA.
func TestGH90ETA(t *testing.T) {
	running := func() gate.Facts {
		f := mergingFacts()
		f.Reading.CI, f.Reading.Green, f.Reading.Total = model.GateCIRunning, 9, 12
		f.Reading.Open = []string{chkTest, chkE2E}
		f.Reading.CIStarted = phaseNow.Add(-7 * time.Minute)
		return f
	}
	f := running()
	f.Usual = 13 * time.Minute
	v := gate.ViewOf(f)
	if want := "CI runs on abc123d: 9 of 12 green, test and e2e still running. Usually green after 13 min, about 6 min left."; v.Sentence != want {
		t.Errorf("sentence = %q, want %q", v.Sentence, want)
	}
	if want := phaseNow.Add(6 * time.Minute); !v.ETA.Equal(want) {
		t.Errorf("ETA = %s, want %s", v.ETA, want)
	}
	none := running()
	if v := gate.ViewOf(none); !v.ETA.IsZero() || v.Sentence != "CI runs on abc123d: 9 of 12 green, test and e2e still running." {
		t.Errorf("without history: ETA %s, sentence %q", v.ETA, v.Sentence)
	}
	unstarted := running()
	unstarted.Usual, unstarted.Reading.CIStarted = 13*time.Minute, time.Time{}
	if v := gate.ViewOf(unstarted); !v.ETA.IsZero() {
		t.Errorf("without a start: ETA %s", v.ETA)
	}
	late := running()
	late.Usual = 5 * time.Minute
	if v := gate.ViewOf(late); !v.ETA.IsZero() ||
		v.Sentence != "CI runs on abc123d: 9 of 12 green, test and e2e still running. Usually green after 5 min; this run takes longer." {
		t.Errorf("past the usual time: ETA %s, sentence %q", v.ETA, v.Sentence)
	}
}

// see SCENARIOS GH-88
// TestGH88UnreadableWithoutError names a failed read that carried no error.
func TestGH88UnreadableWithoutError(t *testing.T) {
	if r := gate.UnreadableReading(model.GateReading{}, nil); r.Error != "no answer" || !r.Unreadable {
		t.Errorf("reading = %+v", r)
	}
}

// see SCENARIOS GH-90
// TestGH90Usual is the median of at least three green heads, else no history.
func TestGH90Usual(t *testing.T) {
	m := time.Minute
	cases := []struct {
		spans []time.Duration
		want  time.Duration
	}{
		{nil, 0},
		{[]time.Duration{5 * m, 7 * m}, 0},
		{[]time.Duration{20 * m, 5 * m, 13 * m}, 13 * m},
		{[]time.Duration{20 * m, 5 * m, 13 * m, 14 * m}, 14 * m},
	}
	for _, c := range cases {
		if got := gate.Usual(c.spans); got != c.want {
			t.Errorf("Usual(%v) = %s, want %s", c.spans, got, c.want)
		}
	}
}
