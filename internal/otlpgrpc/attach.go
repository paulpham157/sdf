// Package otlpgrpc attaches an OTLP/gRPC listener to an HTTP receiver.
// sdf-server calls Attach. The sdf binary does not import this package.
package otlpgrpc

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	_ "google.golang.org/grpc/encoding/gzip"
	"google.golang.org/grpc/keepalive"

	"github.com/paulpham157/sdf/internal/httphost"
	"github.com/paulpham157/sdf/internal/netlimit"
	"github.com/paulpham157/sdf/internal/server"
)

// grpcGraceTimeout is one slice of the shutdown wait. GracefulStop gets
// one slice, a commit already in progress gets another, and then Stop
// runs if the server is still waiting. The three slices are about 6s.
const grpcGraceTimeout = 2 * time.Second

// Side is one gRPC listener bound to a started HTTP server. Shutdown of
// that server stops this listener. The HTTP package does not know the
// type.
type Side struct {
	srv     *server.Server
	ln      net.Listener
	lim     *netlimit.Listener
	grpcSrv *grpc.Server
	commits *commitGate
	mu      sync.Mutex
	reads   map[*readCtx]struct{}
}

// Attach listens on host:port and serves OTLP Export until srv.Shutdown.
// host is the same bind host as the HTTP listener. port 0 picks a free
// port. The gRPC share of the in-flight budget is half, and always enough
// for one body, matching the split the combined receiver used.
func Attach(srv *server.Server, host string, port int) (*Side, error) {
	if srv == nil {
		return nil, fmt.Errorf("server is required")
	}
	lim := srv.ResolvedLimits()
	if lim.MaxBodyBytes < 1 {
		return nil, fmt.Errorf("attach after Start")
	}
	if host == "" {
		host = "127.0.0.1"
	}
	grpcMax := lim.MaxInFlightBytes / 2
	if grpcMax < int64(lim.MaxBodyBytes) {
		grpcMax = int64(lim.MaxBodyBytes)
	}
	if b := srv.Budget(); b != nil {
		b.SetGrpcMax(grpcMax)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(port)))
	if err != nil {
		return nil, err
	}
	wrapped := netlimit.Wrap(ln, lim.MaxConns, lim.MaxConnsPerIP)
	if lim.ExemptPerIP && httphost.ServeLoopback(host) {
		wrapped.ExemptPerIP()
	}
	// An over-limit gRPC connection is closed with no bytes. Writing an
	// HTTP status here would block Accept on a client that does not read.
	wrapped.Silent = true
	g := &Side{
		srv:     srv,
		ln:      wrapped,
		lim:     wrapped,
		commits: newCommitGate(),
	}
	opts := []grpc.ServerOption{
		grpc.MaxRecvMsgSize(lim.MaxBodyBytes),
		grpc.MaxSendMsgSize(lim.MaxBodyBytes),
		grpc.MaxConcurrentStreams(maxConcurrentStreams),
		grpc.MaxHeaderListSize(maxHeaderListSize),
		grpc.ConnectionTimeout(lim.ReadHeaderTimeout),
		grpc.KeepaliveParams(keepalive.ServerParameters{
			MaxConnectionIdle:     lim.IdleTimeout,
			MaxConnectionAge:      maxConnectionAge,
			MaxConnectionAgeGrace: maxConnectionAgeGrace,
			Time:                  keepaliveTime,
			Timeout:               keepaliveTimeout,
		}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             minPingInterval,
			PermitWithoutStream: true,
		}),
		grpc.UnaryInterceptor(g.authInterceptor),
		grpc.StreamInterceptor(g.streamAuthInterceptor),
		grpc.InTapHandle(g.admitRPC),
		grpc.StatsHandler(g),
	}
	if srv.TLS != nil {
		opts = append(opts, grpc.Creds(credentials.NewTLS(srv.TLS.Clone())))
	}
	g.grpcSrv = grpc.NewServer(opts...)
	coltracepb.RegisterTraceServiceServer(g.grpcSrv, traceService{side: g})
	colmetricspb.RegisterMetricsServiceServer(g.grpcSrv, metricsService{side: g})
	collogspb.RegisterLogsServiceServer(g.grpcSrv, logsService{side: g})
	srv.OnShutdown(g.stop)
	go func() {
		_ = g.grpcSrv.Serve(wrapped)
	}()
	return g, nil
}

// Address is the bound gRPC host:port.
func (g *Side) Address() string {
	if g == nil || g.ln == nil {
		return ""
	}
	return g.ln.Addr().String()
}

// AdmitRPC runs the gRPC tap on ctx. Tests use it to admit a call whose
// context is already cancelled.
func (g *Side) AdmitRPC(ctx context.Context) (context.Context, error) {
	return g.admitRPC(ctx, nil)
}

// ReadingRPCs is how many admitted gRPC calls are still tracked.
func (g *Side) ReadingRPCs() int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.reads)
}

func (g *Side) stop() {
	if g == nil || g.grpcSrv == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		g.grpcSrv.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(grpcGraceTimeout):
		// Header-only and stalled reads are what hold GracefulStop.
		// Cancelling them lets a commit already in progress write its
		// status on an open connection. Stop is the fallback when that
		// still does not return.
		g.cancelReadingRPCs()
		if g.commits != nil {
			g.commits.wait(grpcGraceTimeout)
		}
		select {
		case <-done:
		case <-time.After(grpcGraceTimeout):
			g.grpcSrv.Stop()
			<-done
		}
	}
	if g.ln != nil {
		_ = g.ln.Close()
	}
}
