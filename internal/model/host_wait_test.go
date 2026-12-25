package model

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

// see SCENARIOS LD-17: the kind says whether a host that is not up is a cause.
func TestLD17HostSkip(t *testing.T) {
	const text = "waits: host A is full (6 of 6 workers)."
	for want, w := range map[WaitKind]HostWait{
		WaitHostFull: {Short: "host A is full", Text: text},
		WaitHost:     {NotUp: true, Short: "host B unreachable", Text: text},
	} {
		sk, ok := skipOf(LivenessInput{HostWaits: map[TaskID]HostWait{"t1": w}}, Task{ID: "t1"})
		if !ok || !cmp.Equal(sk, HostSkip("t1", w)) {
			t.Fatalf("skip = %+v, %v; want that of %+v", sk, ok, w)
		}
		got := skipWaiting(sk, WaitInput{})
		if got.Kind != want || got.Short != w.Short || got.Text != text || sk.WaitClass() != WaitPlanned || sk.Action == "" {
			t.Errorf("waiting = %+v of %+v, want %s with its texts", got, sk, want)
		}
	}
	if got := HostState("new").Words(); got != "is new" {
		t.Errorf("words of a state without any = %q", got)
	}
}
