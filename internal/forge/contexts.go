package forge

import "path"

// MissingContexts lists the required contexts, in order, that no successful check on the head satisfies; a
// required context is an exact name or a glob (SCENARIOS GT-15).
func MissingContexts(required []string, checks []Check) []string {
	var out []string
	for _, r := range required {
		ok := false
		for _, c := range checks {
			if c.Expected || c.State != CheckSuccess {
				continue
			}
			if m, err := path.Match(r, c.Name); c.Name == r || (err == nil && m) {
				ok = true
				break
			}
		}
		if !ok {
			out = append(out, r)
		}
	}
	return out
}
