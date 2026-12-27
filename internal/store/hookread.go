package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"

	sqlite "modernc.org/sqlite"
)

// The read pool: reads that run beside the writer instead of behind it.
//
// Open's handle has one connection (SetMaxOpenConns(1)), so every statement on
// it waits for the one before it, reads included. A walk over the event log
// holds that connection for as long as the walk takes: 2.1 to 2.9 s for each of
// the gardener's two upkeep walks, measured over 95,000 events. A hook queued
// behind it runs out of time (pre-tool-use has 500 ms) and answers the plain
// ack, so the Bash call runs unchecked, and a features override read that runs
// out of time falls back to the file/env config.
//
// WAL lets readers run beside the writer. So each handle Open returns carries
// a pool of read-only connections (mode=ro) on the same file, opened on the
// first read that asks for it and closed by the handle's own Close (the
// writer's connector is an io.Closer, which database/sql calls). readHandle
// returns that pool for a handle Open returned, and the handle itself for any
// other: OpenExisting's, a filtered view, a pool handle.
//
// What a read through the pool sees: the last commit when its statement
// starts. A store function that takes the *sql.DB runs outside any transaction
// on it (a transaction holds the one connection), so every write its caller
// committed first is seen. The reads that use it: the long walks that kept the
// hooks waiting, and every lookup Bash's pre-tool-use makes within its 500 ms,
// from the peer_auth edge on: the features override, the repo map, the leases
// on the caller's chain and a restricted account's reach, the sessions the
// hook's id names and what they hold (leases, grants, agent processes), the
// conversation's clearance, the fences, and the matched memories, their
// triggers and their owner confirmations; the TCP edge's reads of a paired
// device's row (DeviceByKey, DeviceByID, DeviceBySecret); what a prompt's and a
// turn end's hook read before they answer (the scope's memories, the plans and
// the ready tasks, what waits for the conversation, the settings); a repo
// lock's rows, which a waiting ask reads every few seconds. Writes never do:
// the pool cannot write, and a write sent to it fails.
//
// The reads that are long at an owner's size -- the walks over the event log,
// usage totals, a backup's counts and fingerprint, the gardener's passes --
// have connections of their own (walkHandle). Any agent may ask for usage
// totals, so in one pool with the hooks' lookups a few of them at once would
// hold every connection, and a command's rules check would run out of time and
// let the command through. A read of either pool never waits for the other's.

// readPoolConns bounds the pool of the short reads: a console page and a few
// hook lookups at once. walkPoolConns bounds the long reads': more of them at
// once take turns.
const (
	readPoolConns = 4
	walkPoolConns = 2
)

// readPoolRetry is how long a pool that could not open waits before the next
// read tries again. Until then reads use the writer, as before the pool.
const readPoolRetry = time.Minute

// readHandle returns the handle a read that must not hold db's one connection
// uses: the read pool of a handle Open returned, or db itself.
func readHandle(db *sql.DB) *sql.DB {
	return poolHandle(db, func(d poolDriver) *readPool { return d.reads })
}

// walkHandle is readHandle for a read that may take long: it returns the pool
// such reads share, so none of them holds a connection a hook's lookup needs.
func walkHandle(db *sql.DB) *sql.DB {
	return poolHandle(db, func(d poolDriver) *readPool { return d.walks })
}

// poolHandle returns the handle of the pool of db that which names, or db
// itself.
func poolHandle(db *sql.DB, which func(poolDriver) *readPool) *sql.DB {
	d, ok := db.Driver().(poolDriver)
	if !ok {
		return db
	}
	p := which(d)
	if p == nil {
		return db
	}
	if r := p.handle(); r != nil {
		return r
	}
	return db
}

// readDSN is the pool's connection string: read-only, and no journal_mode
// pragma, which a read-only connection cannot set (the writer already did).
func readDSN(dbPath string) string {
	return "file:" + url.PathEscape(dbPath) +
		"?mode=ro&_pragma=busy_timeout(5000)&_pragma=mmap_size(268435456)"
}

