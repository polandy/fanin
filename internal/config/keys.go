package config

import (
	"fmt"
	"maps"
	"slices"
)

// retiredKeys are project settings keys fanin no longer reads, each with the hint that replaces it. They are
// refused in project files and under defaults in fanin.yaml.
var retiredKeys = map[string]string{
	keyLanes:   "slots replace lanes: set max_parallel in the project file; serial_parallel lanes takes lanes as a list of {name, paths}",
	"lane":     "slots replace lanes: set max_parallel in the project file",
	"machine":  "use host: local or a host of hosts.yaml",
	"oc-merge": "use oc_merge",
	"review":   "use review_skill",
}

// keyLanes is retired in its old form, a list of lane names, and read as serial_parallel lanes' list of lane
// objects (SCENARIOS LN-2, CH-64).
const keyLanes = "lanes"

// laneObjects reports whether v is a non-empty list of mappings, the lanes of serial_parallel lanes.
func laneObjects(v any) bool {
	list, ok := v.([]any)
	return ok && len(list) > 0 && !slices.ContainsFunc(list, func(e any) bool {
		_, ok := e.(map[string]any)
		return !ok
	})
}

// checkRetired refuses the first retired key of the settings mapping m found at prefix in path.
func checkRetired(path string, m map[string]any, prefix string) error {
	for _, key := range slices.Sorted(maps.Keys(m)) {
		if hint, ok := retiredKeys[key]; ok && (key != keyLanes || !laneObjects(m[key])) {
			return fmt.Errorf("%w: %s: at %s: key %q is retired (rule %s); %s",
				ErrInvalid, path, pointer(prefix, key), key, ruleRetired, hint)
		}
	}
	return nil
}
