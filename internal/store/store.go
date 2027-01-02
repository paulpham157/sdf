// Package store is a SQLite file of flattened OTLP records.
//
// The schema matches the Python receiver, including the trace_id, span_id,
// and parent_span_id columns added by its migration, plus status_code and
// status_message. Files written by that receiver stay readable: this driver
// is modernc.org/sqlite, a pure-Go SQLite, and attribute JSON is ordinary
// JSON (Python wrote it with sort_keys and spaces; both forms decode here).
// A missing status_code on a span is UNSET.
package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"

	"github.com/paulpham157/sdf/internal/dbfile"
	"github.com/paulpham157/sdf/internal/record"
)

const schema = `
CREATE TABLE IF NOT EXISTS records (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    received_at TEXT NOT NULL,
    signal TEXT NOT NULL,
    service_name TEXT,
    session_id TEXT,
    name TEXT,
    start_unix_nano INTEGER,
    end_unix_nano INTEGER,
    time_unix_nano INTEGER,
    value REAL,
    metric_unit TEXT,
    metric_temporality TEXT,
    metric_kind TEXT,
    attributes_json TEXT NOT NULL,
    resource_json TEXT NOT NULL,
    body TEXT,
    trace_id TEXT,
    span_id TEXT,
    parent_span_id TEXT,
    status_code TEXT,
    status_message TEXT,
    dedup_key TEXT,
    event_time INTEGER
);
CREATE INDEX IF NOT EXISTS idx_records_session ON records(session_id);
CREATE INDEX IF NOT EXISTS idx_records_signal_name ON records(signal, name);

CREATE TABLE IF NOT EXISTS decisions (
    id TEXT PRIMARY KEY,
    statement TEXT NOT NULL,
    status TEXT NOT NULL,
    recorded_at TEXT NOT NULL,
    source TEXT,
    decided_by TEXT,
    decided_by_source TEXT,
    alternatives TEXT,
    reason TEXT,
    category TEXT
);
CREATE TABLE IF NOT EXISTS decision_edges (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    relation TEXT NOT NULL,
    from_kind TEXT NOT NULL,
    from_ref TEXT NOT NULL,
    to_kind TEXT NOT NULL,
    to_ref TEXT NOT NULL,
    recorded_at TEXT NOT NULL,
    -- exists is 1 when auto-link confirmed the commit object in the
    -- event's checkout, 0 when git was asked and the check failed closed,
    -- 2 when this batch did not ask git (cap or budget), and NULL when
    -- the edge did not record a check. 0 and 2 are unverified. 2 is not
    -- a manual NULL. It is not authenticity.
    "exists" INTEGER,
    -- exists_source is "manual" when sdf decision link confirmed the
    -- commit in a checkout, "auto" when auto-link recorded the check,
    -- and NULL otherwise. Strict pre-push trusts exists=1 from "manual"
    -- on its own, and exists=1 from "auto" or NULL only together with a
    -- real session.
    exists_source TEXT
);

CREATE TABLE IF NOT EXISTS path_writes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    agent TEXT NOT NULL,
    session_id TEXT NOT NULL,
    repo TEXT NOT NULL,
    branch TEXT NOT NULL,
    path TEXT NOT NULL,
    written_unix_nano INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_path_writes_once
    ON path_writes(agent, session_id, repo, path, written_unix_nano);
`

// Store is one SQLite file. A mutex serializes use of the single connection,
// matching the Python store's lock around check_same_thread=False.
type Store struct {
	path   string
	mu     sync.Mutex
	db     *sql.DB
	insert *sql.Stmt
	// insertStmtHook, when set, runs before each insert statement while
	// the write lock and the transaction are held. A non-nil error fails
	// that statement and rolls the transaction back. Tests use it to force
	// a grouped exec onto the per-export fallback. It must not call back
	// into the store. Nil in production.
	insertStmtHook func() error
}

// KeepContent is a no-op. Selective storage is the only mode, so Insert
// always applies record.Redact. The method stays so existing callers compile.
func (s *Store) KeepContent(keep func(record.Record) bool) {
	_ = keep
}

// SetInsertStmtHook is test-only. It installs fn, called before each
// insert statement inside CommitPrepared. A non-nil error fails that
// statement. Pass nil to clear. Production leaves it nil: the field is
// how a test forces one statement error without a second connection.
// Do not call it while a commit is running, and do not call back into
// the store from fn: the write lock is held.
func (s *Store) SetInsertStmtHook(fn func() error) {
	s.mu.Lock()
	s.insertStmtHook = fn
	s.mu.Unlock()
}

// busyTimeoutMS is how long a connection waits for another connection's
// lock (a concurrent sdf summary, a second receiver) before SQLITE_BUSY. It
// matches the ledger's busy_timeout.
const busyTimeoutMS = 5000

// Open creates the file if needed and applies the schema and column migration.
//
// A new file is created 0600, and a missing parent directory 0700; an
// existing file that group or others can access is tightened to owner-only
// (see dbfile).
//
// busy_timeout is set in the DSN, so it applies to every connection the pool
// opens, before any statement runs. The file is then switched to WAL, as the
// ledger does: in WAL a reader never blocks the writer and the writer never
// blocks readers, so sdf summary can read while the receiver ingests. WAL
// is a property of the file and persists, so it is set once after opening
// (not as a DSN pragma, which can fail with SQLITE_BUSY while a connection
// opens, before the busy timeout applies). setWAL sets the timeout on its
// own connection again and retries a locked journal_mode change: several
// opens of a rollback-journal file can still get SQLITE_BUSY from that
// pragma without the timeout waiting it out. An open that finds the file
// already in WAL mode leaves it there.
//
// When the file is in WAL mode, the writer connection sets
// PRAGMA synchronous=NORMAL. The pool is one connection. When database/sql
// replaces it, the new connection sets NORMAL again if it is in WAL mode.
// The pragma is per connection and is not stored in the file, so a reader
// keeps SQLite's default FULL. Under WAL, NORMAL
// does not corrupt the database: an application crash is safe, and a power
// loss or operating-system crash can lose only the most recently committed
// transactions. The ledger stays at synchronous=FULL. An in-memory store and
// a file that is not in WAL mode keep the default FULL, because NORMAL
// outside WAL can leave a rollback-journal database inconsistent.
//
// An error names a file database by its absolute path.
func Open(path string) (*Store, error) {
	s, err := open(path)
	if err != nil {
		if private(path) {
			return nil, err
		}
		if strings.Contains(err.Error(), "unable to open database file") || errors.Is(err, fs.ErrPermission) {
			return nil, fmt.Errorf("database %s: %w; check that its directory exists and is writable", AbsPath(path), err)
		}
		return nil, fmt.Errorf("database %s: %w", AbsPath(path), err)
	}
	return s, nil
}

// AbsPath is path made absolute for messages; path itself when that fails.
func AbsPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

