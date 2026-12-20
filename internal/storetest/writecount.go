package storetest

import (
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"

	// The read-only connection of WriteCount.
	_ "modernc.org/sqlite"
)

// WriteCount counts the write transactions, changed rows, events and Changed signal of a store (SCENARIOS SQ-26).
type WriteCount struct {
	db *sql.DB

	mu      sync.Mutex
	ops     map[string]int
	base    map[string]map[int64]string
	lastSeq int64
	changed <-chan struct{}
}

// Writes is what a store wrote since Mark; the zero value wrote nothing.
type Writes struct {
	// Ops counts the write transactions by op, as the store's write hook names them.
	Ops map[string]int
	// Rows counts the inserted, updated and deleted rows per table.
	Rows map[string]int
	// Events counts the appended events per type.
	Events map[model.EventType]int
	// Signalled says a Transition committed: Store.Changed fired.
	Signalled bool
}

// NewWriteCount reads the store file at path; give w.Hook to the store as its write hook, then call Mark.
func NewWriteCount(t testing.TB, path string) *WriteCount {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		t.Fatalf("storetest: open %s read-only: %v", path, err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("storetest: close the write count's reader: %v", err)
		}
	})
	return &WriteCount{db: db, ops: map[string]int{}}
}

// Hook is the store write hook that counts each write by op and lets it through.
func (w *WriteCount) Hook(_ int, op string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ops[op]++
	return nil
}

