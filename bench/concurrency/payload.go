package main

import (
	"sync/atomic"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/paulpham157/sdf/internal/record"
)

// recordsPerExport is the number of stored rows in one posted batch.
// Each request is one signal, which is how the agents export.
const recordsPerExport = 8

// exportBodies is the three protobuf bodies the agents rotate through.
type exportBodies struct {
	traces  []byte
	logs    []byte
	metrics []byte
}

func (e exportBodies) at(i int) (path string, body []byte) {
	switch i % 3 {
	case 0:
		return "/v1/traces", e.traces
	case 1:
		return "/v1/logs", e.logs
	default:
		return "/v1/metrics", e.metrics
	}
}

func buildExports() (exportBodies, error) {
	traces, err := proto.Marshal(traceExport())
	if err != nil {
		return exportBodies{}, err
	}
	logs, err := proto.Marshal(logExport())
	if err != nil {
		return exportBodies{}, err
	}
	metrics, err := proto.Marshal(metricExport())
	if err != nil {
		return exportBodies{}, err
	}
	return exportBodies{traces: traces, logs: logs, metrics: metrics}, nil
}

func kv(key, value string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: key, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: value}}}
}

func resourceAttrs() []*commonpb.KeyValue {
	return []*commonpb.KeyValue{
		kv("service.name", "claude-code"),
		kv("session.id", "bench-session"),
		kv("host.name", "bench"),
	}
}

func traceExport() *coltracepb.ExportTraceServiceRequest {
	spans := make([]*tracepb.Span, recordsPerExport)
	for i := range spans {
		spans[i] = &tracepb.Span{
			TraceId:           []byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, byte(i + 1)},
			SpanId:            []byte{0xaa, 0xbb, 0xcc, 0xdd, 0x11, 0x22, 0x33, byte(i + 1)},
			Name:              "claude_code.interaction",
			StartTimeUnixNano: 1_700_000_000_000_000_000,
			EndTimeUnixNano:   1_700_000_000_050_000_000,
			Attributes: []*commonpb.KeyValue{
				kv("session.id", "bench-session"),
				kv("gen_ai.request.model", "sample-model"),
				kv("gen_ai.usage.input_tokens", "1200"),
				kv("gen_ai.usage.output_tokens", "80"),
				kv("prompt", "user text that is dropped before the row is stored"),
				kv("tool_name", "Bash"),
			},
			Status: &tracepb.Status{Code: tracepb.Status_STATUS_CODE_OK},
		}
	}
	return &coltracepb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{{
			Resource: &resourcepb.Resource{Attributes: resourceAttrs()},
			ScopeSpans: []*tracepb.ScopeSpans{{
				Scope: &commonpb.InstrumentationScope{Name: "bench", Version: "0"},
				Spans: spans,
			}},
		}},
	}
}

func logExport() *collogspb.ExportLogsServiceRequest {
	recs := make([]*logspb.LogRecord, recordsPerExport)
	for i := range recs {
		recs[i] = &logspb.LogRecord{
			TimeUnixNano: uint64(1_700_000_000_000_000_000 + i),
			EventName:    "claude_code.api_request",
			Body:         &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "claude_code.api_request"}},
			Attributes: []*commonpb.KeyValue{
				kv("session.id", "bench-session"),
				kv("event.name", "claude_code.api_request"),
				kv("gen_ai.request.model", "sample-model"),
				kv("gen_ai.usage.input_tokens", "1200"),
				kv("gen_ai.usage.output_tokens", "80"),
				kv("prompt", "user text that is dropped before the row is stored"),
				kv("tool_name", "Bash"),
				kv("error.type", "timeout"),
			},
		}
	}
	return &collogspb.ExportLogsServiceRequest{
		ResourceLogs: []*logspb.ResourceLogs{{
			Resource: &resourcepb.Resource{Attributes: resourceAttrs()},
			ScopeLogs: []*logspb.ScopeLogs{{
				Scope:      &commonpb.InstrumentationScope{Name: "bench", Version: "0"},
				LogRecords: recs,
			}},
		}},
	}
}

func metricExport() *colmetricspb.ExportMetricsServiceRequest {
	points := make([]*metricspb.NumberDataPoint, recordsPerExport)
	for i := range points {
		points[i] = &metricspb.NumberDataPoint{
			TimeUnixNano: uint64(1_700_000_000_000_000_000 + i),
			Value:        &metricspb.NumberDataPoint_AsInt{AsInt: int64(1000 + i)},
			Attributes: []*commonpb.KeyValue{
				kv("type", "input"),
				kv("session.id", "bench-session"),
				kv("gen_ai.request.model", "sample-model"),
			},
		}
	}
	return &colmetricspb.ExportMetricsServiceRequest{
		ResourceMetrics: []*metricspb.ResourceMetrics{{
			Resource: &resourcepb.Resource{Attributes: resourceAttrs()},
			ScopeMetrics: []*metricspb.ScopeMetrics{{
				Metrics: []*metricspb.Metric{{
					Name: "claude_code.token.usage",
					Unit: "tokens",
					Data: &metricspb.Metric_Sum{Sum: &metricspb.Sum{
						AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE,
						IsMonotonic:            true,
						DataPoints:             points,
					}},
				}},
			}},
		}},
	}
}

// benchRecords is one in-process insert of recordsPerExport log rows,
// including prompt text so Insert redacts before the commit.
var benchSeq atomic.Uint64

func benchRecords() []record.Record {
	seq := benchSeq.Add(1)
	recs := make([]record.Record, recordsPerExport)
	prompt := "user text that is dropped before the row is stored"
	for i := range recs {
		recs[i] = record.Record{
			Signal:       "logs",
			ServiceName:  strPtr("claude-code"),
			SessionID:    strPtr("bench-session"),
			Name:         strPtr("claude_code.api_request"),
			TimeUnixNano: i64Ptr(1_700_000_000_000_000_000 + int64(seq)*100 + int64(i)),
			Attributes: map[string]any{
				"session.id":                 "bench-session",
				"event.name":                 "claude_code.api_request",
				"gen_ai.request.model":       "sample-model",
				"gen_ai.usage.input_tokens":  "1200",
				"gen_ai.usage.output_tokens": "80",
				"prompt":                     prompt,
				"tool_name":                  "Bash",
			},
			Resource: map[string]any{
				"service.name": "claude-code",
				"session.id":   "bench-session",
				"host.name":    "bench",
			},
			Body: strPtr("claude_code.api_request"),
		}
	}
	return recs
}

func strPtr(s string) *string { return &s }

func i64Ptr(n int64) *int64 { return &n }

// pacedInterval is how often one paced agent posts. Two exports a second
// is a busy coding agent, not a flood.
const pacedInterval = 500 * time.Millisecond

// rejectBackoff is how long the harness waits after HTTP 429 or 503.
// The receiver sends Retry-After: 1. A real exporter waits that long.
// The harness waits less so a short run still records repeated rejects.
const rejectBackoff = 20 * time.Millisecond

// commandTimeout bounds one CLI process. It is longer than the store's
// 5s busy_timeout, so a lock wait ends in SQLite's error instead of a kill.
const commandTimeout = 7 * time.Second

// probeGap is the pause between lock-probe and read-probe samples.
const probeGap = 20 * time.Millisecond