func open(path string) (*Store, error) {
	name, err := dsn(path, fmt.Sprintf("_pragma=busy_timeout(%d)", busyTimeoutMS))
	if err != nil {
		return nil, err
	}
	if !private(path) {
		// The file is created 0600 (and its directory 0700) before SQLite
		// opens it, so its -wal and -shm are 0600 too; see dbfile.
		if err := dbfile.Create(AbsPath(path)); err != nil {
			return nil, err
		}
	}
	db, err := openWriterDB(name)
	if err != nil {
		return nil, err
	}
	// One connection. synchronous=NORMAL and the prepared insert belong to
	// it. Idle is capped at one so that connection stays checked in. A
	// replacement is a new physical connection: the writer's connector sets
	// NORMAL again when that connection is in WAL mode, and database/sql
	// re-prepares the insert on it.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	s := &Store{path: path, db: db}
	if !private(path) {
		if err := setWAL(db); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	if err := setWriterSynchronous(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.markNewDatabase(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.prepareInsert(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// private reports whether path names an in-memory (":memory:") or temporary
// ("") database: one connection's own, so no other process shares it and WAL
// does not apply.
func private(path string) bool { return path == "" || path == ":memory:" }

// dsn is a file: URI for path with query. The path is made absolute so a
// relative --db keeps meaning the same file; ":memory:" and "" keep their
// SQLite meaning.
func dsn(path, query string) (string, error) {
	if private(path) {
		return "file:" + path + "?" + query, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p, RawQuery: query}).String(), nil
}

const (
	// sqliteReadonly is SQLITE_READONLY, the primary result code for a write
	// to a database this process cannot write.
	sqliteReadonly = 8
	// sqliteBusy is SQLITE_BUSY ("database is locked"). sqliteLocked is
	// SQLITE_LOCKED. sqliteBusyTimeout is SQLITE_BUSY_TIMEOUT: the same
	// primary code after the connection's busy handler has already waited.
	sqliteBusy        = 5
	sqliteLocked      = 6
	sqliteNoMem       = 7
	sqliteFull        = 13
	sqliteIOErr       = 10
	sqliteCorrupt     = 11
	sqliteBusyTimeout = sqliteBusy | (3 << 8)
)

func sqliteCode(err error) int {
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		return coded.Code()
	}
	return 0
}

// setWAL switches the file to WAL unless it already is. A file this process
// cannot write (a read-only file, directory, or mount) keeps its current
// journal mode: switching needs a write, and reading it (sdf summary) works
// in either mode, as it did before Open set WAL.
//
// The change is made on one pinned connection. busy_timeout is set on that
// connection before PRAGMA journal_mode=WAL. A reserved lock (BEGIN
// IMMEDIATE) makes that pragma return SQLITE_BUSY ("database is locked")
// without waiting the timeout out. A shared lock makes the same pragma
// wait. The wait uses busy_timeout, not the retry budget's cancel: cancelling
// the query replaces the SQLite error with a context deadline. Retries stop
// after walSwitchWait. If the lock is still held, the open fails with the
// SQLite busy or locked error. A switch that reports the previous mode is
// retried the same way. If another opener has already put the file in WAL
// mode, reading journal_mode again is success and this connection does not
// keep trying to change it.
func setWAL(db *sql.DB) error {
	conn, err := db.Conn(context.Background())
	if err != nil {
		return err
	}
	defer conn.Close()

	walSwitchMu.Lock()
	wait := walSwitchWait
	hook := walBusyHook
	walSwitchMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	delay := time.Millisecond
	var last error
	for {
		if err := setConnBusyTimeout(ctx, conn); err != nil {
			if !retryLock(ctx, err) {
				return finishLockWait(wait, ctx, err, last)
			}
			last = err
			delay, err = pauseLock(ctx, delay)
			if err != nil {
				return finishLockWait(wait, ctx, err, last)
			}
			continue
		}
		mode, err := journalMode(ctx, conn, `PRAGMA journal_mode`)
		if err != nil {
			if sqliteCode(err)&0xff == sqliteReadonly {
				return nil
			}
			if !retryLock(ctx, err) {
				return finishLockWait(wait, ctx, err, last)
			}
			last = err
			delay, err = pauseLock(ctx, delay)
			if err != nil {
				return finishLockWait(wait, ctx, err, last)
			}
			continue
		}
		if strings.EqualFold(mode, "wal") {
			return nil
		}
		mode, err = walJournalMode(ctx, conn)
		if err != nil {
			if sqliteCode(err)&0xff == sqliteReadonly {
				// The pragma shortened busy_timeout before SQLite refused the
				// write. Put the connection timeout back before this open uses it.
				return setConnBusyTimeout(context.Background(), conn)
			}
			if done, derr := walAlready(ctx, conn); derr == nil && done {
				return setConnBusyTimeout(context.Background(), conn)
			}
			if !retryLock(ctx, err) {
				return finishLockWait(wait, ctx, err, last)
			}
			// The attempt saw the lock. A test holding it drops it here,
			// before the retry wait, so the next attempt can switch the file.
			if hook != nil {
				hook()
			}
			last = err
			delay, err = pauseLock(ctx, delay)
			if err != nil {
				return finishLockWait(wait, ctx, err, last)
			}
			continue
		}
		if strings.EqualFold(mode, "wal") {
			// walJournalMode shortens busy_timeout to the time left in the
			// budget. The rest of Open uses the normal timeout.
			if err := setConnBusyTimeout(context.Background(), conn); err != nil {
				return err
			}
			return nil
		}
		// The pragma kept the previous mode and did not return an error.
		// Another opener may have finished the switch since.
		if done, derr := walAlready(ctx, conn); derr == nil && done {
			return setConnBusyTimeout(context.Background(), conn)
		} else if derr != nil && sqliteCode(derr)&0xff == sqliteReadonly {
			return setConnBusyTimeout(context.Background(), conn)
		}
		last = fmt.Errorf("store: could not switch the file to WAL (journal_mode is %q)", mode)
		if ctx.Err() != nil {
			return finishLockWait(wait, ctx, ctx.Err(), last)
		}
		delay, err = pauseLock(ctx, delay)
		if err != nil {
			return finishLockWait(wait, ctx, err, last)
		}
	}
}

// walSwitchMu guards walSwitchWait and walBusyHook. Both are process-wide.
// Tests that set them must not call t.Parallel.
var walSwitchMu sync.Mutex

// walSwitchWait is how long setWAL retries a locked journal_mode change.
// Tests shorten it. Production is busyTimeoutMS.
var walSwitchWait = time.Duration(busyTimeoutMS) * time.Millisecond

// walBusyHook, when set, runs after PRAGMA journal_mode=WAL returns a lock
// error that setWAL will retry. Tests release a reserved lock held across
// that attempt. Nil in production. The hook is process-wide; a test that
// sets it must not call t.Parallel.
var walBusyHook func()

func setConnBusyTimeout(ctx context.Context, conn *sql.Conn) error {
	_, err := conn.ExecContext(ctx, fmt.Sprintf(`PRAGMA busy_timeout = %d`, busyTimeoutMS))
	if err != nil && sqliteCode(err)&0xff == sqliteReadonly {
		return nil
	}
	return err
}

func journalMode(ctx context.Context, conn *sql.Conn, query string) (string, error) {
	var mode string
	err := conn.QueryRowContext(ctx, query).Scan(&mode)
	return mode, err
}

// walJournalMode switches to WAL. The query is not bound to ctx: a shared
// lock makes PRAGMA journal_mode=WAL wait, and cancelling that wait returns
// context.DeadlineExceeded with no SQLite code. busy_timeout is the time
// left on ctx, so SQLite itself returns SQLITE_BUSY when the lock outlasts
// the budget.
func walJournalMode(ctx context.Context, conn *sql.Conn) (string, error) {
	ms := 1
	if deadline, ok := ctx.Deadline(); ok {
		if remain := time.Until(deadline); remain > time.Millisecond {
			ms = int(remain / time.Millisecond)
		}
	}
	if _, err := conn.ExecContext(context.Background(), fmt.Sprintf(`PRAGMA busy_timeout = %d`, ms)); err != nil {
		return "", err
	}
	return journalMode(context.Background(), conn, `PRAGMA journal_mode = WAL`)
}

// walAlready reports whether the file is already in WAL mode. A read error
// is returned to the caller; it is not treated as "not wal".
func walAlready(ctx context.Context, conn *sql.Conn) (bool, error) {
	mode, err := journalMode(ctx, conn, `PRAGMA journal_mode`)
	if err != nil {
		return false, err
	}
	return strings.EqualFold(mode, "wal"), nil
}

// sqliteLock reports whether err is SQLITE_BUSY, SQLITE_LOCKED, or
// SQLITE_BUSY_TIMEOUT. A driver that does not expose a code still names
// the locked file.
func sqliteLock(err error) bool {
	if err == nil {
		return false
	}
	c := sqliteCode(err)
	if c == sqliteBusyTimeout || c&0xff == sqliteBusy || c&0xff == sqliteLocked {
		return true
	}
	return c == 0 && strings.Contains(err.Error(), "database is locked")
}

// SQLiteLock reports SQLITE_BUSY, SQLITE_LOCKED, or SQLITE_BUSY_TIMEOUT.
// A driver that does not expose a code still matches "database is locked".
func SQLiteLock(err error) bool { return sqliteLock(err) }

// GlobalWrite reports a failure that would hit every export the same way:
// the write lock, a full database, an I/O error, or a database that is
// read-only, corrupt, out of memory, or cannot be opened. Extended result
// codes match on the primary code (code & 0xff). A group commit returns
// that error to the whole batch. Replaying each export would wait it out
// again.
func GlobalWrite(err error) bool {
	if err == nil {
		return false
	}
	if sqliteLock(err) {
		return true
	}
	switch sqliteCode(err) & 0xff {
	case sqliteFull, sqliteIOErr, sqliteReadonly, sqliteCorrupt, sqliteNoMem, sqliteCantOpen:
		return true
	default:
		return false
	}
}

// retryLock reports whether err is a lock conflict worth trying again
// before ctx ends. SQLITE_BUSY_TIMEOUT is not: the busy handler already
// waited.
func retryLock(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil || sqliteCode(err) == sqliteBusyTimeout {
		return false
	}
	return sqliteLock(err)
}

// finishLockWait is the error setWAL returns when the retry budget is over.
// A lock that outlasts the budget is the SQLite busy or locked error from
// the WAL pragma, and errors.As still finds it. A context error from the
// budget is not wrapped: errors.Is would still see the deadline.
func finishLockWait(wait time.Duration, ctx context.Context, err, last error) error {
	timedOut := ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
	if !timedOut {
		return err
	}
	if sqliteLock(err) {
		last = err
	}
	if sqliteLock(last) {
		return fmt.Errorf("store: switching to WAL: timed out after %s: %w", wait, last)
	}
	// The budget ended before SQLite reported a code (the query was cancelled
	// instead of returning BUSY). Do not wrap the context error: errors.Is
	// would still see the deadline, and the text would not name the lock.
	return fmt.Errorf("store: switching to WAL: timed out after %s: database is locked", wait)
}

// pauseLock waits delay, or until ctx ends, and returns the next delay.
// The error means the wait ended because ctx is done.
func pauseLock(ctx context.Context, delay time.Duration) (time.Duration, error) {
	timer := time.NewTimer(delay)
	select {
	case <-ctx.Done():
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		return delay, ctx.Err()
	case <-timer.C:
	}
	next := delay * 2
	if next > 50*time.Millisecond {
		next = 50 * time.Millisecond
	}
	return next, nil
}

// synchronousNormal is the integer PRAGMA synchronous returns for NORMAL.
// FULL, the SQLite default, is 2.
const synchronousNormal = 1

// openWriterDB opens dsn on a driver whose connections belong to this
// writer. The package driver ("sqlite") is left alone, so a reader and the
// ledger do not run this hook.
//
// database/sql calls Connect again when it discards the single connection.
// The hook then sets synchronous=NORMAL only if that new connection is in
// WAL mode. A new file is not in WAL yet on the first connect; setWAL and
// setWriterSynchronous run after this returns, on that first connection.
func openWriterDB(dsn string) (*sql.DB, error) {
	drv := &sqlite.Driver{}
	drv.RegisterConnectionHook(func(conn sqlite.ExecQuerierContext, _ string) error {
		return writerSynchronousHook(conn)
	})
	return sql.OpenDB(&writerConnector{drv: drv, dsn: dsn}), nil
}

type writerConnector struct {
	drv *sqlite.Driver
	dsn string
}

func (c *writerConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := c.drv.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &writerConn{Conn: raw}, nil
}

// immediateBeginKey on a BeginTx context asks writerConn for BEGIN
// IMMEDIATE. The DSN is not _txlock=immediate: that would take a reserved
// lock for every transaction on this connection, including a snapshot read.
type immediateBeginKey struct{}

// writerConn forwards the writer connection and starts BEGIN IMMEDIATE
// when the context carries immediateBeginKey. Other transactions stay
// deferred, which is what database/sql's Begin uses.
type writerConn struct {
	driver.Conn
}

var (
	_ driver.ConnBeginTx        = (*writerConn)(nil)
	_ driver.ConnPrepareContext = (*writerConn)(nil)
	_ driver.ExecerContext      = (*writerConn)(nil)
	_ driver.QueryerContext     = (*writerConn)(nil)
	_ driver.SessionResetter    = (*writerConn)(nil)
	_ driver.Validator          = (*writerConn)(nil)
	_ driver.Pinger             = (*writerConn)(nil)
	_ driver.Tx                 = immediateTx{}
)

func (c *writerConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if ctx != nil && ctx.Value(immediateBeginKey{}) != nil {
		execer, ok := c.Conn.(driver.ExecerContext)
		if !ok {
			return nil, errors.New("store: writer connection cannot begin immediately")
		}
		if _, err := execer.ExecContext(ctx, "BEGIN IMMEDIATE", nil); err != nil {
			return nil, err
		}
		return immediateTx{execer: execer}, nil
	}
	begin, ok := c.Conn.(driver.ConnBeginTx)
	if !ok {
		return nil, errors.New("store: writer connection cannot begin a transaction")
	}
	return begin.BeginTx(ctx, opts)
}

func (c *writerConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if p, ok := c.Conn.(driver.ConnPrepareContext); ok {
		return p.PrepareContext(ctx, query)
	}
	return c.Conn.Prepare(query)
}

func (c *writerConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if e, ok := c.Conn.(driver.ExecerContext); ok {
		return e.ExecContext(ctx, query, args)
	}
	return nil, driver.ErrSkip
}

func (c *writerConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if q, ok := c.Conn.(driver.QueryerContext); ok {
		return q.QueryContext(ctx, query, args)
	}
	return nil, driver.ErrSkip
}

func (c *writerConn) ResetSession(ctx context.Context) error {
	if r, ok := c.Conn.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

func (c *writerConn) IsValid() bool {
	if v, ok := c.Conn.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}

func (c *writerConn) Ping(ctx context.Context) error {
	if p, ok := c.Conn.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

// immediateTx is the driver transaction for a BEGIN IMMEDIATE this
// package issued itself. Commit rolls back if the commit fails so the
// pooled connection is not left inside a transaction.
type immediateTx struct {
	execer driver.ExecerContext
}

func (t immediateTx) Commit() error {
	if _, err := t.execer.ExecContext(context.Background(), "COMMIT", nil); err != nil {
		_, _ = t.execer.ExecContext(context.Background(), "ROLLBACK", nil)
		return err
	}
	return nil
}

func (t immediateTx) Rollback() error {
	_, err := t.execer.ExecContext(context.Background(), "ROLLBACK", nil)
	return err
}

func (c *writerConnector) Driver() driver.Driver { return c.drv }

func writerSynchronousHook(conn sqlite.ExecQuerierContext) error {
	mode, err := pragmaText(conn, `PRAGMA journal_mode`)
	if err != nil {
		return err
	}
	if !strings.EqualFold(mode, "wal") {
		return nil
	}
	if _, err := conn.ExecContext(context.Background(), `PRAGMA synchronous = NORMAL`, nil); err != nil {
		return err
	}
	got, err := pragmaText(conn, `PRAGMA synchronous`)
	if err != nil {
		return err
	}
	if got != strconv.Itoa(synchronousNormal) {
		return fmt.Errorf("store: synchronous=%s after setting NORMAL under WAL, want %d", got, synchronousNormal)
	}
	return nil
}

func pragmaText(conn sqlite.ExecQuerierContext, query string) (string, error) {
	rows, err := conn.QueryContext(context.Background(), query, nil)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	dest := make([]driver.Value, len(rows.Columns()))
	if err := rows.Next(dest); err != nil {
		if errors.Is(err, io.EOF) {
			return "", fmt.Errorf("store: %s returned no row", query)
		}
		return "", err
	}
	return driverValueString(dest[0]), nil
}

func driverValueString(v driver.Value) string {
	switch t := v.(type) {
	case string:
		return t
	case []byte:
		return string(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case int:
		return strconv.Itoa(t)
	default:
		return fmt.Sprint(t)
	}
}

// setWriterSynchronous sets PRAGMA synchronous=NORMAL on db's connection
// when the file is in WAL mode. It does nothing otherwise. The first
// connection of a new file reaches WAL only after setWAL, which is after
// the connector hook has already run, so this covers that connection. A
// later connection is covered by the hook. The setting is not written to
// the file: a connection opened separately (sdf summary) still reads FULL,
// and the ledger's own connection is unchanged.
func setWriterSynchronous(db *sql.DB) error {
	var mode string
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		return err
	}
	if !strings.EqualFold(mode, "wal") {
		return nil
	}
	if _, err := db.Exec(`PRAGMA synchronous = NORMAL`); err != nil {
		return err
	}
	var level int
	if err := db.QueryRow(`PRAGMA synchronous`).Scan(&level); err != nil {
		return err
	}
	if level != synchronousNormal {
		return fmt.Errorf("store: synchronous=%d after setting NORMAL under WAL, want %d", level, synchronousNormal)
	}
	return nil
}

// Path is the SQLite file path.
func (s *Store) Path() string { return s.path }

// InMemory reports whether s is an in-memory (":memory:") or temporary ("")
// database, which no other connection can open by its path.
func (s *Store) InMemory() bool { return private(s.path) }

func (s *Store) migrate() error {
	if err := s.addMissingColumns("records", []string{"trace_id", "span_id", "parent_span_id", "status_code", "status_message"}); err != nil {
		return err
	}
	if err := s.migrateRecordIdentity(); err != nil {
		return err
	}
	if err := s.addMissingColumns("decisions", []string{"decided_by", "decided_by_source", "alternatives", "reason", "category"}); err != nil {
		return err
	}
	if err := s.migrateRetractions(); err != nil {
		return err
	}
	if err := s.migratePaths(); err != nil {
		return err
	}
	if err := s.migrateLabels(); err != nil {
		return err
	}
	if err := s.migrateSessionCursors(); err != nil {
		return err
	}
	if err := s.addMissingColumnsTyped("decision_edges", []string{"exists"}, "INTEGER"); err != nil {
		return err
	}
	if err := s.addMissingColumns("decision_edges", []string{"exists_source"}); err != nil {
		return err
	}
	return s.migrateRecordRevision()
}

// addMissingColumns adds any of cols that table does not already have, as
// TEXT. It is idempotent. A table that already has every column is only
// read, so opening a current file takes no write lock, and a read-only
// open never reaches here (OpenReadOnly does not migrate).
func (s *Store) addMissingColumns(table string, cols []string) error {
	return s.addMissingColumnsTyped(table, cols, "TEXT")
}

// addMissingColumnsTyped is addMissingColumns with an explicit SQLite
// column type. sqlType is TEXT or INTEGER; it is not taken from outside
// this package.
//
// When a column is still missing, the re-check and the ALTER run on one
// pinned connection inside BEGIN IMMEDIATE. The connection is pinned because
// the statements are separate Exec calls: database/sql would otherwise be
// free to run them on different pooled connections, and a BEGIN on one
// would not cover the ALTER on another. BEGIN IMMEDIATE takes the write
// lock before the columns are read again. Another writer blocks in its own
// BEGIN IMMEDIATE until the first commits, for up to the waiting
// connection's busy_timeout, and the re-read then sees those columns, so
// it does not ALTER them. SQLite has no ADD COLUMN IF NOT EXISTS. If ALTER
// still reports "duplicate column name", that statement is success when a
// fresh read on the pinned connection shows the column is present.
func (s *Store) addMissingColumnsTyped(table string, cols []string, sqlType string) error {
	switch sqlType {
	case "TEXT", "INTEGER":
	default:
		return fmt.Errorf("store: refusing column type %q", sqlType)
	}
	ctx := context.Background()
	missing, err := missingColumns(ctx, s.db, table, cols)
	if err != nil {
		return err
	}
	if len(missing) == 0 {
		return nil
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		}
	}()
	missing, err = missingColumns(ctx, conn, table, cols)
	if err != nil {
		return err
	}
	for _, col := range missing {
		if err := addColumn(ctx, conn, table, col, sqlType); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return err
	}
	committed = true
	return nil
}

// execQuerier is the connection that holds the migration transaction.
// *sql.Conn and *sql.DB both implement it, and it satisfies querier.
type execQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func missingColumns(ctx context.Context, q querier, table string, cols []string) ([]string, error) {
	present, err := readTableColumns(ctx, q, table)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, col := range cols {
		if !present[col] {
			missing = append(missing, col)
		}
	}
	return missing, nil
}

func readTableColumns(ctx context.Context, q querier, table string) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	present := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		present[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return present, nil
}

// addColumn adds col to table. SQLite has no ADD COLUMN IF NOT EXISTS.
// When the column was added between the check and this statement, the
// error names it and the column is already there; that is success.
func addColumn(ctx context.Context, conn execQuerier, table, col, sqlType string) error {
	_, err := conn.ExecContext(ctx, "ALTER TABLE "+quoteIdent(table)+" ADD COLUMN "+quoteIdent(col)+" "+sqlType)
	if err == nil || !duplicateColumn(err, col) {
		return err
	}
	present, rerr := readTableColumns(ctx, conn, table)
	if rerr != nil {
		return rerr
	}
	if !present[col] {
		return err
	}
	return nil
}

// duplicateColumn reports whether err is SQLite refusing to add col because
// that column is already on the table. The result code is the generic
// SQLITE_ERROR, so the message is the signal. The name must end at the
// message boundary: "decided_by" is a prefix of "decided_by_source".
func duplicateColumn(err error, col string) bool {
	if err == nil || col == "" {
		return false
	}
	needle := "duplicate column name: " + col
	msg := err.Error()
	i := strings.Index(msg, needle)
	if i < 0 {
		return false
	}
	rest := msg[i+len(needle):]
	return rest == "" || rest[0] == ' ' || rest[0] == '(' || rest[0] == '\n' || rest[0] == '\r'
}

// Close releases the database.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	if s.insert != nil {
		err = s.insert.Close()
	}
	if cerr := s.db.Close(); err == nil {
		err = cerr
	}
	return err
}

const insertRecordSQL = `
	INSERT INTO records (
		received_at, signal, service_name, session_id, name,
		start_unix_nano, end_unix_nano, time_unix_nano, value,
		metric_unit, metric_temporality, metric_kind,
		attributes_json, resource_json, body,
		trace_id, span_id, parent_span_id,
		status_code, status_message,
		dedup_key, event_time
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(dedup_key) WHERE dedup_key IS NOT NULL DO NOTHING
`

// prepareInsert compiles the insert once on the writer connection. A
// read-only file cannot prepare a write; Insert reports that when it runs.
func (s *Store) prepareInsert() error {
	// The upsert names the partial unique index. A file this process cannot
	// write does not have that index yet, and preparing the statement would
	// fail. Insert reports the read-only file when a write is attempted.
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_records_dedup_key'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	stmt, err := s.db.Prepare(insertRecordSQL)
	if err != nil {
		if sqliteCode(err)&0xff == sqliteReadonly {
			return nil
		}
		return err
	}
	s.insert = stmt
	return nil
}

// PreparedInsert is one export's rows after redaction and JSON encoding.
// It holds no lock and does no I/O. CommitPrepared writes it. link, when
// set, runs inside that transaction after the rows and before commit.
type PreparedInsert struct {
	rows  []insertRow
	link  func(*Tx) error
	actor string
}

// Rows is how many records this prepare will insert, in order. A row that
// ON CONFLICT later skips still counts here. The count Insert returns is
// the number of rows the commit actually stored.
func (p PreparedInsert) Rows() int { return len(p.rows) }

// WithLink returns a copy of p that runs link inside CommitPrepared's
// transaction, after this batch's rows are inserted and before commit.
// link must not call Store methods: the store mutex is held. It uses the
// Tx it is given, which can see this batch's rows, including a row ON
// CONFLICT did not store. A nil link leaves the callback unset.
func (p PreparedInsert) WithLink(link func(*Tx) error) PreparedInsert {
	p.link = link
	return p
}

// PrepareInsert redacts records and marshals their attribute JSON. It does
// not lock the store past the content-policy read and it does not write.
// An empty batch is a successful empty prepare. A value encoding/json
// cannot marshal, such as a NaN attribute, is returned here so one bad
// export cannot be queued beside exports that would commit.
func (s *Store) PrepareInsert(records []record.Record) (PreparedInsert, error) {
	if len(records) == 0 {
		return PreparedInsert{}, nil
	}
	records = record.Redact(records)
	rows, err := rowsForInsert(records)
	if err != nil {
		return PreparedInsert{}, err
	}
	return PreparedInsert{rows: rows}, nil
}

// CommitPrepared writes batches in order as one transaction. Every row
// shares one received_at. The lock is held only for that transaction.
// An empty list, or batches that contain no rows, writes nothing.
//
// Each batch's link, if set, runs after every batch's rows are inserted
// and before commit, on the same transaction. A link sees a row this
// commit inserted and a row ON CONFLICT skipped.
//
// A statement error, including a link error, rolls the transaction back
// and is reported by IsInsertExecError. Nothing from that call was stored,
// and there is no savepoint: the caller retries each batch on its own. A
// commit error is returned as-is. The transaction was not stored.
func (s *Store) CommitPrepared(batches []PreparedInsert) error {
	_, err := s.commitPrepared(batches)
	return err
}

func (s *Store) commitPrepared(batches []PreparedInsert) (int, error) {
	n := 0
	for _, b := range batches {
		n += len(b.rows)
	}
	if n == 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	received := time.Now().UTC().Format("2006-01-02T15:04:05.000000-07:00")
	return s.execPrepared(received, batches)
}

// Insert appends records. An empty batch is a no-op. Every row in the batch
// shares one received_at timestamp. It prepares and commits on the caller
// goroutine, which is what CLI writers and tests use. The server queues
// prepared batches and is the only group commit. The returned count is how
// many rows were newly stored. A replay that conflicts on dedup_key returns 0.
func (s *Store) Insert(records []record.Record) (int, error) {
	prepared, err := s.PrepareInsert(records)
	if err != nil {
		return 0, err
	}
	return s.commitPrepared([]PreparedInsert{prepared})
}

// insertExecError is a statement failure inside CommitPrepared. The
// transaction has been rolled back.
type insertExecError struct{ err error }

func (e *insertExecError) Error() string { return e.err.Error() }
func (e *insertExecError) Unwrap() error { return e.err }

// IsInsertExecError reports a statement failure from CommitPrepared, as
// opposed to a failure of Begin or Commit. The transaction was rolled back.
func IsInsertExecError(err error) bool {
	var target *insertExecError
	return errors.As(err, &target)
}

type insertRow struct {
	signal        string
	service       any
	session       any
	name          any
	start         any
	end           any
	when          any
	value         any
	unit          any
	temp          any
	kind          any
	attrs         string
	res           string
	body          any
	trace         any
	span          any
	parent        any
	statusCode    any
	statusMessage any
	dedup         any
	eventTime     any
}

func rowsForInsert(records []record.Record) ([]insertRow, error) {
	rows := make([]insertRow, len(records))
	for i, rec := range records {
		attrs, err := marshalSorted(rec.Attributes)
		if err != nil {
			return nil, err
		}
		res, err := marshalSorted(rec.Resource)
		if err != nil {
			return nil, err
		}
		rows[i] = insertRow{
			signal:        rec.Signal,
			service:       nullString(rec.ServiceName),
			session:       nullString(rec.SessionID),
			name:          nullString(rec.Name),
			start:         nullInt(rec.StartUnixNano),
			end:           nullInt(rec.EndUnixNano),
			when:          nullInt(rec.TimeUnixNano),
			value:         nullFloat(rec.Value),
			unit:          nullString(rec.MetricUnit),
			temp:          nullString(rec.MetricTemporality),
			kind:          nullString(rec.MetricKind),
			attrs:         string(attrs),
			res:           string(res),
			body:          nullString(rec.Body),
			trace:         nullString(rec.TraceID),
			span:          nullString(rec.SpanID),
			parent:        nullString(rec.ParentSpanID),
			statusCode:    statusCodeValue(rec),
			statusMessage: statusMessageValue(rec),
			dedup:         nullText(DedupKey(rec)),
			eventTime:     nullInt(rec.EventTime),
		}
	}
	return rows, nil
}

func (s *Store) execPrepared(received string, batches []PreparedInsert) (int, error) {
	ctx := context.WithValue(context.Background(), immediateBeginKey{}, struct{}{})
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	stmt, err := s.boundInsert(tx)
	if err != nil {
		_ = tx.Rollback()
		return 0, &insertExecError{err: err}
	}
	defer stmt.Close()
	var actorStmt *sql.Stmt
	inserted := 0
	for _, batch := range batches {
		if batch.actor != "" && actorStmt == nil {
			if actorStmt, err = tx.Prepare(insertActorSQL); err != nil {
				_ = tx.Rollback()
				return 0, &insertExecError{err: err}
			}
			defer actorStmt.Close()
		}
		for _, row := range batch.rows {
			if s.insertStmtHook != nil {
				if err := s.insertStmtHook(); err != nil {
					_ = tx.Rollback()
					return 0, &insertExecError{err: err}
				}
			}
			args := []any{
				received,
				row.signal,
				row.service,
				row.session,
				row.name,
				row.start,
				row.end,
				row.when,
				row.value,
				row.unit,
				row.temp,
				row.kind,
				row.attrs,
				row.res,
				row.body,
				row.trace,
				row.span,
				row.parent,
				row.statusCode,
				row.statusMessage,
				row.dedup,
				row.eventTime,
			}
			use := stmt
			if batch.actor != "" {
				use = actorStmt
				args = append(args, batch.actor)
			}
			res, err := use.Exec(args...)
			if err != nil {
				_ = tx.Rollback()
				return 0, &insertExecError{err: err}
			}
			n, err := res.RowsAffected()
			if err != nil {
				_ = tx.Rollback()
				return 0, &insertExecError{err: err}
			}
			if n > 0 {
				inserted += int(n)
			}
		}
	}
	// Links run after every batch's rows, so KnownCommit sees a commit
	// event this transaction inserted. A link error rolls the rows back
	// with it. The callback must not call Store methods.
	for _, batch := range batches {
		if batch.link == nil {
			continue
		}
		if err := batch.link(&Tx{q: tx}); err != nil {
			_ = tx.Rollback()
			return 0, &insertExecError{err: err}
		}
	}
	// Same transaction as the rows, so a reader never sees the new records
	// under the old generation. One bump covers every batch in the commit.
	// A commit that stored nothing, including a replay ON CONFLICT skipped,
	// leaves the generation where it was.
	if inserted > 0 {
		if err := bumpRecordGeneration(ctx, tx); err != nil {
			_ = tx.Rollback()
			return 0, &insertExecError{err: err}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return inserted, nil
}

// boundInsert is the insert compiled at Open, attached to tx. A store that
// could not prepare (a read-only file, or a file that does not yet have the
// dedup index) compiles it on tx, which fails the write there.
func (s *Store) boundInsert(tx *sql.Tx) (*sql.Stmt, error) {
	if s.insert != nil {
		return tx.Stmt(s.insert), nil
	}
	return tx.Prepare(insertRecordSQL)
}

// loadRecordsSQL is the column order scanRecords expects. id order is
// insertion order.
const loadRecordsSQL = `
SELECT id, signal, service_name, session_id, name,
       start_unix_nano, end_unix_nano, time_unix_nano, value,
       metric_unit, metric_temporality, metric_kind,
       attributes_json, resource_json, body,
       trace_id, span_id, parent_span_id,
       status_code, status_message,
       dedup_key, event_time
FROM records
ORDER BY id`

// Load returns every record in insertion order.
func (s *Store) Load() ([]record.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(loadRecordsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRecords(rows)
}

// scanRecords reads rows selected in Load's column order.
func scanRecords(rows *sql.Rows) ([]record.Record, error) {
	var out []record.Record
	for rows.Next() {
		var rec record.Record
		var service, session, name, unit, temp, kind, body, trace, span, parent sql.NullString
		var statusCode, statusMessage, dedup sql.NullString
		var start, end, when, eventTime sql.NullInt64
		var value sql.NullFloat64
		var attrs, res string
		if err := rows.Scan(
			&rec.ID, &rec.Signal, &service, &session, &name,
			&start, &end, &when, &value,
			&unit, &temp, &kind,
			&attrs, &res, &body,
			&trace, &span, &parent,
			&statusCode, &statusMessage,
			&dedup, &eventTime,
		); err != nil {
			return nil, err
		}
		rec.ServiceName = fromNullString(service)
		rec.SessionID = fromNullString(session)
		rec.Name = fromNullString(name)
		rec.StartUnixNano = fromNullInt(start)
		rec.EndUnixNano = fromNullInt(end)
		rec.TimeUnixNano = fromNullInt(when)
		rec.Value = fromNullFloat(value)
		rec.MetricUnit = fromNullString(unit)
		rec.MetricTemporality = fromNullString(temp)
		rec.MetricKind = fromNullString(kind)
		rec.Body = fromNullString(body)
		rec.TraceID = fromNullString(trace)
		rec.SpanID = fromNullString(span)
		rec.ParentSpanID = fromNullString(parent)
		rec.DedupKey = fromNullString(dedup)
		rec.EventTime = fromNullInt(eventTime)
		if rec.Signal == "traces" {
			rec.StatusCode = "UNSET"
			if statusCode.Valid && statusCode.String != "" {
				rec.StatusCode = statusCode.String
			}
			rec.StatusMessage = fromNullString(statusMessage)
		}
		parsedAttrs, err := unmarshalJSON(attrs)
		if err != nil {
			return nil, err
		}
		parsedRes, err := unmarshalJSON(res)
		if err != nil {
			return nil, err
		}
		rec.Attributes = parsedAttrs
		rec.Resource = parsedRes
		out = append(out, rec)
	}
	if out == nil {
		out = []record.Record{}
	}
	return out, rows.Err()
}

// Decision is one append-only decision record. Status is "hypothesis" or
// "decision". Source, DecidedBy, Alternatives, Reason, and Category are
// empty when the record named none. DecidedBy is a GitHub login, or the
// legacy words "user" or "agent", when set. DecidedBySource is flag, gh,
// git, or os when the writer recorded one; empty is SQL NULL. Category
// is one of the five tokens when set; empty is SQL NULL and is not rewritten.
type Decision struct {
	ID              string
	Statement       string
	Status          string
	RecordedAt      string
	Source          string
	DecidedBy       string
	DecidedBySource string
	Alternatives    string
	Reason          string
	Category        string
	// ActorID and DedupKey are written by sdf-server only. Loads leave
	// them empty.
	ActorID  string
	DedupKey string
}

// DecisionEdge is one directed edge. Kind is "decision", "session", or
// "commit". Relation is one of constrains, implements, supersedes,
// validates, contradicts, blocks, conflicts_with, refines.
//
// decisionEdgeExistsUnchecked is the stored exists value when auto-link
// did not ask git because the batch was past its cap or its git budget.
// 0 is a git miss. 1 is confirmed. NULL is not a check. Readers that only
// know the bool report 2 as unverified (false). A later confirmation
// promotes 0 or 2 to 1. NULL stays NULL.
const decisionEdgeExistsUnchecked int64 = 2

// Exists is the auto-link commit-object check. Nil is SQL NULL: the edge
// did not record one (a manual link, or a row written before the column).
// False means the check failed closed, or git was not asked.
// ExistsUnchecked distinguishes those: true only for the not-asked value.
// True means git reported that the commit id is a commit object in the
// checkout the event named. True does not mean the commit is authentic.
type DecisionEdge struct {
	Relation        string
	FromKind        string
	FromRef         string
	ToKind          string
	ToRef           string
	RecordedAt      string
	Exists          *bool
	ExistsUnchecked bool
	// ExistsSource is "manual", "auto", or empty (SQL NULL).
	ExistsSource string
	// ActorID and DedupKey are written by sdf-server only. Loads leave
	// them empty.
	ActorID  string
	DedupKey string
}

// InsertDecision appends one decision. The caller has already checked the
// fields. A repeated id is rejected by the primary key.
func (s *Store) InsertDecision(d Decision) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO decisions (id, statement, status, recorded_at, source, decided_by, decided_by_source, alternatives, reason, category)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, d.ID, d.Statement, d.Status, d.RecordedAt, nullText(d.Source), nullText(d.DecidedBy), nullText(d.DecidedBySource), nullText(d.Alternatives), nullText(d.Reason), nullText(d.Category))
	return err
}

// LoadDecisions returns every decision in insertion order.
func (s *Store) LoadDecisions() ([]Decision, error) {
	return s.LoadDecisionsContext(context.Background())
}

// LoadDecisionsContext is LoadDecisions bound to ctx.
func (s *Store) LoadDecisionsContext(ctx context.Context) ([]Decision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return loadDecisions(ctx, s.db)
}

func loadDecisions(ctx context.Context, q querier) ([]Decision, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT id, statement, status, recorded_at, source, decided_by, decided_by_source, alternatives, reason, category
		FROM decisions
		ORDER BY rowid
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Decision
	for rows.Next() {
		var d Decision
		var source, decidedBy, decidedBySource, alternatives, reason, category sql.NullString
		if err := rows.Scan(&d.ID, &d.Statement, &d.Status, &d.RecordedAt, &source, &decidedBy, &decidedBySource, &alternatives, &reason, &category); err != nil {
			return nil, err
		}
		if source.Valid {
			d.Source = source.String
		}
		if decidedBy.Valid {
			d.DecidedBy = decidedBy.String
		}
		if decidedBySource.Valid {
			d.DecidedBySource = decidedBySource.String
		}
		if alternatives.Valid {
			d.Alternatives = alternatives.String
		}
		if reason.Valid {
			d.Reason = reason.String
		}
		if category.Valid {
			d.Category = category.String
		}
		out = append(out, d)
	}
	if out == nil {
		out = []Decision{}
	}
	return out, rows.Err()
}

// DecisionGraph is what AppendDecisionEdge's check sees: every stored
// decision id, edge, and retraction, all read in the edge's transaction.
type DecisionGraph struct {
	DecisionIDs map[string]bool
	Edges       []DecisionEdge
	Retractions []DecisionRetraction
}

// AppendDecisionEdge appends e only if check, given every decision id, edge,
// and retraction already stored, returns nil; otherwise it writes nothing
// and returns check's error.
// The read, the check, and the insert run in one BEGIN IMMEDIATE
// transaction. IMMEDIATE takes SQLite's write lock before reading, so
// another Store or process appending at the same time waits (busy_timeout)
// and then reads a set that already holds this edge: two writers cannot both
// pass a check that only one of them should. The caller has already checked
// that both endpoints name something the store knows. Nothing is updated or
// deleted.
func (s *Store) AppendDecisionEdge(e DecisionEdge, check func(DecisionGraph) error) (err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(ctx, `ROLLBACK`)
		}
	}()
	if err := appendDecisionEdge(ctx, conn, e, check); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return err
	}
	committed = true
	return nil
}

