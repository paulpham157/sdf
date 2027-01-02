package otlpgrpc

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/tap"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/paulpham157/sdf/internal/netlimit"
	"github.com/paulpham157/sdf/internal/server"
)

const (
	// maxConcurrentStreams bounds HTTP/2 streams on one gRPC connection.
	// OTLP exports are unary; a local agent uses a few at a time. The
	// in-flight byte budget is the memory cap. This stops one connection
	// from opening an unbounded number of streams.
	maxConcurrentStreams uint32 = 32
	// maxConnectionAge closes a gRPC connection even if it stays busy, so
	// a client cannot hold one forever. Clients reconnect.
	maxConnectionAge = 30 * time.Minute
	// maxConnectionAgeGrace is how long an aged-out connection may finish
	// the RPC it is already handling.
	maxConnectionAgeGrace = 10 * time.Second
	// keepaliveTime is how long a gRPC connection may be silent before
	// the server pings. Idle connections are closed sooner, by the idle
	// timeout.
	keepaliveTime = 2 * time.Minute
	// keepaliveTimeout is how long the server waits for that ping to be
	// answered.
	keepaliveTimeout = 20 * time.Second
	// minPingInterval rejects a client that pings more often than this.
	// It is below the gRPC default of 5 minutes so an exporter that pings
	// to notice a dead socket is not disconnected, and it still stops a
	// ping flood. Pings with no active RPC are allowed.
	minPingInterval = 10 * time.Second
	// maxHeaderListSize matches the HTTP receiver's header cap.
	maxHeaderListSize uint32 = 1 << 20
)

// admitRPC runs before gRPC reads the message body. It rejects a bad
// token, a token cap, or an in-flight byte cap without buffering the
// payload. Auth runs before any per-stream state is kept. An admitted
// RPC reserves the per-request maximum from the gRPC share of the budget
// and keeps it until the message has fully arrived. The read timer
// cancels the RPC with DEADLINE_EXCEEDED after --read-timeout, which
// also releases a header-only stream. The handler stops that timer
// before the SQLite commit.
//
// The handler releases the reservation, the per-token slot, and the
// per-stream tracking before it returns. gRPC writes the status after
// that return, so a client that has observed the result can start
// another call without seeing this one as still in flight. Once
// `ingest` has started, a client cancel does not release early: the
// decoded request is still in memory until the handler returns. A call
// that never reaches the handler (client cancel, a length prefix over
// the receive cap, connection close) releases when its stream context
// ends. That callback runs in another goroutine. gRPC cancels the
// stream context before it flushes the status, so the next admission
// reaps finished calls that have not entered the handler, and does not
// lose the race to that goroutine.
// Oversized messages are still RESOURCE_EXHAUSTED from the transport
// and carry no RetryInfo, so a client must not retry them. A cap
// rejection carries RetryInfo, so it is retryable.
func (g *Side) admitRPC(ctx context.Context, _ *tap.Info) (context.Context, error) {
	if err := g.checkGRPCAuth(ctx); err != nil {
		return nil, err
	}
	// A finished call may still be in the map: its context was cancelled
	// on the handler goroutine, and the release callback has not run.
	g.reapFinishedReads()
	var releaseToken func()
	if g.srv.Token != "" || g.srv.Team != nil {
		rel, ok := g.srv.Tokens().Acquire()
		if !ok {
			return nil, retryExhausted(server.MsgTooManyToken)
		}
		releaseToken = rel
	}
	hold, ok := g.srv.Budget().ReserveGrpc(int64(g.srv.ResolvedLimits().MaxBodyBytes))
	if !ok {
		if releaseToken != nil {
			releaseToken()
		}
		return nil, retryExhausted(server.MsgInFlight)
	}
	wait := g.srv.ResolvedLimits().ReadTimeout
	if wait <= 0 {
		wait = netlimit.DefaultReadTimeout
	}
	// The reservation stays until the message arrives or this timer
	// cancels the read. Stopping the timer leaves the context alive, so
	// the commit is not under the deadline.
	live := newReadCtx(ctx, wait)
	rh := &rpcHold{
		hold:         hold,
		stop:         live.stop,
		releaseToken: releaseToken,
		untrack:      func() { g.untrackRead(live) },
	}
	live.rh = rh
	stopAfter := context.AfterFunc(live, func() {
		if rh.entered.Load() {
			return
		}
		rh.release()
	})
	rh.stopAfter.Store(&stopAfter)
	g.trackRead(live)
	// AfterFunc may have already run release when the stream context was
	// done. That release untracked before this insert, so drop the entry
	// again or the call stays in the map with nothing left to release it.
	if rh.released.Load() {
		g.untrackRead(live)
	}
	return context.WithValue(live, rpcHoldKey{}, rh), nil
}

