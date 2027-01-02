package hosthealth

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

// answerPlatform is the answer of a host whose fanin tells its own platform; knownPlatform is what the monitor keeps
// from it.
const answerPlatform = `{"version":"1.4.0","protocol":6,"tunnel":"ok","os":"linux","arch":"amd64","cores":8}`

var knownPlatform = Platform{OS: "linux", Arch: "amd64", Cores: 8}

// wantPlatform asserts the monitor knows w1's platform; every forgetting case starts from it.
func (r *rig) wantPlatform() {
	r.t.Helper()
	if p, ok := r.m.Platform(hostW1); !ok || cmp.Diff(knownPlatform, p) != "" {
		r.t.Fatalf("platform = %+v, %v, want %+v", p, ok, knownPlatform)
	}
}

// wantNoPlatform asserts the monitor has forgotten w1's platform.
func (r *rig) wantNoPlatform() {
	r.t.Helper()
	if p, ok := r.m.Platform(hostW1); ok {
		r.t.Fatalf("platform = %+v, want none: the answer that told it is gone", p)
	}
}

// see SCENARIOS LD-5: os, arch and cores are what the host's own fanin says of itself; the health monitor keeps
// them per host as its platform, from the first answer on.
func TestLD5PlatformIsKeptFromTheAnswer(t *testing.T) {
	r := newRig(t, fakeTunnel{})
	r.ssh.set(answerPlatform, nil)
	r.probe()
	r.wantPlatform()
}

// see SCENARIOS LD-5: a failed probe forgets the last answer, and with it the platform; so do an answer of a build
// fanind does not serve and an older fanin that tells no platform at all.
func TestLD5PlatformIsForgottenWithTheAnswer(t *testing.T) {
	cases := []struct {
		name string
		out  string
		err  error
	}{
		{"a_failed_probe_forgets_it", "", errProbe},
		{"a_build_fanind_does_not_serve_forgets_it", `{"version":"9.9.9","protocol":9,"tunnel":"ok","os":"linux","arch":"amd64","cores":8}`, nil},
		{"an_older_fanin_tells_no_platform", answerUp, nil},
	}
	for _, c := range cases {
		t.Run("LD-5_"+c.name, func(t *testing.T) {
			r := newRig(t, fakeTunnel{})
			r.ssh.set(answerPlatform, nil)
			r.probe()
			r.wantPlatform()
			r.ssh.set(c.out, c.err)
			r.probe()
			r.wantNoPlatform()
		})
	}
}
