package runtime

import (
	"errors"
	"slices"
	"strings"
)

// gitFetch is the git subcommand a network failure is judged on.
const gitFetch = "fetch"

// netMarkers are the stderr texts of a git fetch that could not reach its remote.
var netMarkers = []string{"Could not resolve host", "Temporary failure in name resolution", "Connection refused",
	"Connection timed out", "Operation timed out", "Network is unreachable", "No route to host", "Failed to connect to"}

// IsNetworkError reports whether err is a git fetch that failed on the network: DNS, a refused or timed out
// connection, or git's own net timeout. An auth, ref or conflict failure is not (SCENARIOS SP-32).
func IsNetworkError(err error) bool {
	var te *TimeoutError
	if errors.As(err, &te) {
		return slices.Contains(te.Argv, gitFetch)
	}
	var ee *ExitError
	if !errors.As(err, &ee) || !slices.Contains(ee.Argv, gitFetch) {
		return false
	}
	return slices.ContainsFunc(netMarkers, func(m string) bool { return strings.Contains(ee.StderrTail, m) })
}
