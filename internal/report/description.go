package report

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// DescriptionTimeout bounds the read of a done_pr's PR description.
const DescriptionTimeout = 20 * time.Second

// ErrDescription is a done_pr whose PR description misses decisions; a head is refused once (SCENARIOS AW-66).
var ErrDescription = errors.New("report: PR description misses decisions")

var errDescriptionSlow = fmt.Errorf("report: no PR description within %s", DescriptionTimeout)

const descriptionRefusedDetail = "report: done_pr refused, the PR description misses decisions"

// DescriptionCheck says which decisions of run the description of PR pr does not carry, and the head it read.
type DescriptionCheck interface {
	Missing(ctx context.Context, run model.Run, pr int) (model.DescriptionRead, error)
}

// CheckDescriptions makes Report refuse a done_pr once per PR head while c misses items; nil checks nothing. Call it
// before the service takes reports.
func (s *Service) CheckDescriptions(c DescriptionCheck) { s.descriptions = c }

// Bound is c with each read cut off after DescriptionTimeout on clk, for callers that have no bound of their own.
func Bound(c DescriptionCheck, clk clock.Clock) DescriptionCheck { return bounded{c: c, clk: clk} }

type bounded struct {
	c   DescriptionCheck
	clk clock.Clock
}

func (b bounded) Missing(ctx context.Context, run model.Run, pr int) (model.DescriptionRead, error) {
	return boundedMissing(ctx, b.clk, b.c, run, pr)
}

// refuseDescription is ErrDescription for a done_pr of a current run whose PR description misses decisions and whose
// head was not refused before. A description that cannot be read passes: the review decides.
func (s *Service) refuseDescription(ctx context.Context, id model.RunID, token string, pr int) error {
	if s.descriptions == nil {
		return nil
	}
	var (
		run     model.Run
		project string
		check   bool
	)
	err := s.st.Quiet(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		run, project, check, err = unchecked(ctx, tx, id, token, "")
		return err
	})
	if err != nil || !check {
		return err
	}
	log := s.log.With("task_id", string(run.TaskID), "run_id", string(id), "project", project, "pr", pr)
	read, err := boundedMissing(ctx, s.clock, s.descriptions, run, pr)
	if err != nil {
		log.WarnContext(ctx, "report: PR description unread, done_pr accepted", "error", err)
		return nil
	}
	missing := read.Missing
	if len(missing) == 0 {
		return nil
	}
	key := cmp.Or(read.Head, model.AttrTrue)
	kept := false
	err = s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, project, check, err := unchecked(ctx, tx, id, token, key)
		if err != nil || !check {
			return err
		}
		seq, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: project, TaskID: run.TaskID,
			RunID: id, Detail: descriptionRefusedDetail,
			Attrs: model.Attrs{model.AttrDescriptionRefused: key}})
		// seq 0 is an event the write budget dropped: a refusal that cannot be kept is not made.
		kept = seq != 0
		return err
	})
	if err != nil || !kept {
		return err
	}
	log.InfoContext(ctx, "report: done_pr refused, decisions missing", "missing", len(missing))
	return fmt.Errorf("%w: %s, then report done_pr again", ErrDescription, faninmcp.MissingDecisionsText(missing))
}

// unchecked returns run id and its project; check is true when token is the run's, the run is current and has not
// ended, and was not refused before for head key ("" asks only the first three). The report's own transaction answers
// every other case.
func unchecked(ctx context.Context, tx *store.Tx, id model.RunID, token, key string) (model.Run, string, bool, error) {
	run, err := tx.Run(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return model.Run{}, "", false, nil
	}
	if err != nil || token == "" || !run.Token.Equal(token) || run.State.Terminal() {
		return run, "", false, err
	}
	latest, err := tx.LatestRun(ctx, run.TaskID)
	if err != nil || latest.ID != id {
		return run, "", false, err
	}
	task, err := tx.Task(ctx, run.TaskID)
	if err != nil {
		return run, "", false, err
	}
	events, err := tx.TaskEventsOfType(ctx, run.TaskID, model.EventProgress)
	if err != nil {
		return run, "", false, err
	}
	for _, ev := range events {
		if ev.RunID == id && key != "" && ev.Attrs[model.AttrDescriptionRefused] == key {
			return run, task.Project, false, nil
		}
	}
	return run, task.Project, true, nil
}

// boundedMissing asks c, cancelled after DescriptionTimeout on clk.
func boundedMissing(ctx context.Context, clk clock.Clock, c DescriptionCheck, run model.Run,
	pr int) (model.DescriptionRead, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	deadline := clk.After(DescriptionTimeout)
	safego.Go(ctx, slog.Default(), func(ctx context.Context) {
		select {
		case <-deadline:
			cancel(errDescriptionSlow)
		case <-ctx.Done():
		}
	})
	read, err := c.Missing(ctx, run, pr)
	if err != nil && errors.Is(context.Cause(ctx), errDescriptionSlow) {
		err = fmt.Errorf("%w: %w", errDescriptionSlow, err)
	}
	return read, err
}
