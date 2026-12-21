package resultwatch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// Source lists the open tasks and their runs; *store.Store is the real one.
type Source interface {
	OpenTasks(ctx context.Context) ([]model.Task, error)
	Runs(ctx context.Context, task model.TaskID) ([]model.Run, error)
}

// Reports stores a worker's result; *report.Service is the real one.
type Reports interface {
	Report(ctx context.Context, id model.RunID, token string, res model.Result) error
}

// Feeder hands the result.json of each live run to Reports, the same path as fanin_report (SCENARIOS AW-42).
// Only Run's goroutine touches it.
type Feeder struct {
	Store   Source
	Reports Reports
	Clock   clock.Clock
	Log     *slog.Logger
	// RunsDir holds one directory per run, named by the run ID.
	RunsDir string
	// Read reads a run's result.json; nil is LocalRead.
	Read ReadFunc
	// Every is the pause between passes; not above 0 is DefaultEvery.
	Every time.Duration
	// refused is the last warning per run, so a refused file is logged once until it changes.
	refused map[model.RunID]string
}

// Feed reads the result.json of every run that is neither ended nor reported. A stored report removes the file; a
// refused one stays for the worker to fix and is logged. Only a failed store read is returned.
func (f *Feeder) Feed(ctx context.Context) error {
	tasks, err := f.Store.OpenTasks(ctx)
	if err != nil {
		return fmt.Errorf("resultwatch: read the open tasks: %w", err)
	}
	live := map[model.RunID]bool{}
	var errs []error
	for _, t := range tasks {
		runs, err := f.Store.Runs(ctx, t.ID)
		if err != nil {
			errs = append(errs, fmt.Errorf("resultwatch: read the runs of %s: %w", t.ID, err))
			continue
		}
		for _, run := range runs {
			if run.State.Terminal() || run.State == model.RunReported {
				continue
			}
			live[run.ID] = true
			if err := f.feed(ctx, run); err != nil {
				f.refuse(ctx, t, run, err)
				continue
			}
			delete(f.refused, run.ID)
		}
	}
	for id := range f.refused {
		if !live[id] {
			delete(f.refused, id)
		}
	}
	return errors.Join(errs...)
}

// feed reports run's result.json when there is one and removes it once the store holds the result.
func (f *Feeder) feed(ctx context.Context, run model.Run) error {
	dir := filepath.Join(f.RunsDir, string(run.ID))
	read := f.Read
	if read == nil {
		read = LocalRead
	}
	file, ok, err := Read(ctx, read, dir)
	if err != nil || !ok {
		return err
	}
	res, err := report.FromWire(file.Report)
	if err != nil {
		return err
	}
	if err := f.Reports.Report(ctx, run.ID, file.Token, res); err != nil && !errors.Is(err, report.ErrResultStands) {
		return err
	}
	f.logger().InfoContext(ctx, "resultwatch: result.json reported", "task_id", run.TaskID, "run_id", run.ID,
		"kind", res.Kind)
	path := filepath.Join(dir, faninmcp.ResultFileName)
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("resultwatch: remove the reported %s: %w; remove it by hand before the run reports again",
			path, err)
	}
	return nil
}

func (f *Feeder) refuse(ctx context.Context, t model.Task, run model.Run, err error) {
	if f.refused == nil {
		f.refused = map[model.RunID]string{}
	}
	if f.refused[run.ID] == err.Error() {
		return
	}
	f.refused[run.ID] = err.Error()
	f.logger().WarnContext(ctx, "resultwatch: result.json refused", "project", t.Project, "task_id", t.ID,
		"run_id", run.ID, "error", err)
}

// Run feeds now and then every Every until ctx ends; a failed store read is logged and tried again next time.
func (f *Feeder) Run(ctx context.Context) {
	every := f.Every
	if every <= 0 {
		every = DefaultEvery
	}
	for {
		if err := f.Feed(ctx); err != nil && ctx.Err() == nil {
			f.logger().ErrorContext(ctx, "resultwatch: runs unread, their result.json waits", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-f.Clock.After(every):
		}
	}
}

func (f *Feeder) logger() *slog.Logger {
	if f.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return f.Log
}
