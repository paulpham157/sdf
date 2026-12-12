package server

import (
	"fmt"
	"io"
	"sync"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

const (
	// defaultCommitQueueCap is how many prepared exports may wait for the
	// single writer. Past that, Submit refuses and the caller does not
	// block, so a stalled commit cannot pile up unbounded payloads.
	defaultCommitQueueCap = 256
	// maxCommitBatchRows is the most rows one transaction pulls off the
	// queue after the first export. The first export is always included,
	// even when it is larger, so a big export still commits. Further
	// exports wait for the next transaction.
	//
	// 128 rows is 16 exports of the harness's 8-record payload. A cap of
	// a few thousand rows held the write lock long enough that a mixed
	// "sdf decision add" waited longer than one export per transaction.
	// 128 kept that command at or under the one-export latency on the
	// same host and still grouped exports that were already queued.
	maxCommitBatchRows = 128
)

// commitItem is one prepared export waiting for the writer. done is
// buffered so the writer can publish the result and keep committing
// without waiting for the caller to receive it. The caller blocks on
// done and does not select on its request context: a commit that has
// been queued is finished, not abandoned.
type commitItem struct {
	prep   store.PreparedInsert
	rows   int
	done   chan error
	follow []record.Record
	log    io.Writer
}

// committer is the single writer goroutine for OTLP inserts. It is owned
// by Server. CLI writers call Store.Insert and do not use it.
//
// The gather loop blocks for the first item, then takes whatever is
// already queued, up to maxCommitBatchRows. There is no idle timer. Under
// synchronous=NORMAL a fixed 1–5 ms wait adds latency to a paced export
// that arrived while the writer was idle.
type committer struct {
	store *store.Store
	queue chan commitItem

	mu     sync.Mutex
	closed bool
	exited chan struct{}

	// afterFirst runs after the first item of a batch is received and
	// before the non-blocking drain. beforeTx runs after the drain and
	// before CommitPrepared. Neither holds the store lock or a SQLite
	// transaction. Both are nil in production. Tests use afterFirst to
	// let more exports queue into one batch, and beforeTx to stall the
	// writer.
	afterFirst func()
	beforeTx   func()

	// waiting is the batch the writer has taken off the queue and not
	// yet answered. The writer goroutine is the only one that touches
	// it. A panic fails those callers instead of leaving them blocked
	// on done.
	waiting []commitItem
}

func newCommitter(st *store.Store, afterFirst, beforeTx func()) *committer {
	c := &committer{
		store:      st,
		queue:      make(chan commitItem, defaultCommitQueueCap),
		exited:     make(chan struct{}),
		afterFirst: afterFirst,
		beforeTx:   beforeTx,
	}
	go c.loop()
	return c
}

// Submit queues p and waits for its commit. A full queue or a committer
// that has been closed returns immediately. The error is errQueueFull or
// errStopping.
func (c *committer) Submit(p store.PreparedInsert) error {
	return c.submitItem(commitItem{prep: p, rows: p.Rows(), done: make(chan error, 1)})
}

// SubmitLinked queues p and, before the write transaction, plans auto-link
// git checks for records. The transaction applies that plan with SQL only.
func (c *committer) SubmitLinked(p store.PreparedInsert, records []record.Record, log io.Writer) error {
	return c.submitItem(commitItem{prep: p, rows: p.Rows(), done: make(chan error, 1), follow: records, log: log})
}

func (c *committer) submitItem(item commitItem) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errStopping
	}
	select {
	case c.queue <- item:
		c.mu.Unlock()
	default:
		c.mu.Unlock()
		return errQueueFull
	}
	return <-item.done
}

// Close rejects new submits, commits anything still queued, and waits
// until the writer goroutine has left the database connection.
//
// Shutdown calls it after HTTP handlers and gRPC have been asked to
// finish, and it returns before the caller closes the database.
//
// The wait is one transaction at a time. A lock, a full database, or an
// I/O error is returned to every caller in the batch after that one
// attempt. SQLite's busy_timeout is 5s, and those errors are not tried
// again per export. A statement error that is one bad row is replayed
// once per export; those replays fail on the statement and do not each
// wait out another lock timeout. Close does not abandon the wait:
// closing the database first would drop a commit a caller is still
// blocked on.
func (c *committer) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.queue)
	}
	c.mu.Unlock()
	<-c.exited
}

func (c *committer) loop() {
	defer close(c.exited)
	defer c.recoverWaiting()
	for {
		first, ok := <-c.queue
		if !ok {
			return
		}
		closed := c.gather(first)
		c.commit(c.waiting)
		if closed {
			return
		}
	}
}

