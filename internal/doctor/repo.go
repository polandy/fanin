package doctor

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

// ParseRepo returns owner/name from a git remote URL, ssh or http(s).
func ParseRepo(remote string) (string, error) {
	path := remote
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		path = u.Path
	} else if _, after, ok := strings.Cut(remote, ":"); ok {
		path = after
	}
	parts := strings.Split(strings.Trim(strings.TrimSuffix(path, ".git"), "/"), "/")
	if len(parts) < 2 || parts[len(parts)-1] == "" || parts[len(parts)-2] == "" {
		return "", fmt.Errorf("remote %q has no owner/name; set origin to the forge URL of the repo", forge.Redact(remote))
	}
	return strings.Join(parts[len(parts)-2:], "/"), nil
}
