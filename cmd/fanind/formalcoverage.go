package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/verify/formal"
)

// formalCoverage reads a project's formal properties from the base branch of its checkout.
type formalCoverage struct {
	cfg    config.Source
	runner runtime.Runner
}

// Properties answers the coverage records of project's base branch; an unconfigured project is api.ErrFormalUnknownProject.
func (c formalCoverage) Properties(ctx context.Context, project string) ([]formal.Record, error) {
	p, ok := c.cfg.Current().Project(project)
	if !ok {
		return nil, fmt.Errorf("%w %q", api.ErrFormalUnknownProject, project)
	}
	return formal.LoadRef(ctx, c.runner, p.Path, "origin/"+p.Base)
}
