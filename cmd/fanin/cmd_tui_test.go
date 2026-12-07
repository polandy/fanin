package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
)

// TestTU2TuiWithoutTerminal covers TU-2 at the CLI: no terminal, no start, the fix in the error.
// see SCENARIOS TU-2
func TestTU2TuiWithoutTerminal(t *testing.T) {
	var errOut bytes.Buffer
	out := cli.Output{In: strings.NewReader(""), Out: &bytes.Buffer{}, Err: &errOut}
	code := run(context.Background(), defaultRegistry, []string{subTUI}, func(string) string { return "" }, out)
	if code != cli.ExitError {
		t.Errorf("exit code %d, want %d", code, cli.ExitError)
	}
	if got := errOut.String(); !strings.Contains(got, "terminal") || !strings.Contains(got, "fanin overview") {
		t.Errorf("stderr %q must name the terminal and fanin overview", got)
	}
}

func TestTuiBadFlags(t *testing.T) {
	for _, args := range [][]string{{subTUI, "--view", "no-such-view"}, {subTUI, "extra"}, {subTUI, "--bogus"}} {
		var errOut bytes.Buffer
		out := cli.Output{In: strings.NewReader(""), Out: &bytes.Buffer{}, Err: &errOut}
		if code := run(context.Background(), defaultRegistry, args, func(string) string { return "" }, out); code != cli.ExitUsage {
			t.Errorf("%v: exit code %d, want %d (stderr %q)", args, code, cli.ExitUsage, errOut.String())
		}
	}
}
