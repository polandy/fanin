package doctor

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/polandy/fanin/internal/store"
)

// storeUnopened records the rows of a store that did not open: pending migrations are a warning, all else fails.
func (d *doctor) storeUnopened(path string, err error) {
	if !errors.Is(err, store.ErrSchemaOlder) {
		d.add(CheckStore, "", err)
		return
	}
	const why = "not read: the store has pending migrations"
	d.warn(CheckStore, "", err.Error())
	d.skip(CheckStoreEvents, "", why)
	d.res = append(d.res, d.storeBackups(path))
	d.skip(CheckStoreArchive, "", why)
}

// storeBackups builds the store-backups row: the pre-migration backup files next to the database and their total size.
func (d *doctor) storeBackups(path string) Result {
	files, err := store.ListMigrationBackups(path)
	if err != nil {
		return Result{Check: CheckStoreBackups, Status: Fail, Detail: d.scrub(err.Error())}
	}
	if len(files) == 0 {
		return Result{Check: CheckStoreBackups, Status: OK, Detail: "no pre-migration backups"}
	}
	var total int64
	names := make([]string, len(files))
	for i, f := range files {
		total += f.Size
		names[i] = fmt.Sprintf("%s %s", filepath.Base(f.Path), humanBytes(f.Size))
	}
	return Result{Check: CheckStoreBackups, Status: OK,
		Detail: fmt.Sprintf("%d files, %s total (keeps the newest %d): %s", len(files), humanBytes(total), store.MigrationBackupsKept, strings.Join(names, ", "))}
}
