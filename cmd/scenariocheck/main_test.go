package main

import (
	"bytes"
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
