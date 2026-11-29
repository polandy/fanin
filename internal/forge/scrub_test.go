package forge_test

import (
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/forge"
)

func TestScrub(t *testing.T) {
	sc, err := forge.NewScrubber(forge.ScrubConfig{
		Hosts:    []string{"ci.example.com", "Git.Internal"},
		Patterns: []forge.Pattern{{Match: `ticket-(\d+)`, Replace: "T-$1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct{ name, in, want string }{
		{"absolute path", "failed in /ho" + "me/andy/dev/fanin/internal/x.go today", "failed in <path> today"},
		{"absolute path in quotes", `see "/var/lib/fanin/db" and (/etc/hosts)`, `see "<path>" and (<path>)`},
		{"path at start", "/tmp/x/y: no such file", "<path>: no such file"},
		{"path after colon", "error:/srv/app/log", "error:<path>"},
		{"tilde path", "run ~/dev/fanin/make", "run <home>"},
		{"tilde alone", "cd ~ now", "cd <home> now"},
		{"file url", "open file:///ho" + "me/a/b.txt please", "open <file-url> please"},
		{"private 10", "from 10." + "1.2.3 and", "from <private-ip> and"},
		{"private 172." + "16", "to 172." + "16.0.9.", "to <private-ip>."},
		{"private 172." + "31", "172." + "31.255.1", "<private-ip>"},
		{"private 192." + "168", "192." + "168.1.20:8080", "<private-ip>:8080"},
		{"loopback", "127.0.0.1", "<private-ip>"},
		{"public ip stays", "8.8.8.8 and 172." + "32.0.1 and 110.1.2.3", "8.8.8.8 and 172." + "32.0.1 and 110.1.2.3"},
		{"configured host", "ssh ci.example.com and GIT.internal", "ssh <host> and <host>"},
		{"host in link", "https://git.internal/o/r/pull/1", "https://<host>/o/r/pull/1"},
		{"configured pattern", "see ticket-42", "see T-42"},
		{"https link stays", "see https://github.com/o/r/pull/12/files for it", "see https://github.com/o/r/pull/12/files for it"},
		{"http link stays", "http://example.com/a/b/c.", "http://example.com/a/b/c."},
		{"markdown link stays", "[PR](https://github.com/o/r/pull/1)", "[PR](https://github.com/o/r/pull/1)"},
		{"link with path stays, path beside it goes", "https://x.org/a/b in /opt/a/b", "https://x.org/a/b in <path>"},
		{"relative path stays", "edit internal/forge/x.go and docs/dev/a.md", "edit internal/forge/x.go and docs/dev/a.md"},
		{"and/or stays", "this and/or that, 1/2", "this and/or that, 1/2"},
		{"single segment stays", "use /pr-review now", "use /pr-review now"},
		{"empty", "", ""},
	}
	for _, tc := range tests {
		t.Run("FG-1_"+tc.name, func(t *testing.T) {
			if got := sc.Scrub(tc.in); got != tc.want {
				t.Errorf("Scrub(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestScrubNilIsDefault(t *testing.T) {
	var sc *forge.Scrubber
	if got := sc.Scrub("at /ho" + "me/a/b"); got != "at <path>" {
		t.Errorf("nil Scrubber = %q, want the default filter", got)
	}
}

func TestNewScrubberRejects(t *testing.T) {
	for name, cfg := range map[string]forge.ScrubConfig{
		"empty host":  {Hosts: []string{" "}},
		"bad pattern": {Patterns: []forge.Pattern{{Match: "("}}},
		"no pattern":  {Patterns: []forge.Pattern{{Match: ""}}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := forge.NewScrubber(cfg); !errors.Is(err, forge.ErrInvalidRequest) {
				t.Errorf("err = %v, want ErrInvalidRequest", err)
			}
		})
	}
}