// writerConnector opens the writer's connections, as sql.Open would, and
// carries the read pools: its driver names them (readHandle, walkHandle), and
// its Close closes them with the handle.
type writerConnector struct {
	driver.Connector
	reads, walks *readPool
}

// newWriterConnector builds the writer's connector over dbPath's DSN.
func newWriterConnector(dbPath string) (*writerConnector, error) {
	c, err := sqlite.NewConnector(dsn(dbPath))
	if err != nil {
		return nil, err
	}
	return &writerConnector{Connector: c,
		reads: &readPool{dsn: readDSN(dbPath), conns: readPoolConns},
		walks: &readPool{dsn: readDSN(dbPath), conns: walkPoolConns}}, nil
}

// Driver names the read pools beside the driver itself.
func (c *writerConnector) Driver() driver.Driver {
	return poolDriver{Driver: c.Connector.Driver(), reads: c.reads, walks: c.walks}
}

// Close closes the read pools. database/sql calls it from the handle's Close,
// after the writer's own connections. The last connection to close a WAL
// database checkpoints it and removes the WAL file, and a read-only one cannot:
// so when a pool was open, a writer connection is opened and closed once
// more, and the handle leaves the file as it did before the pool, with no WAL
// beside it.
func (c *writerConnector) Close() error {
	used, err := c.reads.close()
	walked, werr := c.walks.close()
	err = errors.Join(err, werr)
	if !used && !walked {
		return err
	}
	// Close runs at shutdown, never inside a request: there is no context to
	// derive from, and the driver honors one only until the open begins.
	conn, cerr := c.Connect(context.Background())
	if cerr != nil {
		return errors.Join(err, fmt.Errorf("store: read pool: last checkpoint: %w", cerr))
	}
	if cerr := conn.Close(); cerr != nil {
		return errors.Join(err, fmt.Errorf("store: read pool: last checkpoint: %w", cerr))
	}
	return err
}

// poolDriver is the writer's driver as its handle reports it: the sqlite
// driver, and the read pools that go with the handle.
type poolDriver struct {
	driver.Driver
	reads, walks *readPool
}

// readPool is one read-only handle beside a writer, opened on first use, of at
// most conns connections.
type readPool struct {
	dsn   string
	conns int

	mu       sync.Mutex
	db       *sql.DB
	closed   bool
	failedAt time.Time
}

// handle returns the pool's handle, opening it on first use, or nil while it
// cannot open (the caller reads through the writer) or once it is closed (the
// writer is closed too, and says so).
func (p *readPool) handle() *sql.DB {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	if p.db != nil {
		return p.db
	}
	if !p.failedAt.IsZero() && time.Since(p.failedAt) < readPoolRetry {
		return nil
	}
	db, err := p.open()
	if err != nil {
		p.failedAt = time.Now()
		return nil
	}
	p.db, p.failedAt = db, time.Time{}
	return db
}

// open opens the pool and its first connection, so a file a read-only
// connection cannot open fails here, where the writer can take the read over.
func (p *readPool) open() (*sql.DB, error) {
	db, err := sql.Open("sqlite", p.dsn)
	if err != nil {
		return nil, fmt.Errorf("store: read pool: %w", err)
	}
	db.SetMaxOpenConns(p.conns)
	db.SetMaxIdleConns(p.conns)
	// As openView does: opening a local file takes no context (the driver
	// honors one only until the open begins).
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: read pool: %w", err)
	}
	return db, nil
}

// close closes the pool for good (a later read uses the closed writer) and
// reports whether it was open.
func (p *readPool) close() (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	if p.db == nil {
		return false, nil
	}
	err := p.db.Close()
	p.db = nil
	if err != nil {
		return true, fmt.Errorf("store: read pool: close: %w", err)
	}
	return true, nil
}
