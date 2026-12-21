package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	fixtures     = "../../internal/scenariocheck/testdata/"
	noExceptions = "-exceptions="
	noOpen       = "-open="
)

func TestRun(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    int
		wantErr string
		wantOut string
	}{
		{"report mode passes with missing IDs", []string{noExceptions, noOpen, "-scenarios=" + fixtures + "scenarios.md", fixtures + "tests"}, 0, "", "missing: AA-2"},
		{"strict fails with missing IDs", []string{"-strict", noExceptions, noOpen, "-scenarios=" + fixtures + "scenarios.md", fixtures + "tests"}, exitFail, "add a test or an open mark", ""},
		{"strict passes when covered", []string{"-strict", noExceptions, noOpen, "-scenarios=" + fixtures + "scenarios.md", fixtures + "full"}, 0, "", "2 of 2 covered"},
		{"an unknown ID fails in report mode", []string{noExceptions, noOpen, "-scenarios=" + fixtures + "scenarios.md", fixtures + "unknown"}, exitFail, "ZZ-9", ""},
		{"a missing directory is a usage error", []string{"-scenarios=" + fixtures + "scenarios.md", fixtures + "nope"}, exitUsage, "pass the Go source directories", ""},
		{"a bad flag is a usage error", []string{"-nope"}, exitUsage, "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			if got := run(tc.args, &out, &errb); got != tc.want {
				t.Fatalf("exit = %d, want %d; stderr: %s", got, tc.want, errb.String())
			}
			if !strings.Contains(errb.String(), tc.wantErr) || !strings.Contains(out.String(), tc.wantOut) {
				t.Errorf("stdout %q stderr %q, want %q and %q", out.String(), errb.String(), tc.wantOut, tc.wantErr)
			}
		})
	}
}

// see SCENARIOS SC-36: -prune drops the open lines whose ID has a test, sets the baseline count, then checks.
func TestRunPruneSC36(t *testing.T) {
	dir := t.TempDir()
	open, base := filepath.Join(dir, "open.txt"), filepath.Join(dir, "baseline.json")
	if err := os.WriteFile(open, []byte("AA-1\tmerged back\nAA-2\tstill open\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(base, []byte("{\"scenario_open\": 2}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	args := []string{"-prune", noExceptions, "-open=" + open, "-baseline=" + base,
		"-scenarios=" + fixtures + "scenarios.md", fixtures + "tests"}
	if got := run(args, &out, &errb); got != 0 {
		t.Fatalf("exit = %d, want 0; stderr: %s", got, errb.String())
	}
	if !strings.Contains(out.String(), "pruned from "+open+": 1: [AA-1]") {
		t.Errorf("stdout %q, want the pruned ID", out.String())
	}
	if b, err := os.ReadFile(base); err != nil || string(b) != "{\n  \"scenario_open\": 1\n}\n" {
		t.Errorf("baseline = %q, %v, want scenario_open 1", b, err)
	}
	if got := run([]string{"-prune", "-open=" + filepath.Join(dir, "none.txt"), fixtures + "tests"}, &out, &errb); got != exitUsage {
		t.Errorf("exit on a missing open list = %d, want %d", got, exitUsage)
	}
}