// Mark starts a count: it snapshots every table of the file, clears the ops and takes st.Changed.
func (w *WriteCount) Mark(t testing.TB, st *store.Store) {
	t.Helper()
	changed := st.Changed()
	base, seq, err := w.snapshot(t.Context())
	if err != nil {
		t.Fatalf("storetest: mark: %v", err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.base, w.lastSeq, w.changed, w.ops = base, seq, changed, map[string]int{}
}

// Since returns what the store wrote since the latest Mark.
func (w *WriteCount) Since(t testing.TB) Writes {
	t.Helper()
	now, _, err := w.snapshot(t.Context())
	if err != nil {
		t.Fatalf("storetest: since: %v", err)
	}
	events, err := w.eventsSince(t.Context())
	if err != nil {
		t.Fatalf("storetest: since: %v", err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	out := Writes{Ops: maps.Clone(w.ops), Rows: map[string]int{}, Events: events}
	for table := range unionKeys(w.base, now) {
		if n := rowDiff(w.base[table], now[table]); n > 0 {
			out.Rows[table] = n
		}
	}
	select {
	case <-w.changed:
		out.Signalled = true
	default:
	}
	return out
}

// Txs is the number of write transactions.
func (w Writes) Txs() int { return sum(w.Ops) }

// Empty says nothing was written: no write transaction, no changed row, no event and no Changed signal.
func (w Writes) Empty() bool {
	return w.Txs() == 0 && sum(w.Rows) == 0 && len(w.Events) == 0 && !w.Signalled
}

// String names every op, table and event type written, each with its count, sorted.
func (w Writes) String() string {
	events := map[string]int{}
	for typ, n := range w.Events {
		events[string(typ)] = n
	}
	return fmt.Sprintf("events %s; rows %s; write transactions %s; changed signalled %t",
		counts(events), counts(w.Rows), counts(w.Ops), w.Signalled)
}

// snapshot reads every row of every table by rowid, and the last event seq.
func (w *WriteCount) snapshot(ctx context.Context) (map[string]map[int64]string, int64, error) {
	tables, err := w.tables(ctx)
	if err != nil {
		return nil, 0, err
	}
	out := make(map[string]map[int64]string, len(tables))
	for table, keyless := range tables {
		rows, err := w.rows(ctx, table, keyless)
		if err != nil {
			return nil, 0, err
		}
		out[table] = rows
	}
	var seq int64
	if err := w.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&seq); err != nil {
		return nil, 0, fmt.Errorf("read the last event seq: %w", err)
	}
	return out, seq, nil
}

// tables lists the tables, each with whether it is WITHOUT ROWID.
func (w *WriteCount) tables(ctx context.Context) (out map[string]bool, err error) {
	rows, err := w.db.QueryContext(ctx, `SELECT name, sql LIKE '%WITHOUT ROWID%' FROM sqlite_master WHERE type = 'table'
		AND name NOT LIKE 'sqlite_%' AND sql NOT LIKE 'CREATE VIRTUAL%' ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list the tables: %w", err)
	}
	defer closeRows(rows, &err)
	out = map[string]bool{}
	for rows.Next() {
		var name string
		var keyless bool
		if err := rows.Scan(&name, &keyless); err != nil {
			return nil, fmt.Errorf("list the tables: %w", err)
		}
		out[name] = keyless
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the tables: %w", err)
	}
	return out, nil
}

// rows reads table as rowid to the printed row; a WITHOUT ROWID table is keyed by a hash of the row, so a changed
// row counts as one deleted and one added.
func (w *WriteCount) rows(ctx context.Context, table string, keyless bool) (out map[int64]string, err error) {
	q := `SELECT rowid, * FROM "` + table + `"`
	if keyless {
		q = `SELECT 0, * FROM "` + table + `"`
	}
	rows, err := w.db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("read table %s: %w", table, err)
	}
	defer closeRows(rows, &err)
	cols, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("read the columns of %s: %w", table, err)
	}
	out = map[int64]string{}
	for rows.Next() {
		var id int64
		vals := make([]any, len(cols)-1)
		dst := append([]any{&id}, make([]any, len(vals))...)
		for i := range vals {
			dst[i+1] = &vals[i]
		}
		if err := rows.Scan(dst...); err != nil {
			return nil, fmt.Errorf("read a row of %s: %w", table, err)
		}
		row := fmt.Sprintf("%q", vals)
		if keyless {
			h := fnv.New64a()
			h.Write([]byte(row))
			id = int64(h.Sum64())
		}
		out[id] = row
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read table %s: %w", table, err)
	}
	return out, nil
}

func (w *WriteCount) eventsSince(ctx context.Context) (out map[model.EventType]int, err error) {
	w.mu.Lock()
	seq := w.lastSeq
	w.mu.Unlock()
	rows, err := w.db.QueryContext(ctx, `SELECT type, COUNT(*) FROM events_v WHERE seq > ? GROUP BY type`, seq)
	if err != nil {
		return nil, fmt.Errorf("count the events after seq %d: %w", seq, err)
	}
	defer closeRows(rows, &err)
	out = map[model.EventType]int{}
	for rows.Next() {
		var typ string
		var n int
		if err := rows.Scan(&typ, &n); err != nil {
			return nil, fmt.Errorf("count the events after seq %d: %w", seq, err)
		}
		out[model.EventType(typ)] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count the events after seq %d: %w", seq, err)
	}
	return out, nil
}

// closeRows closes rows and sets *err to the close error unless it holds one already.
func closeRows(rows *sql.Rows, err *error) {
	if cerr := rows.Close(); cerr != nil && *err == nil {
		*err = fmt.Errorf("close rows: %w", cerr)
	}
}

// rowDiff counts the rows inserted into, updated in or deleted from before to get after.
func rowDiff(before, after map[int64]string) int {
	n := 0
	for id, row := range after {
		if old, ok := before[id]; !ok || old != row {
			n++
		}
	}
	for id := range before {
		if _, ok := after[id]; !ok {
			n++
		}
	}
	return n
}

func unionKeys[V any](a, b map[string]V) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

func sum(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

// counts prints m as "k=n, ..." sorted by key, or "none".
func counts(m map[string]int) string {
	if len(m) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		parts = append(parts, fmt.Sprintf("%s=%d", k, m[k]))
	}
	return strings.Join(parts, ", ")
}