// rpcHold is one admitted gRPC call's reservation, token slot, and
// per-stream tracking. release is safe to call more than once and from
// the handler, the context callback, and a later admission.
type rpcHold struct {
	hold         *netlimit.Hold
	stop         func()
	stopAfter    atomic.Pointer[func() bool]
	releaseToken func()
	untrack      func()
	entered      atomic.Bool
	released     atomic.Bool
	releaseOnce  sync.Once
	commitOnce   sync.Once
	commitDone   func()
}

// release returns the byte reservation and the token slot and drops the
// per-stream tracking. The read timer is stopped so a late fire does not
// cancel a call that already finished. stopAfter detaches the context
// callback so a handler release does not leave it registered.
func (rh *rpcHold) release() {
	if rh == nil {
		return
	}
	rh.releaseOnce.Do(func() {
		rh.released.Store(true)
		if f := rh.stopAfter.Load(); f != nil {
			(*f)()
		}
		if rh.stop != nil {
			rh.stop()
		}
		if rh.untrack != nil {
			rh.untrack()
		}
		if rh.releaseToken != nil {
			rh.releaseToken()
		}
		if rh.hold != nil {
			rh.hold.Release()
		}
	})
}

// releaseAdmitted drops the admission stored by admitRPC. A context
// without one (a direct ingest call, before Start) does nothing.
func releaseAdmitted(ctx context.Context) {
	if ctx == nil {
		return
	}
	rh, _ := ctx.Value(rpcHoldKey{}).(*rpcHold)
	rh.release()
}

type rpcHoldKey struct{}

// noteGRPCBody stops the read timer and shrinks the reservation to n
// bytes, the encoded size, or 0 when the message will not be stored.
// A missing hold (ingest called without the tap) does nothing. The
// timer is stopped before the commit, so SQLite is not under the
// read deadline.
func (g *Side) noteGRPCBody(ctx context.Context, n int64) error {
	rh, _ := ctx.Value(rpcHoldKey{}).(*rpcHold)
	if rh == nil {
		return nil
	}
	if rh.stop != nil {
		rh.stop()
	}
	if rh.hold != nil {
		rh.hold.Shrink(n)
	}
	return nil
}

// enterGRPCCommit counts a handler that is about to commit. The stats
// End event is the only thing that drops the count, after gRPC has
// accepted the status for writing. Shutdown waits on that count.
func (g *Side) enterGRPCCommit(ctx context.Context) {
	if g == nil || g.commits == nil {
		return
	}
	rh, _ := ctx.Value(rpcHoldKey{}).(*rpcHold)
	if rh == nil {
		return
	}
	g.commits.add()
	rh.commitDone = g.commits.done
}

func releaseGRPCCommit(ctx context.Context) {
	if ctx == nil {
		return
	}
	rh, _ := ctx.Value(rpcHoldKey{}).(*rpcHold)
	if rh == nil {
		return
	}
	rh.commitOnce.Do(func() {
		if rh.commitDone != nil {
			rh.commitDone()
		}
	})
}

// readCtx is the stream context for one admitted RPC. Its timer cancels
// the read with context.DeadlineExceeded after --read-timeout. stop
// disarms that timer without cancelling, which is how the commit stays
// off the deadline. The parent cancel still ends the context. rh is the
// admission to release when that happens or when the handler returns.
type readCtx struct {
	context.Context
	rh       *rpcHold
	done     chan struct{}
	deadline time.Time
	mu       sync.Mutex
	err      error
	timer    *time.Timer
	stopped  bool
	closed   bool
}

func newReadCtx(parent context.Context, wait time.Duration) *readCtx {
	c := &readCtx{
		Context:  parent,
		done:     make(chan struct{}),
		deadline: time.Now().Add(wait),
	}
	c.timer = time.AfterFunc(wait, c.failRead)
	go func() {
		<-parent.Done()
		c.fail(parent.Err())
	}()
	return c
}

func (c *readCtx) Done() <-chan struct{} { return c.done }

func (c *readCtx) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	return c.Context.Err()
}

func (c *readCtx) Deadline() (time.Time, bool) {
	c.mu.Lock()
	stopped := c.stopped
	deadline := c.deadline
	c.mu.Unlock()
	if stopped {
		return c.Context.Deadline()
	}
	return deadline, true
}

// stop disarms the read timer. A timer that has already cancelled the
// read stays cancelled.
func (c *readCtx) stop() {
	c.mu.Lock()
	c.stopped = true
	t := c.timer
	c.timer = nil
	c.mu.Unlock()
	if t != nil {
		t.Stop()
	}
}

func (c *readCtx) failRead() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || c.closed {
		return
	}
	c.closed = true
	c.err = context.DeadlineExceeded
	close(c.done)
}

// failIfReading cancels a call that is still waiting for its message.
// A call that already stopped the timer, because the message arrived,
// is left alone so its commit can finish.
func (c *readCtx) failIfReading() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || c.closed {
		return
	}
	c.closed = true
	c.err = context.DeadlineExceeded
	close(c.done)
}

