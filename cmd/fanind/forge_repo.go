package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/doctor"
	"github.com/polandy/fanin/internal/runtime"
)

// repo reads owner/name from the origin remote of p's checkout; a remote project's checkout has no origin, so it
// reads the control-side mirror's (RH-8).
func (f *forges) repo(ctx context.Context, p config.Project) (string, error) {
	dir := p.Path
	if p.Host != "" && p.Host != config.HostLocal {
		if f.mirrorDir == nil {
			return "", fmt.Errorf("%w: %s on host %s; wire the mirror directory", errNoMirror, p.Name, p.Host)
		}
		dir = f.mirrorDir(p)
	}
	res, err := f.runner.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, "-C", dir, "remote", "get-url", "origin"},
		Timeout: runtime.GitTimeout})
	if err != nil {
		return "", fmt.Errorf("read the origin of %s at %s: %w; set origin to the forge URL of the repo", p.Name,
			dir, err)
	}
	repo, err := doctor.ParseRepo(strings.TrimSpace(string(res.Stdout)))
	if err != nil {
		return "", fmt.Errorf("origin of %s at %s: %w", p.Name, dir, err)
	}
	return repo, nil
}
