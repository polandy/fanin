package main

import (
	"context"
	"fmt"
	"os"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/runtmp"
	"github.com/polandy/fanin/internal/sched"
)

// runTempOf keeps the runs' temp directories below d.tempBase and, over ssh, on the worker hosts; nil without a base.
func runTempOf(live config.Source, d deps) sched.RunTemp {
	if d.tempBase == "" {
		return nil
	}
	hosts := pushHosts(live, runnerOf(d))
	return runtmp.Dirs{Base: d.tempBase, UID: os.Getuid(), Hosts: func(name string) (runtime.Runner, error) {
		h, err := hosts(name)
		if err != nil {
			return nil, err
		}
		return h.Runner, nil
	}}
}

// verifyTemp makes the sub-directory a run's fanin_verify steps use; nil without t.
func verifyTemp(t sched.RunTemp) func(context.Context, string, model.RunID) (string, error) {
	if t == nil {
		return nil
	}
	return func(ctx context.Context, host string, run model.RunID) (string, error) {
		return t.Make(ctx, host, run, runtmp.VerifySub)
	}
}

// agentTemp makes the temp directory of a review or verify run of run, which fanind starts on its own host; "" without t.
func agentTemp(ctx context.Context, t sched.RunTemp, run model.RunID) (string, error) {
	if t == nil {
		return "", nil
	}
	dir, err := t.Make(ctx, config.HostLocal, run, "")
	if err != nil {
		return "", fmt.Errorf("fanind: temp directory of run %s: %w", run, err)
	}
	return dir, nil
}
