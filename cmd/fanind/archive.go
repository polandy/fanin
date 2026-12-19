package main

import (
	"context"
	"io"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/archive"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// archiveOpener opens an archived task from the archive directory beside the store at storePath (OB-41).
func archiveOpener(st *store.Store, storePath string) api.ArchiveOpener {
	dir := archive.Dir{Path: archive.DirOf(storePath)}
	return func(ctx context.Context, id model.TaskID) (api.Source, io.Closer, error) {
		v, err := st.ArchivedTask(ctx, id, dir)
		if err != nil {
			return nil, nil, err
		}
		return v.Reader(), v, nil
	}
}
