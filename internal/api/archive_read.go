package api

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// ArchiveOpener opens an archived task as a Source that holds its rows; close releases it. A task that was never
// archived is store.ErrNotFound; an unreadable archive is any other error (SCENARIOS OB-41).
type ArchiveOpener func(ctx context.Context, id model.TaskID) (src Source, close io.Closer, err error)

// archivedDetail builds the task detail of an archived task from its archive line, with the same reads as a live
// task, so the answer is the same before and after archiving (SCENARIOS OB-41).
func (s *Server) archivedDetail(ctx context.Context, id model.TaskID) (_ wire.TaskDetail, err error) {
	src, closer, err := s.cfg.Archive(ctx, id)
	if err != nil {
		return wire.TaskDetail{}, fmt.Errorf("read archived task %q: %w", id, err)
	}
	defer func() {
		if cerr := closer.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("close archived task %q: %w", id, cerr))
		}
	}()
	view := &Server{cfg: s.cfg, unparsed: map[int64]bool{}}
	view.cfg.Source = src
	return buildTaskDetail(ctx, view, id)
}
