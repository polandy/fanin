package config

import (
	"errors"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
)

const cacheTTLKinds = `kinds:
  claude:
    runtime: herdr
    models: [sonnet]
    default_model: sonnet
    cache_ttl: 1h
  opencode:
    runtime: herdr
  headless:
    runtime: headless
    models: [haiku]
    default_model: haiku
picker:
  kind: headless
  model: haiku
`

// TestWorkerKindCacheTTLSF46: see SCENARIOS SF-46. A kind names its prompt cache TTL, 5m when it names none.
func TestWorkerKindCacheTTLSF46(t *testing.T) {
	cfg, _ := mustLoad(t, with(map[string]string{fileWorkerKinds: cacheTTLKinds}))
	for kind, want := range map[string]time.Duration{"claude": model.CacheTTLLong, WorkerKindOpencode: model.CacheTTLShort} {
		if got := cfg.WorkerKinds[kind].CacheTTLDuration(); got != want {
			t.Errorf("CacheTTLDuration(%s) = %v; want %v", kind, got, want)
		}
	}
}

// TestWorkerKindCacheTTLInvalidSF46: see SCENARIOS SF-46. A TTL other than 5m or 1h is refused at load.
func TestWorkerKindCacheTTLInvalidSF46(t *testing.T) {
	bad := `kinds:
  claude:
    runtime: herdr
    cache_ttl: 10m
`
	_, err := Load(writeTree(t, with(map[string]string{fileWorkerKinds: bad})))
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("Load = %v; want ErrInvalid", err)
	}
}
