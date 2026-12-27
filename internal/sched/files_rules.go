package sched

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// CarryRules adds the repository's own deny and ask rules to the run's settings, since an endpoint run does not load
// the repository's settings files (SCENARIOS MC-23). It needs the worktree, so it runs after Prepare.
func (f Files) CarryRules(ctx context.Context, p config.Project, run model.RunID, worktree string) error {
	var (
		remote RemoteHost
		rules  runtime.RepoRules
		err    error
	)
	dir := f.RunDir(run)
	if isRemote(p) {
		if remote, err = f.remoteOf(p); err != nil {
			return err
		}
		dir = path.Join(remote.Workdir, RemoteRunsDir, string(run))
		rules, err = runtime.RemoteRepoRules(ctx, remote.FS, worktree)
	} else {
		rules, err = runtime.LocalRepoRules(worktree)
	}
	if err != nil {
		return fmt.Errorf("sched: carry the repository's rules over to %s: %w", run, err)
	}
	if rules.Empty() {
		return nil
	}
	settings, err := f.readSettings(ctx, p, remote, dir)
	if err != nil {
		return fmt.Errorf("sched: read the settings of %s in %s: %w", run, dir, err)
	}
	settings.Permissions.Deny = append(settings.Permissions.Deny, rules.Deny...)
	settings.Permissions.Ask = append(settings.Permissions.Ask, rules.Ask...)
	return f.put(ctx, p, remote, dir, SettingsName, "settings", run, settings)
}

// readSettings reads back the settings file Prepare wrote into dir.
func (f Files) readSettings(ctx context.Context, p config.Project, remote RemoteHost, dir string) (claudeSettings,
	error) {
	var (
		s    claudeSettings
		data []byte
		err  error
	)
	if isRemote(p) {
		ok := false
		if data, ok, err = remote.FS.ReadFile(ctx, path.Join(dir, SettingsName)); err == nil && !ok {
			err = fmt.Errorf("on host %s: %w", p.Host, os.ErrNotExist)
		}
	} else {
		data, err = os.ReadFile(filepath.Join(dir, SettingsName))
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(data, &s)
}
