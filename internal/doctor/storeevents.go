package doctor

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/store"
)

// eventsWindow is the span of the per-type event counts.
const eventsWindow = time.Hour

// shownTypes caps how many event types the row lists, most frequent first.
const shownTypes = 8

// storeEvents builds the store-events row: the size of the database with its journal and the events of the last
// hour per type.
func (d *doctor) storeEvents(st *store.Store, path string) Result {
	size, err := dbSize(path)
	if err != nil {
		return Result{Check: CheckStoreEvents, Status: Fail, Detail: d.scrub(err.Error())}
	}
	rates, err := st.EventRates(context.Background(), clock.Real{}.Now().Add(-eventsWindow))
	if err != nil {
		return Result{Check: CheckStoreEvents, Status: Fail, Detail: d.scrub(err.Error())}
	}
	mode, err := st.AutoVacuum(context.Background())
	if err != nil {
		return Result{Check: CheckStoreEvents, Status: Fail, Detail: d.scrub(err.Error())}
	}
	parts := []string{"db " + humanBytes(size), autoVacuumLabel(mode), "last hour:"}
	if len(rates) == 0 {
		parts = append(parts, "no events")
	}
	for i, r := range rates {
		if i == shownTypes {
			parts = append(parts, fmt.Sprintf("and %d more types", len(rates)-shownTypes))
			break
		}
		parts = append(parts, fmt.Sprintf("%s %d", r.Type, r.Count))
	}
	return Result{Check: CheckStoreEvents, Status: OK, Detail: strings.Join(parts, " ")}
}

// dbSize adds the database file and its write-ahead log; a missing log is no error.
func dbSize(path string) (int64, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, fmt.Errorf("size of %s: %w", path, err)
	}
	size := fi.Size()
	if wal, err := os.Stat(path + "-wal"); err == nil {
		size += wal.Size()
	}
	return size, nil
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGT"[exp])
}

// autoVacuumLabel names the auto_vacuum mode; mode 0 says how to get the pages back.
func autoVacuumLabel(mode int) string {
	switch mode {
	case store.AutoVacuumIncremental:
		return "auto_vacuum incremental"
	case store.AutoVacuumNone:
		return "auto_vacuum none (stop fanind and run VACUUM once, see docs/user/operation.md)"
	}
	return fmt.Sprintf("auto_vacuum mode %d", mode)
}
