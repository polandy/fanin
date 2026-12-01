package runtime

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
)

// Switch routes each call to the worker runtime by name: Start by the spec, the rest by the handle.
type Switch map[string]WorkerRuntime

// pick is the runtime named name, empty meaning RuntimeHerdr, and its resolved name.
func (s Switch) pick(name string) (WorkerRuntime, string, error) {
	name = cmp.Or(name, RuntimeHerdr)
	rt, ok := s[name]
	if !ok {
		return nil, name, fmt.Errorf("%w: runtime %q is not one of %v; fix worker_runtime", ErrInvalidSpec, name,
			slices.Sorted(maps.Keys(s)))
	}
	return rt, name, nil
}

// Start starts the run in the spec's runtime and stamps the handle with its name.
func (s Switch) Start(ctx context.Context, spec RunSpec) (RunHandle, error) {
	rt, name, err := s.pick(spec.Runtime)
	if err != nil {
		return RunHandle{}, err
	}
	h, err := rt.Start(ctx, spec)
	if err != nil {
		return h, err
	}
	h.Runtime = name
	return h, nil
}

// Prompt sends text through the handle's runtime.
func (s Switch) Prompt(ctx context.Context, h RunHandle, text string) error {
	rt, _, err := s.pick(h.Runtime)
	if err != nil {
		return err
	}
	return rt.Prompt(ctx, h, text)
}

// Press sends key through the handle's runtime.
func (s Switch) Press(ctx context.Context, h RunHandle, key string) error {
	rt, _, err := s.pick(h.Runtime)
	if err != nil {
		return err
	}
	return rt.Press(ctx, h, key)
}

// Type types text through the handle's runtime.
func (s Switch) Type(ctx context.Context, h RunHandle, text string) error {
	rt, _, err := s.pick(h.Runtime)
	if err != nil {
		return err
	}
	return rt.Type(ctx, h, text)
}

// Observe watches the run through the handle's runtime.
func (s Switch) Observe(ctx context.Context, h RunHandle) (<-chan RunEvent, error) {
	rt, _, err := s.pick(h.Runtime)
	if err != nil {
		return nil, err
	}
	return rt.Observe(ctx, h)
}

// Stop stops the run through the handle's runtime.
func (s Switch) Stop(ctx context.Context, h RunHandle) error {
	rt, _, err := s.pick(h.Runtime)
	if err != nil {
		return err
	}
	return rt.Stop(ctx, h)
}
