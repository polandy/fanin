package config

import (
	"sync"
	"testing"
)

// TestLiveCR1 covers SCENARIOS CR-1: Set swaps the whole config at once and every later Current sees it.
func TestLiveCR1(t *testing.T) {
	old, _ := mustLoad(t, baseTree())
	next, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "max_active_prs: 3\n"}))
	live := NewLive(old)
	if got := mustProject(t, live.Current(), "alpha").MaxActivePRs; got == 3 {
		t.Fatalf("MaxActivePRs = %d before Set", got)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = live.Current().Projects
		}()
	}
	live.Set(next)
	wg.Wait()
	if got := mustProject(t, live.Current(), "alpha").MaxActivePRs; got != 3 {
		t.Errorf("MaxActivePRs = %d after Set, want 3", got)
	}
	var src Source = old
	if got := mustProject(t, src.Current(), "alpha").MaxActivePRs; got == 3 {
		t.Errorf("a Config value is its own fixed Source, got the new value %d", got)
	}
}

func mustProject(t *testing.T, cfg Config, name string) Project {
	t.Helper()
	p, ok := cfg.Project(name)
	if !ok {
		t.Fatalf("project %s missing", name)
	}
	return p
}
