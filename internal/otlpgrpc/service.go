package otlpgrpc

import (
	"context"
	"errors"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/paulpham157/sdf/internal/otlp"
	"github.com/paulpham157/sdf/internal/server"
	"github.com/paulpham157/sdf/internal/store"
)

type traceService struct {
	coltracepb.UnimplementedTraceServiceServer
	side *Side
}

func (t traceService) Export(ctx context.Context, req *coltracepb.ExportTraceServiceRequest) (*coltracepb.ExportTraceServiceResponse, error) {
	if err := ingest(ctx, t.side, "traces", req); err != nil {
		return nil, err
	}
	return &coltracepb.ExportTraceServiceResponse{}, nil
}

type metricsService struct {
	colmetricspb.UnimplementedMetricsServiceServer
	side *Side
}

func (m metricsService) Export(ctx context.Context, req *colmetricspb.ExportMetricsServiceRequest) (*colmetricspb.ExportMetricsServiceResponse, error) {
	if err := ingest(ctx, m.side, "metrics", req); err != nil {
		return nil, err
	}
	return &colmetricspb.ExportMetricsServiceResponse{}, nil
}

type logsService struct {
	collogspb.UnimplementedLogsServiceServer
	side *Side
}

func (l logsService) Export(ctx context.Context, req *collogspb.ExportLogsServiceRequest) (*collogspb.ExportLogsServiceResponse, error) {
	if err := ingest(ctx, l.side, "logs", req); err != nil {
		return nil, err
	}
	return &collogspb.ExportLogsServiceResponse{}, nil
}

// exportData is the data message DecodeRequest reads. The collector
// request and that data message share field 1, so the lists move without
// a second unmarshal. DecodeRequest stays on the data types so the HTTP
// binary does not import the collector proto, which also imports grpc.
func exportData(msg proto.Message) proto.Message {
	switch m := msg.(type) {
	case *coltracepb.ExportTraceServiceRequest:
		return &tracepb.TracesData{ResourceSpans: m.GetResourceSpans()}
	case *colmetricspb.ExportMetricsServiceRequest:
		return &metricspb.MetricsData{ResourceMetrics: m.GetResourceMetrics()}
	case *collogspb.ExportLogsServiceRequest:
		return &logspb.LogsData{ResourceLogs: m.GetResourceLogs()}
	default:
		return msg
	}
}

func ingest(ctx context.Context, side *Side, signal string, msg proto.Message) error {
	srv := (*server.Server)(nil)
	if side != nil {
		srv = side.srv
	}
	// entered is set before the defer so a cancel during this call does
	// not release the reservation from the context callback. The defer
	// is the only release once the handler has the decoded request.
	if rh, _ := ctx.Value(rpcHoldKey{}).(*rpcHold); rh != nil {
		rh.entered.Store(true)
	}
	// Drop the admission before returning. gRPC writes the status after
	// this return, so the reservation and the token slot are free before
	// the client can observe the result and start another call.
	defer releaseAdmitted(ctx)
	// The gRPC server has already decoded the request. Size is the encoded
	// length. Zero means the server was not started and the package default
	// applies, which is what a direct call and the benchmark use.
	limit := 0
	if srv != nil {
		limit = srv.ResolvedLimits().MaxBodyBytes
	}
	if limit < 1 {
		limit = otlp.MaxBodyBytes
	}
	n := proto.Size(msg)
	if n > limit {
		// Drop the pessimistic reservation. No RetryInfo: the same
		// payload will not fit on a retry.
		if side != nil {
			_ = side.noteGRPCBody(ctx, 0)
		}
		return status.Error(codes.ResourceExhausted, server.MsgTooLarge)
	}
	// Shrink to the encoded size and stop the read timer before the
	// commit, so --read-timeout does not cover SQLite and a small
	// message does not keep holding the per-request maximum.
	if side != nil {
		if err := side.noteGRPCBody(ctx, int64(n)); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return status.FromContextError(err).Err()
	}
	// Count this commit until the status is written. Shutdown waits for
	// that, bounded, before it force-closes the connection.
	if side != nil {
		side.enterGRPCCommit(ctx)
	}
	// Do not commit if shutdown has started. A successful return is a full
	// success: partial_success stays unset.
	if srv == nil {
		return status.Error(codes.Internal, "store error")
	}
	if err := srv.BeforeInsert(); err != nil {
		return retryExhausted(server.MsgStopping)
	}
	records, err := otlp.DecodeRequest(signal, exportData(msg))
	if err != nil {
		return status.Error(codes.InvalidArgument, "could not parse OTLP payload")
	}
	actor, _ := ctx.Value(actorKey{}).(string)
	if srv.Team != nil && actor == "" {
		return status.Error(codes.Unauthenticated, "unauthenticated")
	}
	if err := srv.InsertRecordsAs(records, actor); err != nil {
		return exportErr(err)
	}
	srv.BlockAfterInsert(ctx)
	return nil
}

// exportErr is the gRPC status for a commit that did not succeed. A full
// queue and a committer that has closed are both retryable. A prepare or
// commit failure stays Internal: the same payload may be a NaN attribute
// that passed the OTLP decoder, and this process still answers that as a
// store error rather than InvalidArgument.
func exportErr(err error) error {
	switch {
	case errors.Is(err, server.ErrQueueFull):
		return retryExhausted("write queue full")
	case errors.Is(err, server.ErrStopping):
		return retryExhausted(server.MsgStopping)
	case store.SQLiteLock(err):
		// BEGIN IMMEDIATE or COMMIT could not get the write lock.
		// UNAVAILABLE is retryable. 500's Internal is not, and an
		// exporter would drop the batch.
		return retryUnavailable("database is locked")
	default:
		return status.Error(codes.Internal, "store error")
	}
}
