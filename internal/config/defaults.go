package config

import (
	"fmt"
	"maps"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/polandy/fanin/config/schema"
)

// settingsDefaults returns the schema defaults of the project settings as a nested mapping; the schema is the
// only place the default values live.
var settingsDefaults = sync.OnceValues(func() (map[string]any, error) {
	return schemaDefaults(schemaSettings, settingsPointer)
})

// releaseDefaults returns the schema defaults of the release section of triggers.yaml.
var releaseDefaults = sync.OnceValues(func() (map[string]any, error) {
	return schemaDefaults(schemaTriggers, releasePointer)
})

// reviewCheckDefaults returns the schema defaults of one review_checks entry of a project file.
var reviewCheckDefaults = sync.OnceValues(func() (map[string]any, error) {
	return schemaDefaults(schemaProject, reviewChecksPointer)
})

// withReviewCheckDefaults fills the defaults into each review_checks entry of the project mapping m.
func withReviewCheckDefaults(m map[string]any) (map[string]any, error) {
	items, ok := m[keyReviewChecks].([]any)
	if !ok {
		return m, nil
	}
	defaults, err := reviewCheckDefaults()
	if err != nil {
		return nil, err
	}
	filled := make([]any, len(items))
	for i, it := range items {
		im, _ := it.(map[string]any)
		filled[i] = merge(merge(map[string]any{}, defaults), im)
	}
	out := maps.Clone(m)
	out[keyReviewChecks] = filled
	return out, nil
}

// verifyRunDefaults returns the schema defaults of a project's verify_run block.
var verifyRunDefaults = sync.OnceValues(func() (map[string]any, error) {
	return schemaDefaults(schemaProject, verifyRunPointer)
})

// withVerifyRunDefaults fills the defaults into the verify_run block of the project mapping m; a project without
// the block stays without it.
func withVerifyRunDefaults(m map[string]any) (map[string]any, error) {
	block, ok := m[keyVerifyRun].(map[string]any)
	if !ok {
		return m, nil
	}
	defaults, err := verifyRunDefaults()
	if err != nil {
		return nil, err
	}
	out := maps.Clone(m)
	out[keyVerifyRun] = merge(merge(map[string]any{}, defaults), block)
	return out, nil
}

// formalVerifyDefaults returns the schema defaults of a project's formal_verify block.
var formalVerifyDefaults = sync.OnceValues(func() (map[string]any, error) {
	return schemaDefaults(schemaProject, formalVerifyPointer)
})

// withFormalVerifyDefaults fills the defaults into the formal_verify block of the project mapping m; a project
// without the block gets the defaults.
func withFormalVerifyDefaults(m map[string]any) (map[string]any, error) {
	block, _ := m[keyFormalVerify].(map[string]any)
	defaults, err := formalVerifyDefaults()
	if err != nil {
		return nil, err
	}
	out := maps.Clone(m)
	out[keyFormalVerify] = merge(merge(map[string]any{}, defaults), block)
	return out, nil
}

// exploreDefaults returns the schema defaults of a project's explore block.
var exploreDefaults = sync.OnceValues(func() (map[string]any, error) {
	return schemaDefaults(schemaProject, explorePointer)
})

// withExploreDefaults fills the defaults into the explore block of the project mapping m; a project without the
// block stays without it.
func withExploreDefaults(m map[string]any) (map[string]any, error) {
	block, ok := m[keyExplore].(map[string]any)
	if !ok {
		return m, nil
	}
	defaults, err := exploreDefaults()
	if err != nil {
		return nil, err
	}
	out := maps.Clone(m)
	out[keyExplore] = merge(merge(map[string]any{}, defaults), block)
	return out, nil
}

// qualityDefaults returns the schema defaults of a project's quality block.
var qualityDefaults = sync.OnceValues(func() (map[string]any, error) {
	return schemaDefaults(schemaProject, qualityPointer)
})

// withQualityDefaults fills the defaults into the quality block of the project mapping m; a project without the
// block stays without it.
func withQualityDefaults(m map[string]any) (map[string]any, error) {
	block, ok := m[keyQuality].(map[string]any)
	if !ok {
		return m, nil
	}
	defaults, err := qualityDefaults()
	if err != nil {
		return nil, err
	}
	out := maps.Clone(m)
	out[keyQuality] = merge(merge(map[string]any{}, defaults), block)
	return out, nil
}

// schemaDefaults returns the defaults of the object schema at ptr in the embedded schema file.
func schemaDefaults(file, ptr string) (map[string]any, error) {
	raw, err := schema.FS.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("config: embedded schema %s: %w", file, err)
	}
	var doc any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("config: embedded schema %s: %w", file, err)
	}
	node, ok := lookup(doc, ptr)
	if !ok {
		return nil, fmt.Errorf("config: embedded schema %s has no %s", file, ptr)
	}
	return collectDefaults(node), nil
}

// collectDefaults gathers the default of each property of an object schema, recursing into nested objects.
func collectDefaults(node any) map[string]any {
	out := map[string]any{}
	n, _ := node.(map[string]any)
	props, _ := n["properties"].(map[string]any)
	for key, p := range props {
		pm, _ := p.(map[string]any)
		if d, ok := pm["default"]; ok {
			out[key] = d
			continue
		}
		if nested := collectDefaults(pm); len(nested) > 0 {
			out[key] = nested
		}
	}
	return out
}

// merge copies src into dst, recursing where both hold a mapping, and returns dst.
func merge(dst, src map[string]any) map[string]any {
	for k, v := range src {
		sm, sok := v.(map[string]any)
		dm, dok := dst[k].(map[string]any)
		switch {
		case sok && dok:
			dst[k] = merge(merge(map[string]any{}, dm), sm)
		case sok:
			dst[k] = merge(map[string]any{}, sm)
		default:
			dst[k] = v
		}
	}
	return dst
}

// pointer joins JSON pointer tokens, escaping each.
func pointer(prefix string, tokens ...string) string {
	var b strings.Builder
	b.WriteString(prefix)
	for _, t := range tokens {
		b.WriteString("/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(t))
	}
	return b.String()
}
