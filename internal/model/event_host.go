package model

import "time"

// HostState is the health of a remote worker host (SCENARIOS RH-28).
type HostState string

// The host states, by falling precedence of the probe; HostUp is none of the others.
const (
	HostUnreachable     HostState = "unreachable"
	HostVersionMismatch HostState = "version_mismatch"
	HostTunnelDown      HostState = "tunnel_down"
	HostUp              HostState = "up"
)

// AllHostStates lists every HostState.
var AllHostStates = []HostState{HostUnreachable, HostVersionMismatch, HostTunnelDown, HostUp}

// AttrHostState is the HostState of a host_state or host_held.
const AttrHostState = "host_state"

// AttrHostWas is the HostState a host_state moves its host from.
const AttrHostWas = "host_was"

// HostHealth is a worker host's state, its cause when it is not up, a note when it is, and when the state last changed.
type HostHealth struct {
	State HostState
	Cause string
	Note  string
	Since time.Time
}

// Up reports whether runs may start on the host; the zero value is not up.
func (h HostHealth) Up() bool { return h.State == HostUp }

// HostReason is the admission reason of a start that host in state holds (SCENARIOS RH-31).
func HostReason(host string, state HostState) string { return "host " + host + " " + string(state) }

// HostNotConfigured is the admission reason of a start on a kept host the config no longer names (SCENARIOS LD-14).
func HostNotConfigured(host string) string { return "host " + host + " is not configured" }

func init() {
	attrSchema[EventHostState] = map[string]attrSpec{AttrHost: {}, AttrHostWas: valueSet(AllHostStates),
		AttrHostState: valueSet(AllHostStates)}
	attrSchema[EventHostHeld] = map[string]attrSpec{AttrHost: {}, AttrHostState: valueSet(AllHostStates)}
}

// hostStateWords is each state a host takes no start in, after its name.
var hostStateWords = map[HostState]string{HostUnreachable: "is unreachable", HostTunnelDown: "has no working tunnel",
	HostVersionMismatch: "runs a fanin build of another protocol"}

// Words is the state after the host's name in a sentence for the owner.
func (s HostState) Words() string {
	if w, ok := hostStateWords[s]; ok {
		return w
	}
	return "is " + string(s)
}
