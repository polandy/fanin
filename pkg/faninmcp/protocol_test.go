package faninmcp

import "testing"

func TestRH41ProtocolBounds(t *testing.T) {
	if 1 > MinProtocol || MinProtocol > Protocol {
		t.Errorf("protocol bounds: want 1 <= MinProtocol (%d) <= Protocol (%d)", MinProtocol, Protocol)
	}
}

// The load in the probe answer (LD-5) and updated in the push answer (RH-43) raised the number without breaking an
// older host; the fanind pick in the ask answer (SC-56) did too, as did further on reserve (CH-103), the note on
// verify, push and guard answers (SC-57), the owner's go in that note (GD-17), the hook's directory in a
// permission event (PM-12), the unasked hook event (PM-20) and the missing decisions in the push answer (AW-73).
func TestLD5RH43RaisedTheProtocolOnly(t *testing.T) {
	if Protocol != 10 || MinProtocol != 1 {
		t.Errorf("Protocol = %d, MinProtocol = %d, want 10 and 1", Protocol, MinProtocol)
	}
}
