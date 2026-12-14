package main

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
)

type emptyRunner struct{}

func (emptyRunner) Run(context.Context, runtime.Cmd) (runtime.Result, error) {
	return runtime.Result{}, nil
}

// TestFormalCoverageUnknownProject covers SCENARIOS FV-13: an unconfigured project is the API's unknown-project error.
func TestFormalCoverageUnknownProject(t *testing.T) {
	c := formalCoverage{cfg: config.Config{}, runner: emptyRunner{}}
	if _, err := c.Properties(context.Background(), "nope"); !errors.Is(err, api.ErrFormalUnknownProject) {
		t.Errorf("error = %v, want ErrFormalUnknownProject", err)
	}
}