// appendDecisionEdge checks e and inserts it when the check passes. The
// insert is conflict-safe: a row with the same relation and endpoints is
// not written again, even when check returns nil. The caller owns the
// transaction.
func appendDecisionEdge(ctx context.Context, q dbExec, e DecisionEdge, check func(DecisionGraph) error) error {
	ids, err := loadDecisionIDs(ctx, q)
	if err != nil {
		return err
	}
	existing, err := loadDecisionEdges(ctx, q)
	if err != nil {
		return err
	}
	retracted, err := loadDecisionRetractions(ctx, q)
	if err != nil {
		return err
	}
	if err := check(DecisionGraph{DecisionIDs: ids, Edges: existing, Retractions: retracted}); err != nil {
		return err
	}
	res, err := q.ExecContext(ctx, `
		INSERT INTO decision_edges (relation, from_kind, from_ref, to_kind, to_ref, recorded_at, "exists", exists_source)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?
		WHERE NOT EXISTS (
			SELECT 1 FROM decision_edges
			WHERE relation = ? AND from_kind = ? AND from_ref = ? AND to_kind = ? AND to_ref = ?
		)
	`, e.Relation, e.FromKind, e.FromRef, e.ToKind, e.ToRef, e.RecordedAt, existsArg(e.Exists, e.ExistsUnchecked), nullText(e.ExistsSource),
		e.Relation, e.FromKind, e.FromRef, e.ToKind, e.ToRef)
	if err != nil || (e.ActorID == "" && e.DedupKey == "") {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	return stampActor(ctx, q, "decision_edges", e.ActorID, e.DedupKey, "id = ?", id)
}

// loadDecisionIDs reads every stored decision id through q.
func loadDecisionIDs(ctx context.Context, q querier) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM decisions`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

// LoadDecisionEdges returns every edge in insertion order.
func (s *Store) LoadDecisionEdges() ([]DecisionEdge, error) {
	return s.LoadDecisionEdgesContext(context.Background())
}

// LoadDecisionEdgesContext is LoadDecisionEdges bound to ctx.
func (s *Store) LoadDecisionEdgesContext(ctx context.Context) ([]DecisionEdge, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return loadDecisionEdges(ctx, s.db)
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func loadDecisionEdges(ctx context.Context, q querier) ([]DecisionEdge, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT relation, from_kind, from_ref, to_kind, to_ref, recorded_at, "exists", exists_source
		FROM decision_edges
		ORDER BY id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DecisionEdge
	for rows.Next() {
		var e DecisionEdge
		var exists sql.NullInt64
		var source sql.NullString
		if err := rows.Scan(&e.Relation, &e.FromKind, &e.FromRef, &e.ToKind, &e.ToRef, &e.RecordedAt, &exists, &source); err != nil {
			return nil, err
		}
		if source.Valid {
			e.ExistsSource = source.String
		}
		if exists.Valid {
			switch exists.Int64 {
			case 1:
				on := true
				e.Exists = &on
			case decisionEdgeExistsUnchecked:
				on := false
				e.Exists = &on
				e.ExistsUnchecked = true
			default:
				// 0, and any other stored integer, is a failed-closed
				// check. Only 1 is confirmed.
				on := false
				e.Exists = &on
			}
		}
		out = append(out, e)
	}
	if out == nil {
		out = []DecisionEdge{}
	}
	return out, rows.Err()
}

// PromoteDecisionEdgeExists sets exists to 1 on the matching edge when
// the stored value is 0 (git was asked and failed closed) or 2 (git was
// not asked). A stored 1 stays 1. NULL stays NULL. It reports whether a
// row changed. Auto-link calls it when a later event confirms a commit
// that an earlier event stored as unverified.
func (s *Store) PromoteDecisionEdgeExists(relation, fromKind, fromRef, toKind, toRef string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return promoteDecisionEdgeExists(context.Background(), s.db, relation, fromKind, fromRef, toKind, toRef)
}

func promoteDecisionEdgeExists(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, relation, fromKind, fromRef, toKind, toRef string) (bool, error) {
	res, err := q.ExecContext(ctx, `
		UPDATE decision_edges
		SET "exists" = 1
		WHERE relation = ? AND from_kind = ? AND from_ref = ? AND to_kind = ? AND to_ref = ?
		  AND "exists" IN (0, 2)
	`, relation, fromKind, fromRef, toKind, toRef)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// RecordDecisionEdgeCheckedMiss sets exists to 0 when the stored value is
// 2, the not-asked sentinel. A later event asked git and the object was
// not a commit in that checkout. 0, 1, and NULL are left alone, so a git
// miss stays a git miss, a confirmation stays confirmed, and a manual link
// stays NULL.
func (s *Store) RecordDecisionEdgeCheckedMiss(relation, fromKind, fromRef, toKind, toRef string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return recordDecisionEdgeCheckedMiss(context.Background(), s.db, relation, fromKind, fromRef, toKind, toRef)
}

func recordDecisionEdgeCheckedMiss(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, relation, fromKind, fromRef, toKind, toRef string) (bool, error) {
	res, err := q.ExecContext(ctx, `
		UPDATE decision_edges
		SET "exists" = 0
		WHERE relation = ? AND from_kind = ? AND from_ref = ? AND to_kind = ? AND to_ref = ?
		  AND "exists" = 2
	`, relation, fromKind, fromRef, toKind, toRef)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// MarkDecisionEdgeVerified sets exists to 1 and exists_source to manual
// on the matching edge. sdf decision link calls it when git confirmed the
// commit and an implements edge is already stored, including one auto-link
// wrote from a trailer. It reports whether a row was updated.
func (s *Store) MarkDecisionEdgeVerified(relation, fromKind, fromRef, toKind, toRef string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`
		UPDATE decision_edges
		SET "exists" = 1, exists_source = 'manual'
		WHERE relation = ? AND from_kind = ? AND from_ref = ? AND to_kind = ? AND to_ref = ?
	`, relation, fromKind, fromRef, toKind, toRef)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// existsArg is the SQL value of a recorded exists flag. Nil is NULL.
// unchecked stores 2, which readers report as unverified and which is not
// NULL.
func existsArg(v *bool, unchecked bool) any {
	if unchecked {
		return decisionEdgeExistsUnchecked
	}
	if v == nil {
		return nil
	}
	if *v {
		return 1
	}
	return 0
}

// KnownSession reports whether any telemetry row carries this session id.
func (s *Store) KnownSession(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return knownSession(context.Background(), s.db, id)
}

func knownSession(ctx context.Context, q rowQuerier, id string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM records WHERE session_id = ?`, id).Scan(&n)
	return n > 0, err
}

