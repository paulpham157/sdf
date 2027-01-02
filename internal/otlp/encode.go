package otlp

import (
	"encoding/hex"
	"sort"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/paulpham157/sdf/internal/record"
)

// DropBytes removes every bytes value from msg, which Decode would turn
// into base64 text, and returns how many it removed.
func DropBytes(msg proto.Message) int {
	n := 0
	var walk func(m protoreflect.Message)
	isBytes := func(v *commonpb.AnyValue) bool {
		_, ok := v.GetValue().(*commonpb.AnyValue_BytesValue)
		if ok {
			n++
		}
		return ok
	}
	walk = func(m protoreflect.Message) {
		switch v := m.Interface().(type) {
		case *commonpb.KeyValue:
			if isBytes(v.Value) {
				v.Key, v.Value = "", nil
				return
			}
		case *logspb.LogRecord:
			if isBytes(v.Body) {
				v.Body = nil
			}
		case *commonpb.ArrayValue:
			kept := v.Values[:0]
			for _, item := range v.Values {
				if !isBytes(item) {
					kept = append(kept, item)
				}
			}
			v.Values = kept
		}
		m.Range(func(fd protoreflect.FieldDescriptor, val protoreflect.Value) bool {
			if fd.Message() == nil || fd.IsMap() {
				return true
			}
			if fd.IsList() {
				l := val.List()
				for i := 0; i < l.Len(); i++ {
					walk(l.Get(i).Message())
				}
				return true
			}
			walk(val.Message())
			return true
		})
	}
	walk(msg.ProtoReflect())
	return n
}

// HasSession reports whether attrs alone name a session.
func HasSession(attrs map[string]any) bool { return sessionID(attrs) != nil }

// Group is records that share one resource.
type Group struct {
	Resource map[string]any
	Records  []record.Record
}

// Encode builds a new OTLP export that Decode reads back as the same
// records. Only what a record holds is written.
func Encode(signal string, groups []Group) ([]byte, error) {
	var msg proto.Message
	switch signal {
	case "traces":
		out := &tracepb.TracesData{}
		for _, g := range groups {
			ss := &tracepb.ScopeSpans{}
			for _, r := range g.Records {
				ss.Spans = append(ss.Spans, encodeSpan(r))
			}
			out.ResourceSpans = append(out.ResourceSpans, &tracepb.ResourceSpans{
				Resource: &resourcepb.Resource{Attributes: encodeAttrs(g.Resource)}, ScopeSpans: []*tracepb.ScopeSpans{ss}})
		}
		msg = out
	case "metrics":
		out := &metricspb.MetricsData{}
		for _, g := range groups {
			sm := &metricspb.ScopeMetrics{}
			for _, r := range g.Records {
				sm.Metrics = append(sm.Metrics, encodeMetric(r))
			}
			out.ResourceMetrics = append(out.ResourceMetrics, &metricspb.ResourceMetrics{
				Resource: &resourcepb.Resource{Attributes: encodeAttrs(g.Resource)}, ScopeMetrics: []*metricspb.ScopeMetrics{sm}})
		}
		msg = out
	case "logs":
		out := &logspb.LogsData{}
		for _, g := range groups {
			sl := &logspb.ScopeLogs{}
			for _, r := range g.Records {
				sl.LogRecords = append(sl.LogRecords, encodeLog(r))
			}
			out.ResourceLogs = append(out.ResourceLogs, &logspb.ResourceLogs{
				Resource: &resourcepb.Resource{Attributes: encodeAttrs(g.Resource)}, ScopeLogs: []*logspb.ScopeLogs{sl}})
		}
		msg = out
	default:
		return nil, errf("unknown signal " + signal)
	}
	return proto.MarshalOptions{Deterministic: true}.Marshal(msg)
}

