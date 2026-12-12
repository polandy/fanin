package clock_test

import (
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
)

var start = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func TestManualAfterFiresOnlyOnAdvance(t *testing.T) {
	c := clock.NewManual(start)
	ch := c.After(time.Minute)

	c.Advance(59 * time.Second)
	select {
	case <-ch:
		t.Fatal("After fired before its duration elapsed")
	default:
	}

	c.Advance(time.Second)
	select {
	case got := <-ch:
		if want := start.Add(time.Minute); !got.Equal(want) {
			t.Errorf("fired with %v, want %v", got, want)
		}
	default:
		t.Fatal("After did not fire once its duration elapsed")
	}
}

func TestManualAdvanceFiresInDeadlineOrder(t *testing.T) {
	c := clock.NewManual(start)
	late := c.After(2 * time.Second)
	early := c.After(time.Second)

	c.Advance(time.Hour)
	if got := <-early; !got.Equal(start.Add(time.Second)) {
		t.Errorf("early fired with %v", got)
	}
	if got := <-late; !got.Equal(start.Add(2 * time.Second)) {
		t.Errorf("late fired with %v", got)
	}
}

func TestManualNowAndNonPositiveAfter(t *testing.T) {
	c := clock.NewManual(start)
	if !c.Now().Equal(start) {
		t.Fatalf("Now = %v, want %v", c.Now(), start)
	}
	select {
	case <-c.After(0):
	default:
		t.Fatal("After(0) must fire immediately")
	}
	c.Advance(time.Second)
	if want := start.Add(time.Second); !c.Now().Equal(want) {
		t.Errorf("Now = %v, want %v", c.Now(), want)
	}
}

func TestManualPending(t *testing.T) {
	c := clock.NewManual(start)
	c.After(time.Second)
	if got := c.Pending(); got != 1 {
		t.Fatalf("Pending = %d, want 1", got)
	}
	c.Advance(time.Second)
	if got := c.Pending(); got != 0 {
		t.Fatalf("Pending = %d, want 0", got)
	}
}

func TestRealAfterFires(t *testing.T) {
	var c clock.Clock = clock.Real{}
	if c.Now().IsZero() {
		t.Fatal("Real.Now is zero")
	}
	<-c.After(0)
	<-c.At(c.Now())
}

// see SCENARIOS WD-8
func TestManualAt(t *testing.T) {
	for _, tc := range []struct {
		name    string
		at      time.Time
		advance time.Duration
		fired   bool
	}{
		{"past fires at once", start.Add(-time.Minute), 0, true},
		{"now fires at once", start, 0, true},
		{"later waits", start.Add(time.Minute), 59 * time.Second, false},
		{"later fires on the advance that reaches it", start.Add(time.Minute), time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := clock.NewManual(start)
			ch := c.At(tc.at)
			c.Advance(tc.advance)
			select {
			case got := <-ch:
				if !tc.fired {
					t.Fatalf("At(%v) fired with %v at %v, want no fire", tc.at, got, c.Now())
				}
				if want := tc.at; want.After(start) && !got.Equal(want) {
					t.Errorf("At(%v) fired with %v, want its deadline", tc.at, got)
				}
			default:
				if tc.fired {
					t.Fatalf("At(%v) did not fire at %v", tc.at, c.Now())
				}
			}
		})
	}
}
