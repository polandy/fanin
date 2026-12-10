package main

import (
	"fmt"
	"maps"

	"github.com/polandy/fanin/internal/config"
)

// Check refuses a config whose loop: fanin project names a forge without a client (clients are built at start,
// CR-8). It already lets the resolver serve the added projects next to the old ones, so the scheduler never asks
// for a project the resolver does not know; Apply drops the removed ones.
func (f *forges) Check(next config.Config) error {
	pending, err := f.readTokenFiles(next)
	if err != nil {
		return err
	}
	f.pending = pending
	union := maps.Clone(f.projects)
	maps.Copy(union, faninForges(next))
	return f.res.SetProjects(union)
}

// readTokenFiles re-reads the token_file of every forge with a client; one that cannot be read refuses the reload
// and the running tokens stay (SCENARIOS CR-13, CR-14).
func (f *forges) readTokenFiles(next config.Config) (map[string]string, error) {
	out := map[string]string{}
	for name := range f.tokens {
		fg := next.Forges[name]
		if fg.TokenFile == "" {
			continue
		}
		token, err := fg.Token(nil, f.readFile)
		if err != nil {
			return nil, fmt.Errorf("forge %q: %w", name, err)
		}
		out[name] = token
	}
	return out, nil
}

// Apply narrows the resolver to the projects of next; Check made every forge of it known.
func (f *forges) Apply(next config.Config) {
	for name, token := range f.pending {
		f.tokens[name].Replace(token)
	}
	f.pending = nil
	f.projects = faninForges(next)
	if err := f.res.SetProjects(f.projects); err != nil {
		f.log.Error("forges: project set after the reload", "err", err)
	}
}