func encodeSpan(r record.Record) *tracepb.Span {
	s := &tracepb.Span{
		TraceId: encodeID(r.TraceID, 16), SpanId: encodeID(r.SpanID, 8), ParentSpanId: encodeID(r.ParentSpanID, 8),
		Name: text(r.Name), StartTimeUnixNano: stamp(r.StartUnixNano), EndTimeUnixNano: stamp(r.EndUnixNano),
		Attributes: encodeAttrs(r.Attributes),
	}
	st := &tracepb.Status{Message: text(r.StatusMessage)}
	switch r.StatusCode {
	case "OK":
		st.Code = tracepb.Status_STATUS_CODE_OK
	case "ERROR":
		st.Code = tracepb.Status_STATUS_CODE_ERROR
	}
	if st.Code != 0 || st.Message != "" {
		s.Status = st
	}
	return s
}

func encodeLog(r record.Record) *logspb.LogRecord {
	l := &logspb.LogRecord{
		TimeUnixNano: stamp(r.TimeUnixNano), EventName: text(r.Name),
		Attributes: encodeAttrs(r.Attributes),
		TraceId:    encodeID(r.TraceID, 16), SpanId: encodeID(r.SpanID, 8),
	}
	if r.Body != nil {
		l.Body = encodeValue(*r.Body)
	}
	if r.TimeUnixNano == nil && r.EventTime != nil && unixNanoAttr(r.Attributes, "event_time_unix_nano") == nil {
		l.ObservedTimeUnixNano = stamp(r.EventTime)
	}
	return l
}

func encodeMetric(r record.Record) *metricspb.Metric {
	m := &metricspb.Metric{Name: text(r.Name), Unit: text(r.MetricUnit)}
	temp := metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_UNSPECIFIED
	switch text(r.MetricTemporality) {
	case "delta":
		temp = metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA
	case "cumulative":
		temp = metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE
	}
	attrs, start, when := encodeAttrs(r.Attributes), stamp(r.StartUnixNano), stamp(r.TimeUnixNano)
	kind := text(r.MetricKind)
	if kind == "histogram" {
		m.Data = &metricspb.Metric_Histogram{Histogram: &metricspb.Histogram{AggregationTemporality: temp,
			DataPoints: []*metricspb.HistogramDataPoint{{Attributes: attrs, StartTimeUnixNano: start, TimeUnixNano: when, Sum: r.Value}}}}
		return m
	}
	p := &metricspb.NumberDataPoint{Attributes: attrs, StartTimeUnixNano: start, TimeUnixNano: when}
	if r.Value != nil {
		p.Value = &metricspb.NumberDataPoint_AsDouble{AsDouble: *r.Value}
	}
	if kind == "gauge" {
		m.Data = &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{DataPoints: []*metricspb.NumberDataPoint{p}}}
	} else {
		m.Data = &metricspb.Metric_Sum{Sum: &metricspb.Sum{AggregationTemporality: temp, DataPoints: []*metricspb.NumberDataPoint{p}}}
	}
	return m
}

// encodeID keeps an id of the standard length, or the longer form a hex
// id in JSON decodes to. Other lengths are dropped.
func encodeID(id *string, size int) []byte {
	if id == nil {
		return nil
	}
	b, err := hex.DecodeString(*id)
	if err != nil || (len(b) != size && len(b) != size*3/2) {
		return nil
	}
	return b
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func stamp(n *int64) uint64 {
	if n == nil || *n < 0 {
		return 0
	}
	return uint64(*n)
}

func encodeAttrs(m map[string]any) []*commonpb.KeyValue {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]*commonpb.KeyValue, 0, len(keys))
	for _, k := range keys {
		out = append(out, &commonpb.KeyValue{Key: k, Value: encodeValue(m[k])})
	}
	return out
}

func encodeValue(v any) *commonpb.AnyValue {
	switch t := v.(type) {
	case string:
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: t}}
	case int64:
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: t}}
	case int:
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: int64(t)}}
	case float64:
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: t}}
	case bool:
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: t}}
	case []any:
		a := &commonpb.ArrayValue{}
		for _, item := range t {
			a.Values = append(a.Values, encodeValue(item))
		}
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: a}}
	case map[string]any:
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: &commonpb.KeyValueList{Values: encodeAttrs(t)}}}
	}
	return &commonpb.AnyValue{}
}
