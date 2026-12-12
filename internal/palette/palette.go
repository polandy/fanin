// Package palette gives each project its colour (spec: docs/dev/spec/config.md, SCENARIOS UI-4, UI-5).
package palette

import (
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
)

// The palette names; a project's color override must be one of them.
const (
	Blue   = "blue"
	Amber  = "amber"
	Violet = "violet"
	Teal   = "teal"
	Rose   = "rose"
	Green  = "green"
	Orange = "orange"
	Cyan   = "cyan"
)

// ErrUnknown is a colour that is not a palette name.
var ErrUnknown = errors.New("palette: unknown colour")

// names is the palette in index order; the order is part of the derivation.
var names = []string{Blue, Amber, Violet, Teal, Rose, Green, Orange, Cyan}

// Names returns a copy of the palette in index order.
func Names() []string { return slices.Clone(names) }

// Valid reports whether name is a palette name; the match is exact and case-sensitive.
func Valid(name string) bool { return slices.Contains(names, name) }

// Derived is the colour of project without an override: the FNV-1a 32-bit hash of its UTF-8 bytes picks the index.
func Derived(project string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(project)) // hash.Hash.Write never returns an error
	return names[h.Sum32()%uint32(len(names))]
}

// Of is the effective colour of project: override when set, else the derived one.
func Of(project, override string) (string, error) {
	if override == "" {
		return Derived(project), nil
	}
	if !Valid(override) {
		return "", fmt.Errorf("%w: color %q of project %q; use one of %s", ErrUnknown, override, project,
			strings.Join(names, ", "))
	}
	return override, nil
}

// Assign maps every project to its colour; overrides holds each project's configured colour or "".
func Assign(overrides map[string]string) map[string]string {
	out := make(map[string]string, len(overrides))
	for p, c := range overrides {
		if c == "" {
			c = Derived(p)
		}
		out[p] = c
	}
	return out
}
