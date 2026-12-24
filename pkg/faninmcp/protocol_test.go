package faninmcp

import "testing"

func TestRH41ProtocolBounds(t *testing.T) {
	if 1 > MinProtocol || MinProtocol > Protocol {
		t.Errorf("protocol bounds: want 1 <= MinProtocol (%d) <= Protocol (%d)", MinProtocol, Protocol)
	}
}
