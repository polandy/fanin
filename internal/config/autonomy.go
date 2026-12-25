package config

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

const (
	keyAutoAnswer = "auto_answer"
	// noEffect marks a moved key in the effective config.
	noEffect = " (no effect)"
	// movedAutoAnswer is what validate, doctor, a start and a reload say about a written auto_answer (AU-22).
	movedAutoAnswer = "the " + keyAutoAnswer + " entry of project %s has no effect and can be deleted: " +
		"the autonomy policy is kept in fanin ('fanin autonomy')"
)

// MovedKey is the value of a key fanin no longer reads; any value loads.
type MovedKey struct{ Value any }

// UnmarshalYAML takes any value.
func (k *MovedKey) UnmarshalYAML(n *yaml.Node) error {
	if err := n.Decode(&k.Value); err != nil {
		return fmt.Errorf("config: read a moved key: %w", err)
	}
	return nil
}

// MarshalYAML writes the value as it was written.
func (k MovedKey) MarshalYAML() (any, error) { return k.Value, nil }

// MovedKeys is one sentence per moved key the project's config still writes.
func (p Project) MovedKeys() []string {
	if p.AutoAnswer == nil {
		return nil
	}
	return []string{fmt.Sprintf(movedAutoAnswer, p.Name)}
}

// MovedKeys is MovedKeys of every project.
func (c Config) MovedKeys() []string {
	var out []string
	for _, p := range c.Projects {
		out = append(out, p.MovedKeys()...)
	}
	return out
}
