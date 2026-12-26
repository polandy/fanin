package doctor

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
)

// repo reads owner/name from the origin remote of the project's checkout.
func (d *doctor) repo(ctx context.Context, p config.Project) (string, error) {
	out, err := d.run(ctx, nil, "git", "-C", p.Path, "remote", "get-url", "origin")
	if err != nil {
		return "", fmt.Errorf("read the origin of %s: %w", p.Path, err)
	}
	return ParseRepo(strings.TrimSpace(string(out)))
}

// ghFallback records the forge-auth row of a forge whose token_env is unset: gh used its own login.
func (d *doctor) ghFallback(p config.Project, f config.Forge, err error) {
	note := fmt.Sprintf("$%s is unset; gh falls back to its own login, not the token fanind uses", f.TokenEnv)
	if err != nil {
		d.add(CheckForgeAuth, p.Name, fmt.Errorf("%w (%s)", err, note))
		return
	}
	d.warn(CheckForgeAuth, p.Name, p.Forge+" accepts gh's login, but "+note)
}
