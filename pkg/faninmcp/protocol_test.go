package faninmcp

import "testing"

func TestRH41ProtocolBounds(t *testing.T) {
	if 1 > MinProtocol || MinProtocol > Protocol {
		t.Errorf("protocol bounds: want 1 <= MinProtocol (%d) <= Protocol (%d)", MinProtocol, Protocol)
	}
}

// Every raise of the number kept the older host served: the load in the probe answer (LD-5) and the updated in the
// push answer (RH-43), the fanind pick in the ask answer (SC-56), further on reserve (CH-103), the note on verify,
// push and guard answers (SC-57), the owner's go in that note (GD-17), the hook's directory in a permission event
// (PM-12), the unasked hook event (PM-20), the missing decisions in the push answer (AW-73) and, with the load keeper
// gone, the platform fields that took the load out of the probe answer (LD-5).
func TestLD5RH43RaisedTheProtocolOnly(t *testing.T) {
	if Protocol != 11 || MinProtocol != 1 {
		t.Errorf("Protocol = %d, MinProtocol = %d, want 11 and 1", Protocol, MinProtocol)
	}
}
