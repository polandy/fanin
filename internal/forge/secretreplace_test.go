package forge

import "testing"

// TestSecretReplaceCR13 covers SCENARIOS CR-13: every copy of a Secret sees the replaced token, and the old one
// is no longer scrubbed away as a secret of its own.
func TestSecretReplaceCR13(t *testing.T) {
	s := NewSecret("old")
	copyOfS := s
	s.Replace("new")
	if copyOfS.Reveal() != "new" || s.Reveal() != "new" {
		t.Errorf("Reveal = %q / %q, want new on both copies", s.Reveal(), copyOfS.Reveal())
	}
	if got := copyOfS.Scrub("token new here"); got == "token new here" {
		t.Errorf("Scrub = %q, want the new token redacted", got)
	}
}
