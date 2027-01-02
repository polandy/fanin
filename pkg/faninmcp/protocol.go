package faninmcp

// The interface between a worker host's fanin and fanind, as a number (ADR-0032).
const (
	// Protocol rises by one with every change of that interface, compatible or not.
	Protocol = 11
	// MinProtocol is the oldest number fanind serves; it rises when a change breaks an older host.
	MinProtocol = 1
)
