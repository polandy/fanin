// Command scenariocheck fails when a scenario ID of the acceptance list has no test, no exception and no open mark.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/polandy/fanin/internal/scenariocheck"
)

const (
	exitFail  = 1
	exitUsage = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	var out, msg bytes.Buffer
	code := check(args, &out, &msg, stderr)
	_, outErr := stdout.Write(out.Bytes())
	_, msgErr := stderr.Write(msg.Bytes())
	if code == 0 && (outErr != nil || msgErr != nil) {
		return exitFail
	}
	return code
}

// check runs the check, collecting its output in out and msg so a failed write cannot hide the verdict.
func check(args []string, stdout, stderr *bytes.Buffer, flagOut io.Writer) int {
	fs := flag.NewFlagSet("scenariocheck", flag.ContinueOnError)
	fs.SetOutput(flagOut)
	strict := fs.Bool("strict", false, "exit 1 when a scenario has no test, exception or open mark")
	scenarios := fs.String("scenarios", "docs/dev/scenarios", "the acceptance list (a file or a directory of area files)")
	exceptions := fs.String("exceptions", "scripts/scenario-exceptions.txt", "retired or out-of-repo scenarios (ID<TAB>reason)")
	open := fs.String("open", "scripts/scenario-open.txt", "scenarios without a test yet (ID<TAB>reason)")
	prune := fs.Bool("prune", false, "recompute after a merge: drop open lines whose ID has a test, then check")
	baseline := fs.String("baseline", "quality/baseline.json", "with -prune: the baseline whose scenario_open is set; empty skips it")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	dirs := fs.Args()
	if len(dirs) == 0 {
		dirs = []string{"cmd", "internal", "pkg"}
	}
	if *prune {
		dropped, err := scenariocheck.Prune(scenariocheck.Options{Dirs: dirs, Open: *open}, *baseline)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitUsage
		}
		fmt.Fprintf(stdout, "pruned from %s: %d: %v\n", *open, len(dropped), dropped)
	}
	res, err := scenariocheck.Check(scenariocheck.Options{Scenarios: *scenarios, Dirs: dirs, Exceptions: *exceptions, Open: *open})
	switch {
	case errors.Is(err, scenariocheck.ErrInput):
		fmt.Fprintln(stderr, err)
		return exitUsage
	case err != nil:
		fmt.Fprintln(stderr, err)
		return exitFail
	}
	for _, l := range res.Report() {
		fmt.Fprintln(stdout, l)
	}
	if len(res.Open) > 0 {
		fmt.Fprintf(stdout, "open (no test yet): %d: %v\n", len(res.Open), res.Open)
	}
	if len(res.Unknown) > 0 {
		fmt.Fprintf(stderr, "scenariocheck: tests cite IDs that %s does not define: %v; fix the ID in the test or add the scenario\n", *scenarios, res.Unknown)
		return exitFail
	}
	if n := res.MissingSections(); *strict && n > 0 {
		fmt.Fprintf(stderr, "scenariocheck: %d section(s) have scenarios without a test; add a test or an open mark in %s\n", n, *open)
		return exitFail
	}
	return 0
}
