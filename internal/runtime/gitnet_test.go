package runtime

import (
	"errors"
	"testing"
	"time"
)

// see SCENARIOS SP-32
func TestIsNetworkError(t *testing.T) {
	fetch := []string{"git", "-C", "/r", "fetch", "--quiet", "origin", "main"}
	exit := func(argv []string, tail string) error { return &ExitError{Argv: argv, Code: 128, StderrTail: tail} }
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"dns", exit(fetch, "fatal: unable to access 'x': Could not resolve host: github.com"), true},
		{"ssh dns", exit(fetch, "ssh: Could not resolve hostname github.com: Temporary failure in name resolution"), true},
		{"refused", exit(fetch, "fatal: unable to connect: Connection refused"), true},
		{"timed out", exit(fetch, "ssh: connect to host github.com port 22: Connection timed out"), true},
		{"unreachable", exit(fetch, "connect: Network is unreachable"), true},
		{"git timeout", &TimeoutError{Argv: fetch, Timeout: time.Minute}, true},
		{"wrapped", errors.Join(errors.New("x"), exit(fetch, "Could not resolve host: a")), true},
		{"auth", exit(fetch, "git@github.com: Permission denied (publickey).\nfatal: Could not read from remote repository."), false},
		{"missing ref", exit(fetch, "fatal: couldn't find remote ref nope"), false},
		{"SP-41_ls-remote_dns", exit([]string{"git", "ls-remote", "--exit-code", "origin", "refs/heads/a"}, "ssh: Could not resolve host: a"), true},
		{"SP-41_ls-remote_timeout", &TimeoutError{Argv: []string{"git", "ls-remote", "origin"}, Timeout: time.Minute}, true},
		{"SP-41_ls-remote_auth", exit([]string{"git", "ls-remote", "origin"}, "Permission denied (publickey)."), false},
		{"SP-41_ls-remote_missing_ref", &ExitError{Argv: []string{"git", "ls-remote", "--exit-code", "origin"}, Code: 2}, false},
		{"not a remote call", exit([]string{"git", "worktree", "add"}, "Could not resolve host: a"), false},
		{"plain", errors.New("Could not resolve host"), false},
		{"nil", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsNetworkError(tt.err); got != tt.want {
				t.Errorf("IsNetworkError(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}
