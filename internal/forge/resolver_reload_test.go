package forge_test

import (
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/forge"
)

// TestResolverSetProjectsCR8 covers SCENARIOS CR-8 and CR-4: a reload gives the resolver the new project set; a
// project that names a forge without a client is refused and the old set stays.
func TestResolverSetProjectsCR8(t *testing.T) {
	r, gh, gt := newResolver(t)
	if err := r.SetProjects(map[string]string{"gamma": "tea", alpha: hub}); err != nil {
		t.Fatal(err)
	}
	if got, _, err := r.For("gamma"); err != nil || got != gt {
		t.Errorf("For(gamma) = %v, %v; want the gitea client", got, err)
	}
	if _, _, err := r.For("beta"); !errors.Is(err, forge.ErrUnknownProject) {
		t.Errorf("For(beta) err = %v, want ErrUnknownProject after the project left", err)
	}
	err := r.SetProjects(map[string]string{alpha: "lab"})
	if !errors.Is(err, forge.ErrInvalidRequest) {
		t.Fatalf("SetProjects(unknown forge) = %v, want ErrInvalidRequest", err)
	}
	if got, _, err := r.For(alpha); err != nil || got != gh {
		t.Errorf("For(alpha) = %v, %v after the refused set; want the github client kept", got, err)
	}
}
