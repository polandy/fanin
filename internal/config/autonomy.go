package config

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

const (
	keyAutoAnswer = "auto_answer"
	// noEffect marks a moved key in the effective config.
	noEffect = " (no effect)"
	// What validate, doctor, a start and a reload say about a written auto_answer, taken over or not (AU-22).
	movedAutoAnswer = "the " + keyAutoAnswer + " entry of project %s has no effect and can be deleted: " +
		"the autonomy policy is kept in fanin ('fanin autonomy')"
	countingAutoAnswer = "the " + keyAutoAnswer + " entry of project %s still counts and must be kept: until fanin " +
		"has taken it over and the project has a policy of its own, an entry that is not true means ask ('fanin autonomy')"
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

// MovedKeys is one sentence per moved key the project's config still writes. noEffect says whether the entry could be
// deleted; only the caller knows, from the store.
func (p Project) MovedKeys(noEffect func(Project) bool) []string {
	if p.AutoAnswer == nil {
		return nil
	}
	sentence := countingAutoAnswer
	if noEffect(p) {
		sentence = movedAutoAnswer
	}
	return []string{fmt.Sprintf(sentence, p.Name)}
}

// MovedKeys is MovedKeys of every project.
func (c Config) MovedKeys(noEffect func(Project) bool) []string {
	var out []string
	for _, p := range c.Projects {
		out = append(out, p.MovedKeys(noEffect)...)
	}
	return out
}
