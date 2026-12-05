package drain_test

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/drain"
)

// see SCENARIOS RP-12: the switch is one-way, a stop also drains, verify runs are counted until they end.
func TestState(t *testing.T) {
	s := drain.New()
	if s.On() {
		t.Fatal("a new State drains")
	}
	end, err := s.BeginVerify("r2")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.VerifyIdle():
		t.Fatal("idle with a verify in flight")
	default:
	}
	if !s.Start() || s.Start() || !s.On() {
		t.Fatal("Start is not one-way")
	}
	if _, err := s.BeginVerify("r3"); !errors.Is(err, drain.ErrDraining) {
		t.Errorf("BeginVerify in drain = %v, want ErrDraining", err)
	}
	if diff := cmp.Diff([]string{"r2"}, s.Verifying()); diff != "" {
		t.Errorf("Verifying (-want +got):\n%s", diff)
	}
	end()
	end()
	<-s.VerifyIdle()
	if got := s.Verifying(); len(got) != 0 {
		t.Errorf("Verifying after end = %v", got)
	}
	select {
	case <-s.Stopping():
		t.Fatal("stopping before Stop")
	default:
	}
	s.Stop()
	<-s.Stopping()

	stop := drain.New()
	stop.Stop()
	<-stop.Started()
	var none *drain.State
	if none.On() || none.Start() || len(none.Verifying()) != 0 {
		t.Error("a nil State drains")
	}
	none.Stop()
	<-none.VerifyIdle()
}
