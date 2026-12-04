package main

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// requiredChecksTTL is how long the required checks read from a forge serve a project's gates (SCENARIOS GH-25).
const requiredChecksTTL = 10 * time.Minute

type requiredEntry struct {
	names []string
	at    time.Time
}

// requiredCache holds the required checks of each project and base branch; the zero value is empty.
type requiredCache struct {
	mu      sync.Mutex
	entries map[string]requiredEntry
}

// requiredChecks returns the checks p's gate requires: gate.required_checks first, then those the forge's branch
// protection and rulesets require, read at most once per requiredChecksTTL. A forge that cannot list them adds none;
// a read that fails is an error, never an empty list.
func (f *forges) requiredChecks(ctx context.Context, client forge.Forge, p config.Project, repo string) ([]string, error) {
	rc, ok := client.(forge.RequiredChecks)
	if !ok {
		return p.Gate.RequiredChecks, nil
	}
	key := p.Name + "\x00" + repo + "\x00" + p.Base
	now := f.clock.Now()
	f.required.mu.Lock()
	e, hit := f.required.entries[key]
	f.required.mu.Unlock()
	if !hit || now.Sub(e.at) >= requiredChecksTTL {
		names, err := rc.RequiredChecks(ctx, repo, p.Base)
		if err != nil {
			return nil, fmt.Errorf("read the required checks of %s %s: %w; the gate cannot tell a missing required check from a green one",
				repo, p.Base, err)
		}
		e = requiredEntry{names: names, at: now}
		f.required.mu.Lock()
		if f.required.entries == nil {
			f.required.entries = map[string]requiredEntry{}
		}
		f.required.entries[key] = e
		f.required.mu.Unlock()
	}
	out := slices.Clone(p.Gate.RequiredChecks)
	for _, n := range e.names {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out, nil
}
