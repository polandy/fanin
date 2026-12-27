package herdr

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/polandy/fanin/internal/atomicfile"
	"github.com/polandy/fanin/internal/runtime"
)

const (
	shimMode    = 0o755
	shimDirMode = 0o700
)

// checkEndpoint refuses an endpoint run this adapter cannot start (SCENARIOS MC-17).
func (r *Runtime) checkEndpoint(s runtime.RunSpec) error {
	switch {
	case s.Endpoint == nil:
		return nil
	case s.Host != "":
		return fmt.Errorf("%w: agent %q has an endpoint on host %q; only worker_runtime hc starts it there",
			runtime.ErrInvalidSpec, s.Agent, s.Host)
	case r.cfg.ShimDir == "":
		return fmt.Errorf("%w: Config.ShimDir is empty for agent %q; set the directory of the claude wrapper",
			runtime.ErrInvalidSpec, s.Agent)
	}
	return s.Endpoint.Ready(true)
}

// prepareShell sets the PATH, the temp directory and the endpoint of the run in the shell of pane h.
func (r *Runtime) prepareShell(ctx context.Context, spec runtime.RunSpec, h runtime.RunHandle) error {
	if spec.PathDir != "" {
		if err := r.pathFirst(ctx, h, spec.PathDir); err != nil {
			return err
		}
	}
	if env := runtime.ClaudeTempEnv(spec.TempDir); len(env) > 0 {
		if _, err := r.herdr(ctx, h.Host, "pane", "run", h.Pane, exports(env)); err != nil {
			return fmt.Errorf("cannot set the temp directory %s in pane %s: %w", spec.TempDir, h.Pane, err)
		}
	}
	if spec.Endpoint == nil {
		return nil
	}
	if err := r.writeShim(); err != nil {
		return err
	}
	if err := r.pathFirst(ctx, h, "'"+fishQuote.Replace(r.cfg.ShimDir)+"'"); err != nil {
		return err
	}
	if _, err := r.herdr(ctx, h.Host, "pane", "run", h.Pane, exports(spec.Endpoint.Env())); err != nil {
		return fmt.Errorf("cannot set the endpoint in pane %s: %w", h.Pane, err)
	}
	return nil
}

func (r *Runtime) pathFirst(ctx context.Context, h runtime.RunHandle, dir string) error {
	if _, err := r.herdr(ctx, h.Host, "pane", "run", h.Pane, fmt.Sprintf(PathCommand, dir)); err != nil {
		return fmt.Errorf("cannot put %s on PATH in pane %s: %w", dir, h.Pane, err)
	}
	return nil
}

// writeShim writes the claude wrapper, since herdr starts the claude it finds on PATH.
func (r *Runtime) writeShim() error {
	if err := os.MkdirAll(r.cfg.ShimDir, shimDirMode); err != nil {
		return fmt.Errorf("herdr: create the wrapper directory %s: %w", r.cfg.ShimDir, err)
	}
	shim := filepath.Join(r.cfg.ShimDir, runtime.KindClaude)
	if err := atomicfile.Write(shim, []byte(runtime.EndpointShim), shimMode); err != nil {
		return fmt.Errorf("herdr: write the claude wrapper: %w", err)
	}
	return nil
}
