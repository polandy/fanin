package doctor

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/archive"
	"github.com/polandy/fanin/internal/store"
)

// CheckStoreArchive lists the archive files, their total size and the archived task count (OB-44).
const CheckStoreArchive = "store-archive"

// storeArchive builds the store-archive row: the archive files beside the database, their total size and how many
// archived tasks the store keeps a tombstone of (SCENARIOS OB-44).
func (d *doctor) storeArchive(st *store.Store, path string) Result {
	dir := archive.DirOf(path)
	files, err := archive.Dir{Path: dir}.Files()
	if err != nil {
		return Result{Check: CheckStoreArchive, Status: Fail, Detail: d.scrub(err.Error())}
	}
	tombs, err := st.TombstoneCount(context.Background())
	if err != nil {
		return Result{Check: CheckStoreArchive, Status: Fail, Detail: d.scrub(err.Error())}
	}
	var total int64
	for _, f := range files {
		total += f.Bytes
	}
	return Result{Check: CheckStoreArchive, Status: OK, Detail: fmt.Sprintf("%d archived tasks in %d files, %s total, in %s; "+
		"'fanin archive verify' reads them back", tombs, len(files), humanBytes(total), dir)}
}
