package doctor

import (
	"context"
	"fmt"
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
func (d *doctor) storeEvents(st *store.Store, _ string) Result {
	ctx := context.Background()
	size, err := st.Size(ctx)
	if err != nil {
		return Result{Check: CheckStoreEvents, Status: Fail, Detail: d.scrub(err.Error())}
	}
	rates, err := st.EventRates(ctx, clock.Real{}.Now().Add(-eventsWindow))
	if err != nil {
		return Result{Check: CheckStoreEvents, Status: Fail, Detail: d.scrub(err.Error())}
	}
	tableBytes, hasBytes, err := st.TableBytes(ctx)
	if err != nil {
		return Result{Check: CheckStoreEvents, Status: Fail, Detail: d.scrub(err.Error())}
	}
	mode, err := st.AutoVacuum(ctx)
	if err != nil {
		return Result{Check: CheckStoreEvents, Status: Fail, Detail: d.scrub(err.Error())}
	}
	parts := []string{"db " + humanBytes(size.FileBytes()), autoVacuumLabel(mode), "free " + humanBytes(size.FreeBytes()), "wal " + humanBytes(size.WALBytes), "rows"}
	for _, table := range store.SizeTables {
		parts = append(parts, fmt.Sprintf("%s %d", table, size.Rows[table]))
	}
	if hasBytes {
		parts = append(parts, "bytes")
		for _, table := range store.SizeTables {
			parts = append(parts, table+" "+humanBytes(tableBytes[table]))
		}
	}
	parts = append(parts, "last hour:")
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
