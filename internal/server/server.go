// Package server is the local OTLP/HTTP receiver.
//
// HTTP listens for JSON and protobuf on /v1/traces, /v1/metrics, and /v1/logs.
// The media type has to be application/json or application/x-protobuf.
// Anything else, including a missing Content-Type, is 415 and is not written.
// A request that carries an Origin header is 403 and is not written. When the
// listener is bound to loopback, Host must be localhost, 127.0.0.1, or [::1]
// (port optional, or the bound port); any other host is 403. A non-loopback
// bind does not apply that Host check.
// A body may use Content-Length or Transfer-Encoding: chunked. Chunked wins
// when both are present. Content-Encoding: gzip is inflated after the body
// is read; the decompressed size shares the same limit as the raw body.
// At most one non-identity coding is accepted. Any other content encoding
// is rejected with 415.
//
// OTLP/gRPC is a separate listener in internal/otlpgrpc. This package does
// not import it. sdf-server attaches that listener to a started Server.
//
// When Token is set, POST /v1/traces, /v1/metrics, /v1/logs, and
// /v1/sessions require Authorization: Bearer <token>. GET /health stays
// unauthenticated. An unset Token leaves the receiver open. The same token
// is what otlpgrpc checks on Export RPCs.
//
// Limits bound connections, header and body time, and bytes buffered at
// once. Zero fields use defaults. A request is acknowledged only after
// the SQLite commit. Exports are prepared on the caller's goroutine and
// committed by one writer, which groups exports already waiting on its
// queue into one transaction. The queue is bounded. When it is full the
// receiver refuses the export instead of waiting. Shutdown drains that
// queue before it returns. A cap or a timeout is a failure response, not
// a partial success, so the client retries it.
package server

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"os"
	"sync"

	"google.golang.org/protobuf/proto"

	"github.com/paulpham157/sdf/internal/httphost"
	"github.com/paulpham157/sdf/internal/netlimit"
	"github.com/paulpham157/sdf/internal/store"
)

// Server accepts OTLP/HTTP on one listener.
type Server struct {
	Host     string
	HTTPPort int
	Store    *store.Store
	// Forward, when set, takes each parsed export in place of Store. The
	// receiver then accepts only the three OTLP paths and GET /health.
	// Forward returns 200 once the export is safe, or a 5xx status.
	Forward func(signal string, msg proto.Message) int
	Quiet   bool
	// Token, when non-empty, requires a matching Bearer token on write
	// paths. It is never written to the request log.
	Token string
	// Team, when set, authorizes every route but GET /health per user.
	Team Team
	// TLS, when set, encrypts the HTTP listener and an attached gRPC one.
	TLS *tls.Config
	// Log receives request lines when Quiet is false. When nil, stderr is used.
	Log io.Writer
	// Limits configures the connection, timeout, and byte caps. Zero
	// fields use defaults. It is read once in Start; later changes are
	// ignored.
	Limits netlimit.Limits

	httpLn   net.Listener
	httpLim  *netlimit.Listener
	log      io.Writer
	httpHost string
	httpPort string

	lim         netlimit.Limits
	budget      *netlimit.Budget
	tokens      *netlimit.Gate
	ctx         context.Context
	cancel      context.CancelFunc
	httpWG      sync.WaitGroup
	stopOnce    sync.Once
	blockInsert func(context.Context) error
	// blockAfterInsert delays the success response after the commit.
	// Tests use it to prove Shutdown does not drop that response.
	// It is not set in production.
	blockAfterInsert func(context.Context)
	// gatherWait and blockCommit are test hooks for the writer. gatherWait
	// runs after the first queued export is taken and before the rest of
	// the queue is drained. blockCommit runs after that drain and before
	// the transaction. Neither is set in production.
	gatherWait  func()
	blockCommit func()
	writer      *committer

	phaseMu sync.Mutex
	// reading is the HTTP connections still in a read. Shutdown closes
	// these and leaves a connection that has started its commit alone,
	// so the client receives the 200 for a row that was stored.
	reading map[net.Conn]struct{}
	// onShutdown runs after HTTP handlers are asked to finish and before
	// the writer closes. otlpgrpc registers it to stop its listener.
	onShutdown func()
}