func (g *Side) trackRead(c *readCtx) {
	if g == nil || c == nil {
		return
	}
	g.mu.Lock()
	if g.reads == nil {
		g.reads = map[*readCtx]struct{}{}
	}
	g.reads[c] = struct{}{}
	g.mu.Unlock()
}

func (g *Side) untrackRead(c *readCtx) {
	if g == nil || c == nil {
		return
	}
	g.mu.Lock()
	delete(g.reads, c)
	g.mu.Unlock()
}

// reapFinishedReads releases admissions whose RPC has already ended and
// that have not entered the handler. The stream context is cancelled
// before the status is flushed, and the context callback that releases
// the admission runs later, on another goroutine. Walking the map here,
// on the goroutine that is about to take a new slot, closes that gap.
// The scan is bounded by the listener cap and the per-connection stream
// cap (<= 128*32).
func (g *Side) reapFinishedReads() {
	if g == nil {
		return
	}
	g.mu.Lock()
	var done []*readCtx
	for c := range g.reads {
		if c.finished() {
			done = append(done, c)
		}
	}
	g.mu.Unlock()
	for _, c := range done {
		if c == nil || c.rh == nil || c.rh.entered.Load() {
			continue
		}
		c.rh.release()
	}
}

// finished reports that this call is no longer in flight. The done
// channel is closed by the read timer and by parent cancellation once
// that goroutine has run. The parent error is set earlier, on the
// handler goroutine, before the status is flushed.
func (c *readCtx) finished() bool {
	if c == nil {
		return false
	}
	select {
	case <-c.done:
		return true
	default:
	}
	return c.Context != nil && c.Context.Err() != nil
}

func (g *Side) cancelReadingRPCs() {
	g.mu.Lock()
	reading := make([]*readCtx, 0, len(g.reads))
	for c := range g.reads {
		reading = append(reading, c)
	}
	g.mu.Unlock()
	for _, c := range reading {
		c.failIfReading()
	}
}

func (c *readCtx) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	if c.err == nil {
		c.err = err
	}
	close(c.done)
}

// retryExhausted is RESOURCE_EXHAUSTED with RetryInfo. OTLP treats that
// code as retryable only when RetryInfo is present. A payload that is
// simply too large does not use this helper.
func retryExhausted(msg string) error {
	st, err := status.New(codes.ResourceExhausted, msg).WithDetails(&errdetails.RetryInfo{
		RetryDelay: durationpb.New(netlimit.RetryAfter),
	})
	if err != nil {
		return status.Error(codes.ResourceExhausted, msg)
	}
	return st.Err()
}

// retryUnavailable is UNAVAILABLE with RetryInfo. OTLP retries that code.
// The delay matches HTTP Retry-After on a locked commit.
func retryUnavailable(msg string) error {
	st, err := status.New(codes.Unavailable, msg).WithDetails(&errdetails.RetryInfo{
		RetryDelay: durationpb.New(netlimit.RetryAfter),
	})
	if err != nil {
		return status.Error(codes.Unavailable, msg)
	}
	return st.Err()
}

// commitGate counts gRPC handlers that have passed beforeInsert and have
// not yet had their status handed to the transport. Shutdown waits for
// it, bounded, before Stop closes connections. idle is closed while n
// is zero and is replaced on the next add, so wait can select on it
// and return when the timeout fires. No goroutine is left behind.
type commitGate struct {
	mu   sync.Mutex
	n    int
	idle chan struct{}
}

func newCommitGate() *commitGate {
	idle := make(chan struct{})
	close(idle)
	return &commitGate{idle: idle}
}

func (g *commitGate) add() {
	g.mu.Lock()
	if g.n == 0 {
		g.idle = make(chan struct{})
	}
	g.n++
	g.mu.Unlock()
}

func (g *commitGate) done() {
	g.mu.Lock()
	if g.n == 0 {
		g.mu.Unlock()
		return
	}
	g.n--
	if g.n == 0 {
		close(g.idle)
	}
	g.mu.Unlock()
}

func (g *commitGate) wait(d time.Duration) {
	g.mu.Lock()
	idle := g.idle
	g.mu.Unlock()
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-idle:
	case <-timer.C:
	}
}

// TagRPC keeps the stream context, including the reservation.
func (g *Side) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context {
	return ctx
}

// HandleRPC releases the commit count after gRPC has accepted the status
// for writing. That is the only release. Shutdown waits on the count.
func (g *Side) HandleRPC(ctx context.Context, rs stats.RPCStats) {
	if _, ok := rs.(*stats.End); ok {
		releaseGRPCCommit(ctx)
	}
}

// TagConn is part of the stats handler. Per-stream state is created in
// admitRPC, after auth, not from the connection.
func (g *Side) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context {
	return ctx
}

// HandleConn is part of the stats handler.
func (g *Side) HandleConn(context.Context, stats.ConnStats) {}
