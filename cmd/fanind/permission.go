package main

import (
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/permission"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/store"
)

// usePermissions gives the hooks the service that approves a worker's permission prompts from its project's allowlist
// and asks the owner about the rest (PM-3, PM-4).
func usePermissions(cfg config.Source, reports *report.Service, st *store.Store, svc *owner.Service, log *slog.Logger) error {
	allow := func(project string) ([]string, bool) {
		p, ok := cfg.Current().Project(project)
		return p.Permissions.Allow, ok
	}
	p, err := permission.New(permission.Deps{Allow: allow, Runs: reports, Questions: svc, Store: st, Log: log})
	if err != nil {
		return err
	}
	reports.UsePermissions(p)
	return nil
}
