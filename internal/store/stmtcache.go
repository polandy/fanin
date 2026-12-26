package store

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"modernc.org/sqlite"
)

// maxCachedStmts bounds the statements one connection keeps prepared; a query past it is prepared for each run.
const maxCachedStmts = 256

// baseConn is what the store needs from a driver connection: the cache wraps the query and exec paths and forwards
// the rest.
type baseConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.QueryerContext
	driver.ExecerContext
	driver.SessionResetter
	driver.Validator
	driver.Pinger
}

// baseStmt is what the cache needs from a driver statement.
type baseStmt interface {
	driver.Stmt
	driver.StmtQueryContext
	driver.StmtExecContext
}

// cacheConnector opens connections that keep one prepared statement per query text, since parsing the SQL is
// most of a query's cost (SCENARIOS SQ-1).
type cacheConnector struct {
	driver.Connector
	// prepares counts the statements its connections prepared and kept.
	prepares atomic.Int64
	// queries counts the queries its connections ran.
	queries atomic.Int64
	// countPages makes its connections add the pages they read to pageReads.
	countPages bool
	pageReads  atomic.Int64
	// readHook is the store's test-only read hook; nil runs every query.
	readHook func(query string) error
}

// Connect opens a driver connection and wraps it with a statement cache.
func (c *cacheConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	base, ok := conn.(baseConn)
	if !ok {
		return nil, errors.Join(fmt.Errorf("store: driver connection %T lacks the context query, exec and session "+
			"methods; use modernc.org/sqlite", conn), conn.Close())
	}
	cc := &cacheConn{baseConn: base, owner: c, stmts: map[string]*cachedStmt{}}
	if c.countPages {
		if cc.status, ok = conn.(sqlite.DBStatus); !ok {
			return nil, errors.Join(fmt.Errorf("%w: %T", ErrNoPageCount, conn), conn.Close())
		}
	}
	return cc, nil
}

// cacheConn is one connection with its kept statements. database/sql never uses a connection from two goroutines
// at once, so its fields need no lock.
type cacheConn struct {
	baseConn
	owner *cacheConnector
	stmts map[string]*cachedStmt
	// status reports the page reads; nil counts none.
	status sqlite.DBStatus
}

// cachedStmt is a kept statement; busy while rows it returned are open.
type cachedStmt struct {
	stmt baseStmt
	busy bool
}

// stmt returns the kept statement for query, preparing and keeping it on first use; nil means run query unkept.
func (c *cacheConn) stmt(ctx context.Context, query string) (*cachedStmt, error) {
	if s, ok := c.stmts[query]; ok {
		if s.busy {
			return nil, nil
		}
		return s, nil
	}
	if len(c.stmts) >= maxCachedStmts || multiStatement(query) {
		return nil, nil
	}
	ds, err := c.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	bs, ok := ds.(baseStmt)
	if !ok {
		return nil, errors.Join(fmt.Errorf("store: driver statement %T lacks the context query and exec methods; "+
			"use modernc.org/sqlite", ds), ds.Close())
	}
	s := &cachedStmt{stmt: bs}
	c.stmts[query] = s
	c.owner.prepares.Add(1)
	return s, nil
}

// multiStatement reports whether query holds more than one statement; the driver runs those only unkept.
func multiStatement(query string) bool {
	return strings.Contains(strings.TrimRight(query, "; \t\r\n"), ";")
}

// QueryContext runs query through its kept statement; the statement stays busy until the rows close.
func (c *cacheConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.owner.queries.Add(1)
	if h := c.owner.readHook; h != nil {
		if err := h(query); err != nil {
			return nil, fmt.Errorf("store: read: %w", err)
		}
	}
	s, err := c.stmt(ctx, query)
	if err != nil {
		return nil, err
	}
	if s == nil {
		rows, err := c.baseConn.QueryContext(ctx, query, args)
		if err != nil || c.status == nil {
			return rows, err
		}
		return &countedRows{Rows: rows, conn: c}, nil
	}
	rows, err := s.stmt.QueryContext(ctx, args)
	if err != nil {
		return nil, err
	}
	s.busy = true
	return &cachedRows{Rows: rows, stmt: s, conn: c}, nil
}

// ExecContext runs query through its kept statement.
func (c *cacheConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	s, err := c.stmt(ctx, query)
	if err != nil {
		return nil, err
	}
	defer c.notePages()
	if s == nil {
		return c.baseConn.ExecContext(ctx, query, args)
	}
	return s.stmt.ExecContext(ctx, args)
}

// Close finalizes the kept statements, then closes the connection.
func (c *cacheConn) Close() error {
	var errs []error
	for q, s := range c.stmts {
		if err := s.stmt.Close(); err != nil {
			errs = append(errs, fmt.Errorf("store: close statement %q: %w", q, err))
		}
	}
	clear(c.stmts)
	return errors.Join(append(errs, c.baseConn.Close())...)
}

// cachedRows frees its statement for the next run when it closes.
type cachedRows struct {
	driver.Rows
	stmt *cachedStmt
	conn *cacheConn
}

// Close closes the rows and frees the statement.
func (r *cachedRows) Close() error {
	r.stmt.busy = false
	err := r.Rows.Close()
	r.conn.notePages()
	return err
}