// KnownCommit reports whether telemetry already names this full commit SHA.
// A SHA is known from an sdf.git.commit hook event, or from a
// claude_code.tool_result log: sdf.git_commit_id (copied out of
// tool_parameters at ingest, because tool_parameters itself is content and
// is not stored), vcs.ref.head.revision, git_commit_id, or a
// git_commit_id nested inside tool_parameters (rows stored before that
// copy). tool_parameters is read both
// as an object and as a JSON string, matching how the outcome linker reads
// it. The comparison ignores case, so a SHA stored in its original case
// still matches the lowercase ref the decision endpoint passes in. This
// reads the telemetry; it does not copy it or rewrite a stored attribute.
func (s *Store) KnownCommit(sha string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return knownCommit(context.Background(), s.db, sha)
}

func knownCommit(ctx context.Context, q rowQuerier, sha string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM records
		WHERE signal = 'logs' AND (
			(name = 'sdf.git.commit' AND json_extract(attributes_json, '$."vcs.ref.head.revision"') = ? COLLATE NOCASE)
			OR (name = 'claude_code.tool_result' AND (
				json_extract(attributes_json, '$."sdf.git_commit_id"') = ? COLLATE NOCASE
				OR json_extract(attributes_json, '$."vcs.ref.head.revision"') = ? COLLATE NOCASE
				OR json_extract(attributes_json, '$.git_commit_id') = ? COLLATE NOCASE
				OR json_extract(attributes_json, '$.tool_parameters.git_commit_id') = ? COLLATE NOCASE
				OR json_extract(json_extract(attributes_json, '$.tool_parameters'), '$.git_commit_id') = ? COLLATE NOCASE
			))
		)
	`, sha, sha, sha, sha, sha, sha).Scan(&n)
	return n > 0, err
}

func nullText(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func marshalSorted(v map[string]any) ([]byte, error) {
	if v == nil {
		v = map[string]any{}
	}
	return json.Marshal(v)
}

func unmarshalJSON(s string) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var raw map[string]any
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	out := map[string]any{}
	for k, v := range raw {
		out[k] = normalizeJSON(v)
	}
	return out, nil
}

func normalizeJSON(v any) any {
	switch t := v.(type) {
	case json.Number:
		text := t.String()
		if strings.ContainsAny(text, ".eE") {
			f, err := t.Float64()
			if err != nil {
				return text
			}
			return f
		}
		i, err := t.Int64()
		if err != nil {
			f, ferr := t.Float64()
			if ferr != nil {
				return text
			}
			return f
		}
		return i
	case map[string]any:
		out := map[string]any{}
		for k, item := range t {
			out[k] = normalizeJSON(item)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = normalizeJSON(item)
		}
		return out
	default:
		return v
	}
}

func statusCodeValue(rec record.Record) any {
	if rec.Signal != "traces" {
		return nil
	}
	switch rec.StatusCode {
	case "OK", "ERROR", "UNSET":
		return rec.StatusCode
	default:
		return "UNSET"
	}
}

func statusMessageValue(rec record.Record) any {
	if rec.Signal != "traces" {
		return nil
	}
	return nullString(rec.StatusMessage)
}

func nullString(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}

func nullInt(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func nullFloat(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

func fromNullString(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	return record.Str(v.String)
}

func fromNullInt(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	return record.Int64(v.Int64)
}

func fromNullFloat(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	return record.Float(v.Float64)
}