// recoverWaiting runs when the writer panics. Callers already queued, and
// any export this batch has taken off the queue, receive the panic as an
// error. New submits are refused. Without this, a panic skips the send on
// done and those callers block until process exit.
func (c *committer) recoverWaiting() {
	rec := recover()
	if rec == nil {
		return
	}
	err := fmt.Errorf("commit writer panic: %v", rec)
	waiting := c.waiting
	c.waiting = nil
	c.mu.Lock()
	if !c.closed {
		c.closed = true
	}
	queued := drainReady(c.queue)
	c.mu.Unlock()
	for _, it := range waiting {
		offerErr(it, err)
	}
	for _, it := range queued {
		offerErr(it, err)
	}
}

// drainReady takes every item already buffered on q. The caller holds the
// committer lock, so a submit cannot enqueue between the receives.
func drainReady(q <-chan commitItem) []commitItem {
	var items []commitItem
	for {
		select {
		case it, ok := <-q:
			if !ok {
				return items
			}
			items = append(items, it)
		default:
			return items
		}
	}
}

func offerErr(it commitItem, err error) {
	select {
	case it.done <- err:
	default:
	}
}

// gather does not hold the store lock and does not open a transaction.
// Taken items stay on c.waiting until commit answers them.
func (c *committer) gather(first commitItem) (closed bool) {
	c.waiting = []commitItem{first}
	if c.afterFirst != nil {
		c.afterFirst()
	}
	rows := first.rows
	// The cap is soft. rows is what the batch already holds, and the
	// next export is appended before the cap is checked again, so one
	// export may carry the batch past maxCommitBatchRows. Every row in
	// the commit then shares one received_at, the time CommitPrepared
	// starts that transaction.
	for rows < maxCommitBatchRows {
		select {
		case item, ok := <-c.queue:
			if !ok {
				return true
			}
			c.waiting = append(c.waiting, item)
			rows += item.rows
		default:
			return false
		}
	}
	return false
}

func (c *committer) commit(items []commitItem) {
	if len(items) == 0 {
		return
	}
	if c.beforeTx != nil {
		c.beforeTx()
	}
	batches := make([]store.PreparedInsert, len(items))
	follows := make([][]record.Record, len(items))
	var log io.Writer
	planGit := false
	for i, it := range items {
		batches[i] = it.prep
		follows[i] = it.follow
		if len(it.follow) > 0 {
			planGit = true
		}
		if it.log != nil {
			log = it.log
		}
	}
	if planGit {
		plan, err := decision.PlanAutoLink(c.store, follows, log)
		if err != nil {
			for _, it := range items {
				it.done <- err
			}
			c.waiting = nil
			return
		}
		for i := range batches {
			if len(follows[i]) == 0 {
				continue
			}
			i := i
			batches[i] = batches[i].WithLink(func(tx *store.Tx) error {
				return plan.Apply(tx, i)
			})
		}
	}
	err := c.store.CommitPrepared(batches)
	// A statement error rolls the whole batch back. Replay each export
	// alone, in the same order, so one bad row does not drop the others
	// and does not reorder them. The replay uses the plan already built,
	// so it does not call git. A lock, a full database, an I/O error,
	// or a database that is read-only, corrupt, out of memory, or cannot
	// be opened is the same for every export, so it is not replayed. A
	// begin or commit error is returned to every caller. There is no
	// savepoint.
	if err != nil && len(items) > 1 && store.IsInsertExecError(err) && !store.GlobalWrite(err) {
		for i, it := range items {
			it.done <- c.store.CommitPrepared([]store.PreparedInsert{batches[i]})
		}
		c.waiting = nil
		return
	}
	for _, it := range items {
		it.done <- err
	}
	c.waiting = nil
}

// submit commits p. With no writer (a direct ingest call, before Start)
// it commits on this goroutine, which is one transaction and not a group.
// An empty prepare writes nothing and does not take a queue slot.
func (s *Server) submit(p store.PreparedInsert) error {
	if p.Rows() == 0 {
		return nil
	}
	if s.writer == nil {
		return s.Store.CommitPrepared([]store.PreparedInsert{p})
	}
	return s.writer.Submit(p)
}

// submitLinked commits p and auto-links records. Git runs before the
// write transaction. With no writer it plans and commits on this goroutine.
func (s *Server) submitLinked(p store.PreparedInsert, records []record.Record, log io.Writer) error {
	if p.Rows() == 0 {
		return nil
	}
	if s.writer == nil {
		plan, err := decision.PlanAutoLink(s.Store, [][]record.Record{records}, log)
		if err != nil {
			return err
		}
		p = p.WithLink(func(tx *store.Tx) error {
			return plan.Apply(tx, 0)
		})
		return s.Store.CommitPrepared([]store.PreparedInsert{p})
	}
	return s.writer.SubmitLinked(p, records, log)
}
