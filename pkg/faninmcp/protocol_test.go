package faninmcp

import "testing"

func TestRH41ProtocolBounds(t *testing.T) {
	if 1 > MinProtocol || MinProtocol > Protocol {
		t.Errorf("protocol bounds: want 1 <= MinProtocol (%d) <= Protocol (%d)", MinProtocol, Protocol)
	}
}

// The load in the probe answer raised the number without breaking an older host.
func TestLD5LoadRaisedTheProtocolOnly(t *testing.T) {
	if Protocol != 2 || MinProtocol != 1 {
		t.Errorf("Protocol = %d, MinProtocol = %d, want 2 and 1", Protocol, MinProtocol)
	}
}
