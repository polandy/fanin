package runtime

import (
	"errors"
	"slices"
	"strings"
)

const (
	gitFetch    = "fetch"
	gitLsRemote = "ls-remote"
)

// remoteCommands are the git subcommands of a spawn a network failure is judged on.
var remoteCommands = []string{gitFetch, gitLsRemote}

// netMarkers are the stderr texts of a git command that could not reach its remote.
var netMarkers = []string{"Could not resolve host", "Temporary failure in name resolution", "Connection refused",
	"Connection timed out", "Operation timed out", "Network is unreachable", "No route to host", "Failed to connect to"}

// IsNetworkError reports whether err is a git fetch or ls-remote that failed on the network: DNS, a refused or timed
// out connection, or git's own net timeout. An auth, ref or conflict failure is not (SCENARIOS SP-32).
func IsNetworkError(err error) bool {
	var te *TimeoutError
	if errors.As(err, &te) {
		return asksRemote(te.Argv)
	}
	var ee *ExitError
	if !errors.As(err, &ee) || !asksRemote(ee.Argv) {
		return false
	}
	return slices.ContainsFunc(netMarkers, func(m string) bool { return strings.Contains(ee.StderrTail, m) })
}

// asksRemote reports whether argv is one of remoteCommands.
func asksRemote(argv []string) bool {
	return slices.ContainsFunc(remoteCommands, func(c string) bool { return slices.Contains(argv, c) })
}