// Start binds the HTTP listener and serves until Shutdown. It does not
// open a gRPC port. Call otlpgrpc.Attach after Start when that listener
// is wanted.
func (s *Server) Start() error {
	if s.Store == nil && s.Forward == nil {
		return fmt.Errorf("store is required")
	}
	lim, err := netlimit.Resolve(s.Limits)
	if err != nil {
		return err
	}
	if s.log == nil {
		if s.Log != nil {
			s.log = s.Log
		} else {
			s.log = os.Stderr
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.lim = lim
	s.budget = netlimit.NewBudget(lim.MaxInFlightBytes)
	s.tokens = netlimit.NewGate(lim.MaxConnsPerToken)
	s.ctx = ctx
	s.cancel = cancel
	host := s.Host
	if host == "" {
		host = "127.0.0.1"
	}
	httpLn, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(s.HTTPPort)))
	if err != nil {
		cancel()
		return err
	}
	httpHost, httpPort, err := net.SplitHostPort(httpLn.Addr().String())
	if err != nil {
		_ = httpLn.Close()
		cancel()
		return err
	}
	s.httpLim = netlimit.Wrap(httpLn, lim.MaxConns, lim.MaxConnsPerIP)
	// The exemption keys on the bind host the operator set, not on the
	// peer and not on the address Listen resolved. 0.0.0.0 stays capped
	// even when ExemptPerIP was set and the peer is 127.0.0.1.
	if lim.ExemptPerIP && httphost.ServeLoopback(host) {
		s.httpLim.ExemptPerIP()
	}
	s.httpLn = s.httpLim
	s.httpHost = httpHost
	s.httpPort = httpPort
	s.startWriter()
	s.httpWG.Add(1)
	var ln net.Listener = s.httpLim
	if s.TLS != nil {
		s.httpLim.Silent = true
		ln = tls.NewListener(s.httpLim, s.TLS)
	}
	go s.serveHTTP(ln)
	return nil
}

// HTTPAddress is the bound HTTP host:port.
func (s *Server) HTTPAddress() string {
	if s.httpLn == nil {
		return ""
	}
	return s.httpLn.Addr().String()
}

// Shutdown stops the HTTP listener. It cancels the server context, closes
// HTTP connections that are still reading, and leaves a connection that
// has started its commit to finish and write the 200. It then waits for
// those handlers and runs the OnShutdown hook, which is how a gRPC
// listener attached later stops. A second call does nothing.
func (s *Server) Shutdown() {
	s.stopOnce.Do(func() {
		s.phaseMu.Lock()
		if s.cancel != nil {
			s.cancel()
		}
		reading := make([]net.Conn, 0, len(s.reading))
		for c := range s.reading {
			reading = append(reading, c)
		}
		hook := s.onShutdown
		s.phaseMu.Unlock()
		if s.httpLn != nil {
			_ = s.httpLn.Close()
		}
		for _, c := range reading {
			_ = c.Close()
		}
		s.httpWG.Wait()
		if hook != nil {
			hook()
		}
		// Handlers have been asked to finish, including a commit they
		// already queued. Drain what is left and wait until the writer
		// has left the connection, so the caller can close the database
		// after Shutdown returns.
		if s.writer != nil {
			s.writer.Close()
		}
	})
}

// startWriter launches the single OTLP committer. Start calls it. A
// benchmark that does not bind listeners calls it too. A second call
// does nothing.
func (s *Server) startWriter() {
	if s.writer != nil || s.Store == nil {
		return
	}
	s.writer = newCommitter(s.Store, func() {
		if s.gatherWait != nil {
			s.gatherWait()
		}
	}, func() {
		if s.blockCommit != nil {
			s.blockCommit()
		}
	})
}

// trackReading records an HTTP connection until it closes or begins a commit.
// It fails when shutdown has already been requested, so a handler cannot
// block in a read that Shutdown's snapshot already missed.
func (s *Server) trackReading(c net.Conn) error {
	s.phaseMu.Lock()
	defer s.phaseMu.Unlock()
	if s.ctx != nil && s.ctx.Err() != nil {
		return ErrStopping
	}
	if s.reading == nil {
		s.reading = map[net.Conn]struct{}{}
	}
	s.reading[c] = struct{}{}
	return nil
}

func (s *Server) untrack(c net.Conn) {
	s.phaseMu.Lock()
	delete(s.reading, c)
	s.phaseMu.Unlock()
}

// beginHTTPCommit takes the connection out of the reading set and then
// checks shutdown. The two happen under one lock with Shutdown, so a
// connection is not closed and also allowed to commit.
func (s *Server) beginHTTPCommit(c net.Conn) error {
	s.phaseMu.Lock()
	delete(s.reading, c)
	stopped := s.ctx != nil && s.ctx.Err() != nil
	s.phaseMu.Unlock()
	if stopped {
		return ErrStopping
	}
	return s.beforeInsert()
}
