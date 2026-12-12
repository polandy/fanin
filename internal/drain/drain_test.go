package drain_test

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/drain"
)

// see SCENARIOS RP-20: the switch is one-way, a stop also drains, verify runs are counted until they end.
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

// see SCENARIOS DP-13
func TestCancel(t *testing.T) {
	t.Run("DP-13_cancel_ends_drain_and_a_later_drain_starts_again", func(t *testing.T) {
		s := drain.New()
		s.Start()
		was, err := s.Cancel()
		if err != nil || !was || s.On() {
			t.Fatalf("Cancel = %v, %v, On = %v; want true, nil, false", was, err, s.On())
		}
		if _, err := s.BeginVerify("r1"); err != nil {
			t.Errorf("BeginVerify after a cancel = %v, want nil", err)
		}
		if !s.Start() || !s.On() {
			t.Error("Start after a cancel did not drain again")
		}
	})
	t.Run("DP-13_cancel_without_a_drain_is_a_no_op", func(t *testing.T) {
		s := drain.New()
		was, err := s.Cancel()
		if err != nil || was || s.On() {
			t.Fatalf("Cancel = %v, %v, On = %v; want false, nil, false", was, err, s.On())
		}
		var nilState *drain.State
		if was, err := nilState.Cancel(); err != nil || was {
			t.Errorf("nil Cancel = %v, %v; want false, nil", was, err)
		}
	})
	t.Run("DP-13_a_stop_cannot_be_canceled", func(t *testing.T) {
		s := drain.New()
		s.Stop()
		if _, err := s.Cancel(); !errors.Is(err, drain.ErrStopping) || !s.On() {
			t.Errorf("Cancel after Stop = %v, On = %v; want drain.ErrStopping, true", err, s.On())
		}
	})
	t.Run("DP-13_cancel_wakes_a_watcher_of_Resumed", func(t *testing.T) {
		s := drain.New()
		s.Start()
		resumed := s.Resumed()
		if _, err := s.Cancel(); err != nil {
			t.Fatal(err)
		}
		<-resumed
		select {
		case <-s.Resumed():
			t.Error("Resumed is still closed after the cancel; want a fresh channel")
		default:
		}
	})
}
