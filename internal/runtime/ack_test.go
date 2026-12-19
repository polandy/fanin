package runtime_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// fakeAcks is the store's newest liveness beat of a run, as the test sets it.
type fakeAcks struct {
	mu    sync.Mutex
	at    time.Time
	ok    bool
	err   error
	reads int
}

func (f *fakeAcks) LastSeen(_ context.Context, _ model.RunID, _ ...model.TelemetryKind) (time.Time, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.at, f.ok, f.err
}

var (
	discard = slog.New(slog.DiscardHandler)
	ackT0   = time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	ackWait = runtime.DefaultAckWait
	ackRun  = runtime.RunHandle{RunID: "T-1-run-1", Agent: "proj-1"}
)

// ackRig is one AckCheck with the runtime's record of fanin's pastes into one agent: n pastes, the last at at.
type ackRig struct {
	acks *fakeAcks
	c    *runtime.AckCheck
	n    int
	at   time.Time
	now  time.Time
	fail error
}

// newAckRig has one paste at ackT0; the run's newest beat is at beat, none when ok is false.
func newAckRig(beat time.Time, ok bool) *ackRig {
	acks := &fakeAcks{at: beat, ok: ok}
	return &ackRig{acks: acks, c: &runtime.AckCheck{Acks: acks, Wait: ackWait}, n: 1, at: ackT0}
}

func (r *ackRig) sent() (int, time.Time) { return r.n, r.at }

func (r *ackRig) resend(context.Context) error {
	if r.fail != nil {
		return r.fail
	}
	r.n, r.at = r.n+1, r.now
	return nil
}

// look runs the check d after ackT0 and reports whether it escalated.
func (r *ackRig) look(d time.Duration) bool {
	r.now = ackT0.Add(d)
	return r.c.Look(context.Background(), ackRun, r.now, r.sent, r.resend, discard)
}

// quiet checks that no look at ds escalates.
func (r *ackRig) quiet(t *testing.T, ds ...time.Duration) {
	t.Helper()
	for _, d := range ds {
		if r.look(d) {
			t.Fatalf("escalated at +%s", d)
		}
	}
}

func (r *ackRig) wantSends(t *testing.T, n int) {
	t.Helper()
	if r.n != n {
		t.Errorf("sends = %d, want %d", r.n, n)
	}
}

func TestAW62ABeatAfterTheSendAcknowledgesIt(t *testing.T) {
	r := newAckRig(ackT0.Add(-time.Hour), true)
	r.quiet(t, 0)
	r.acks.at = ackT0.Add(time.Second)
	r.quiet(t, ackWait, 2*ackWait, 3*ackWait)
	r.wantSends(t, 1)
}

func TestAW62UnacknowledgedIsReSentOnceThenAcknowledged(t *testing.T) {
	r := newAckRig(ackT0.Add(-time.Hour), true)
	r.quiet(t, 0, ackWait-time.Second)
	r.wantSends(t, 1)
	r.quiet(t, ackWait)
	r.wantSends(t, 2)
	r.acks.at = ackT0.Add(ackWait + time.Second)
	r.quiet(t, 3*ackWait)
	r.wantSends(t, 2)
}

func TestAW62UnacknowledgedTwiceEscalatesOnce(t *testing.T) {
	r := newAckRig(ackT0.Add(-time.Hour), true)
	r.quiet(t, 0, ackWait, 2*ackWait-time.Second)
	if !r.look(2 * ackWait) {
		t.Fatal("no escalation after the re-send's window")
	}
	r.quiet(t, 4*ackWait)
	r.wantSends(t, 2)
}

func TestAW62ANewMessageAfterAnEscalationIsCheckedAgain(t *testing.T) {
	r := newAckRig(ackT0.Add(-time.Hour), true)
	r.quiet(t, 0, ackWait)
	r.look(2 * ackWait)
	r.n, r.at = 3, ackT0.Add(3*ackWait)
	r.quiet(t, 3*ackWait, 4*ackWait)
	r.wantSends(t, 4)
}

func TestAW62ARunThatNeverBeatIsNotChecked(t *testing.T) {
	r := newAckRig(time.Time{}, false)
	r.quiet(t, 0, ackWait, 2*ackWait, 5*ackWait)
	r.wantSends(t, 1)
}

func TestAW62AnUnreadableBeatIsNoVerdict(t *testing.T) {
	r := newAckRig(ackT0.Add(-time.Hour), true)
	r.acks.err = errors.New("database is locked")
	r.quiet(t, 0, ackWait, 2*ackWait, 3*ackWait)
	r.wantSends(t, 1)
	r.acks.err = nil
	r.quiet(t, 3*ackWait)
	r.wantSends(t, 2)
}

func TestAW62AFailedReSendEscalatesAtOnce(t *testing.T) {
	r := newAckRig(ackT0.Add(-time.Hour), true)
	r.fail = runtime.ErrPromptRefused
	r.quiet(t, 0)
	if !r.look(ackWait) {
		t.Fatal("a failed re-send did not escalate")
	}
	r.quiet(t, 3*ackWait)
}

func TestAW62NoReaderChecksNothing(t *testing.T) {
	r := newAckRig(ackT0.Add(-time.Hour), true)
	r.c = &runtime.AckCheck{Wait: ackWait}
	r.quiet(t, 0, 3*ackWait)
	r.wantSends(t, 1)
}

func TestAW62NothingSentReadsNoBeat(t *testing.T) {
	r := newAckRig(ackT0.Add(-time.Hour), true)
	r.n = 0
	r.quiet(t, 3*ackWait)
	if r.acks.reads != 0 {
		t.Errorf("beat reads = %d, want none before anything was sent", r.acks.reads)
	}
}
