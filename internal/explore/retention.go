package explore

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const hoursPerDay = 24

type keptDir struct {
	dir      string
	lastSeen time.Time
	size     int64
}

// prune deletes the run directories of a project's findings past keep_days after last_seen, then the oldest above
// keep_bytes (SCENARIOS EX-18); a failure is logged.
func (r *Runner) prune(ctx context.Context, t Target) {
	fs, err := r.Store.ListFindings(ctx, t.Project)
	if err != nil {
		r.log().ErrorContext(ctx, "explore: list findings for retention", "project", t.Project, "err", err)
		return
	}
	limit, err := ParseSize(t.Explore.KeepBytes)
	if err != nil {
		r.log().ErrorContext(ctx, "explore: keep_bytes unreadable; nothing pruned", "project", t.Project, "err", err)
		return
	}
	byDir := map[string]*keptDir{}
	for _, f := range fs {
		dir := filepath.Dir(f.TracePath)
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		k := byDir[dir]
		if k == nil {
			k = &keptDir{dir: dir, size: dirSize(dir)}
			byDir[dir] = k
		}
		if f.LastSeen.After(k.lastSeen) {
			k.lastSeen = f.LastSeen
		}
	}
	dirs := make([]*keptDir, 0, len(byDir))
	for _, k := range byDir {
		dirs = append(dirs, k)
	}
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].lastSeen.Before(dirs[j].lastSeen) })
	cutoff := r.Clock.Now().Add(-time.Duration(t.Explore.KeepDays) * hoursPerDay * time.Hour)
	var total int64
	for _, k := range dirs {
		total += k.size
	}
	for _, k := range dirs {
		if k.lastSeen.Before(cutoff) || total > limit {
			total -= k.size
			r.remove(ctx, t.Project, k.dir)
		}
	}
}

// remove renames dir out of the way, then deletes it, so a reader never sees half a run directory.
func (r *Runner) remove(ctx context.Context, project, dir string) {
	gone := filepath.Join(filepath.Dir(dir), ".gone-"+filepath.Base(dir))
	if err := os.Rename(dir, gone); err != nil {
		r.log().ErrorContext(ctx, "explore: retire a run directory", "project", project, "dir", dir, "err", err)
		return
	}
	if err := os.RemoveAll(gone); err != nil {
		r.log().ErrorContext(ctx, "explore: delete a run directory", "project", project, "dir", gone, "err", err)
	}
}

func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			n += fi.Size()
		}
		return nil
	})
	return n
}
