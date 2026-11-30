package version

import "testing"

func TestString(t *testing.T) {
	if got, want := String("fanind"), "fanind dev"; got != want {
		t.Fatalf("String(%q) = %q, want %q", "fanind", got, want)
	}
}

// see SCENARIOS BV-1: a stamped Version reaches the line both binaries print.
func TestStringStamped(t *testing.T) {
	old := Version
	t.Cleanup(func() { Version = old })
	Version = "v1.2.3-4-gabc"
	if got, want := String("fanin"), "fanin v1.2.3-4-gabc"; got != want {
		t.Fatalf("String = %q, want %q", got, want)
	}
}
