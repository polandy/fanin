package store

import (
	"database/sql/driver"
	"errors"

	"modernc.org/sqlite"
)

// ErrNoPageCount is returned by Open with WithPageCount for a driver connection that cannot report its page reads.
var ErrNoPageCount = errors.New("store: driver connection lacks sqlite.DBStatus, needed to count pages; use modernc.org/sqlite")

// WithPageCount counts the database pages the store's connections read from the file (PageReads).
func WithPageCount() Option { return func(c *openConfig) { c.countPages = true } }

// PageReads counts the database pages the writer, the stats reader and the read pool have read from the file since
// Open; 0 without WithPageCount.
func (s *Store) PageReads() int64 {
	n := s.cache.pageReads.Load()
	if s.readerCache != nil {
		n += s.readerCache.pageReads.Load()
	}
	if s.reads != nil {
		n += s.reads.PageReads()
	}
	return n
}

// notePages adds the pages the connection read since the last call.
func (c *cacheConn) notePages() {
	if c.status == nil {
		return
	}
	// Status fails only for an op SQLite does not know, which DBStatusCacheMiss is not.
	if n, _, err := c.status.Status(sqlite.DBStatusCacheMiss, true); err == nil {
		c.owner.pageReads.Add(int64(n))
	}
}

// countedRows notes the connection's page reads when the rows of an unkept query close.
type countedRows struct {
	driver.Rows
	conn *cacheConn
}

// Close closes the rows, then counts what they read.
func (r *countedRows) Close() error {
	err := r.Rows.Close()
	r.conn.notePages()
	return err
}
