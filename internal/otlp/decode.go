// Package otlp decodes OTLP/HTTP JSON and protobuf into flat records.
//
// JSON and protobuf both go through the official OTLP protobuf messages
// (go.opentelemetry.io/proto/otlp) so the two encodings share one shape.
// Trace and span ids follow the Python receiver: protobuf bytes are
// base64-encoded the way MessageToDict does, then a 16- or 32-character hex
// string is kept as hex and any other base64 string is decoded to hex.
// That preserves the ids in the hand-written JSON fixtures, which are hex
// strings of a length that is also valid base64.
package otlp

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/paulpham157/sdf/internal/genai"
	"github.com/paulpham157/sdf/internal/record"
)

// MaxBodyBytes is the largest export body the receiver accepts.
const MaxBodyBytes = 8_000_000

// Error is a payload that is not an OTLP export request.
type Error struct {
	msg string
}

func (e *Error) Error() string { return e.msg }

func errf(msg string) error { return &Error{msg: msg} }

var jsonUnmarshal = protojson.UnmarshalOptions{DiscardUnknown: true}

// First match wins among these canonical keys. Pi spans set session.id
// together with pi.session.id and gen_ai.conversation.id. Pi logs set only
// pi.session.id. Claude Code sets session.id.
var sessionKeys = []string{
	"session.id",
	"conversation.id",
	"pi.session.id",
	genai.AttrConversationID,
}

// HTTPMedia reports the OTLP/HTTP media type. ok is false unless the type
// is exactly application/json or application/x-protobuf. The comparison is
// case-insensitive. Parameters such as charset are allowed and ignored.
func HTTPMedia(contentType string) (media string, ok bool) {
	media = mediaType(contentType)
	switch media {
	case "application/json", "application/x-protobuf":
		return media, true
	default:
		return media, false
	}
}

// sessionIDAlias is the camelCase key some JS exporters emit on session
// error logs instead of session.id.
// It is consulted only when no
// canonical key is present. If both are present and differ, the canonical
// value is kept and the alias is ignored.
const sessionIDAlias = "sessionID"

// grokSpanSessionKey is the session attribute on Grok Build internal spans.
const grokSpanSessionKey = "session_id"

// grokService reports Grok Build's OTLP service names. The binary hardcodes
// grok-cli (grok-build with_service_name, called a wire commitment, and it
// ignores OTEL_SERVICE_NAME). grok is the name sdf uses on its own hook
// records. Neither value is rewritten; the summary maps both to grok.
func grokService(service string) bool {
	return service == "grok-cli" || service == "grok"
}

// Decode parses an OTLP export body. contentType application/json selects
// JSON. application/x-protobuf selects protobuf. Any other media type,
// including an empty one, is rejected. Parameters such as charset are
// allowed. The type match is case-insensitive. The body must be at most
// MaxBodyBytes; DecodeLimited takes a different cap.
func Decode(signal string, body []byte, contentType string) ([]record.Record, error) {
	return decodeLimited(signal, body, contentType, MaxBodyBytes)
}

// DecodeLimited is Decode with an explicit body cap. A non-positive limit
// is rejected so a caller cannot turn the check off.
func DecodeLimited(signal string, body []byte, contentType string, limit int) ([]record.Record, error) {
	if limit <= 0 {
		return nil, errf("payload too large")
	}
	return decodeLimited(signal, body, contentType, limit)
}

func decodeLimited(signal string, body []byte, contentType string, limit int) ([]record.Record, error) {
	msg, err := ParseLimited(signal, body, contentType, limit)
	if err != nil {
		return nil, err
	}
	return recordsFrom(signal, msg)
}

// ParseLimited is DecodeLimited that returns the parsed OTLP message.
func ParseLimited(signal string, body []byte, contentType string, limit int) (proto.Message, error) {
	if signal != "traces" && signal != "metrics" && signal != "logs" {
		return nil, errf("unknown signal " + signal)
	}
	if len(body) > limit {
		return nil, errf("payload too large")
	}
	msg := newRequest(signal)
	media, ok := HTTPMedia(contentType)
	if !ok {
		return nil, errf("unsupported media type")
	}
	var err error
	if media == "application/json" {
		if !utf8.Valid(body) {
			return nil, errf("could not parse OTLP payload")
		}
		err = jsonUnmarshal.Unmarshal(body, msg)
	} else {
		err = proto.Unmarshal(body, msg)
	}
	if err != nil {
		return nil, errf("could not parse OTLP payload")
	}
	return msg, nil
}

// DecodeRequest reads an OTLP export that is already a protobuf message,
// which is what a gRPC Export handler receives. It does not marshal the
// message. signal must name the message: traces, metrics, or logs.
func DecodeRequest(signal string, msg proto.Message) ([]record.Record, error) {
	if signal != "traces" && signal != "metrics" && signal != "logs" {
		return nil, errf("unknown signal " + signal)
	}
	if msg == nil {
		return nil, errf("could not parse OTLP payload")
	}
	return recordsFrom(signal, msg)
}

func recordsFrom(signal string, msg proto.Message) ([]record.Record, error) {
	switch m := msg.(type) {
	case *tracepb.TracesData:
		if signal != "traces" {
			return nil, errf("unknown signal " + signal)
		}
		return traces(m.GetResourceSpans()), nil
	case *metricspb.MetricsData:
		if signal != "metrics" {
			return nil, errf("unknown signal " + signal)
		}
		return metrics(m.GetResourceMetrics()), nil
	case *logspb.LogsData:
		if signal != "logs" {
			return nil, errf("unknown signal " + signal)
		}
		return logs(m.GetResourceLogs()), nil
	default:
		return nil, errf("could not parse OTLP payload")
	}
}

func newRequest(signal string) proto.Message {
	switch signal {
	case "traces":
		return &tracepb.TracesData{}
	case "metrics":
		return &metricspb.MetricsData{}
	default:
		return &logspb.LogsData{}
	}
}

func mediaType(contentType string) string {
	media, _, _ := strings.Cut(contentType, ";")
	return strings.ToLower(strings.TrimSpace(media))
}

func traces(resourceSpans []*tracepb.ResourceSpans) []record.Record {
	var out []record.Record
	for _, rs := range resourceSpans {
		resource := attributesOf(rs.GetResource().GetAttributes())
		for _, ss := range rs.GetScopeSpans() {
			scope := attributesOf(ss.GetScope().GetAttributes())
			for _, span := range ss.GetSpans() {
				attrs := attributesOf(span.GetAttributes())
				code, message := spanStatus(span)
				out = append(out, makeRecord(recordParts{
					signal:        "traces",
					resource:      resource,
					scope:         scope,
					attributes:    attrs,
					name:          emptyAsNil(span.GetName()),
					start:         nano(span.GetStartTimeUnixNano()),
					end:           nano(span.GetEndTimeUnixNano()),
					traceID:       otelID(span.GetTraceId()),
					spanID:        otelID(span.GetSpanId()),
					parentSpanID:  otelID(span.GetParentSpanId()),
					statusCode:    code,
					statusMessage: message,
				}))
			}
		}
	}
	return out
}

func metrics(resourceMetrics []*metricspb.ResourceMetrics) []record.Record {
	var out []record.Record
	for _, rm := range resourceMetrics {
		resource := attributesOf(rm.GetResource().GetAttributes())
		for _, sm := range rm.GetScopeMetrics() {
			scope := attributesOf(sm.GetScope().GetAttributes())
			for _, metric := range sm.GetMetrics() {
				name := emptyAsNil(metric.GetName())
				unit := emptyAsNil(metric.GetUnit())
				switch data := metric.GetData().(type) {
				case *metricspb.Metric_Gauge:
					for _, point := range data.Gauge.GetDataPoints() {
						out = append(out, metricRecord(resource, scope, name, unit, "gauge", "unspecified", point.GetAttributes(), point.GetStartTimeUnixNano(), point.GetTimeUnixNano(), numberPoint(point)))
					}
				case *metricspb.Metric_Sum:
					temp := temporality(data.Sum.GetAggregationTemporality())
					for _, point := range data.Sum.GetDataPoints() {
						out = append(out, metricRecord(resource, scope, name, unit, "sum", temp, point.GetAttributes(), point.GetStartTimeUnixNano(), point.GetTimeUnixNano(), numberPoint(point)))
					}
				case *metricspb.Metric_Histogram:
					temp := temporality(data.Histogram.GetAggregationTemporality())
					for _, point := range data.Histogram.GetDataPoints() {
						var value *float64
						if point.Sum != nil {
							v := *point.Sum
							value = &v
						}
						out = append(out, metricRecord(resource, scope, name, unit, "histogram", temp, point.GetAttributes(), point.GetStartTimeUnixNano(), point.GetTimeUnixNano(), value))
					}
				}
			}
		}
	}
	return out
}

func metricRecord(resource, scope map[string]any, name, unit *string, kind, temp string, attrs []*commonpb.KeyValue, start, when uint64, value *float64) record.Record {
	return makeRecord(recordParts{
		signal:      "metrics",
		resource:    resource,
		scope:       scope,
		attributes:  attributesOf(attrs),
		name:        name,
		start:       nano(start),
		when:        nano(when),
		value:       value,
		unit:        unit,
		temporality: record.Str(temp),
		kind:        record.Str(kind),
	})
}

func logs(resourceLogs []*logspb.ResourceLogs) []record.Record {
	var out []record.Record
	for _, rl := range resourceLogs {
		resource := attributesOf(rl.GetResource().GetAttributes())
		for _, sl := range rl.GetScopeLogs() {
			scope := attributesOf(sl.GetScope().GetAttributes())
			for _, rec := range sl.GetLogRecords() {
				attrs := attributesOf(rec.GetAttributes())
				body := bodyText(rec.GetBody())
				recOut := makeRecord(recordParts{
					signal:     "logs",
					resource:   resource,
					scope:      scope,
					attributes: attrs,
					name:       eventName(body, attrs, resource, rec.GetEventName()),
					when:       nano(rec.GetTimeUnixNano()),
					observed:   nano(rec.GetObservedTimeUnixNano()),
					body:       body,
					traceID:    otelID(rec.GetTraceId()),
					spanID:     otelID(rec.GetSpanId()),
				})
				recOut, keep := acceptSessionLog(recOut)
				if !keep {
					continue
				}
				out = append(out, recOut)
			}
		}
	}
	return out
}

type recordParts struct {
	signal        string
	resource      map[string]any
	scope         map[string]any
	attributes    map[string]any
	name          *string
	start         *int64
	end           *int64
	when          *int64
	observed      *int64
	body          *string
	value         *float64
	unit          *string
	temporality   *string
	kind          *string
	traceID       *string
	spanID        *string
	parentSpanID  *string
	statusCode    string
	statusMessage *string
}

func makeRecord(p recordParts) record.Record {
	if p.attributes == nil {
		p.attributes = map[string]any{}
	}
	if p.resource == nil {
		p.resource = map[string]any{}
	}
	session := sessionID(p.attributes, p.scope, p.resource)
	if service := record.OTLPText(p.resource["service.name"]); session == nil && p.signal == "traces" && service != nil && grokService(*service) {
		// Grok Build's internal spans (GROK_INTERNAL_OTLP_TRACES_ENDPOINT) put the
		// session in a snake_case session_id attribute, not session.id. Seen on
		// agent.prompt, session.*, tools.execute, and tool.execution from grok
		// 1.0.92 (live capture 2026-11-23). A 2.0.13 Cursor login sent no
		// internal spans, so this attribute was not rechecked. Scoped to
		// Grok's service names so another tool's unrelated session_id is
		// never read. The stored service.name stays whatever the export sent.
		session = record.OTLPText(p.attributes[grokSpanSessionKey])
	}
	rec := record.Record{
		Signal:            p.signal,
		ServiceName:       record.OTLPText(p.resource["service.name"]),
		SessionID:         session,
		Name:              p.name,
		StartUnixNano:     p.start,
		EndUnixNano:       p.end,
		TimeUnixNano:      p.when,
		EventTime:         clientEventTime(p),
		Value:             p.value,
		MetricUnit:        p.unit,
		MetricTemporality: p.temporality,
		MetricKind:        p.kind,
		Attributes:        p.attributes,
		Resource:          p.resource,
		Body:              p.body,
		TraceID:           p.traceID,
		SpanID:            p.spanID,
		ParentSpanID:      p.parentSpanID,
		StatusCode:        p.statusCode,
		StatusMessage:     p.statusMessage,
	}
	if stamped := unixNanoAttr(p.attributes, "event_time_unix_nano"); stamped != nil {
		rec.EventTime = clampEventTime(stamped)
	}
	if p.signal == "logs" {
		rec = normalizeSDFSession(rec)
	}
	return rec
}

// clientEventTime is the timestamp the exporter put on the record. A span
// uses its start, then its end. A log or a metric uses its time, then its
// start. Zero is already missing (nano returns nil).
func clientEventTime(p recordParts) *int64 {
	if p.signal == "traces" {
		if p.start != nil {
			return p.start
		}
		return p.end
	}
	if p.when != nil {
		return p.when
	}
	if p.signal == "logs" && p.observed != nil {
		return p.observed
	}
	return p.start
}

// eventTimeSkew is how far a client event_time_unix_nano may sit from the
// collector clock. A stamp outside that window is not stored.
const eventTimeSkew = 24 * time.Hour

func clampEventTime(stamp *int64) *int64 {
	if stamp == nil {
		return nil
	}
	now := time.Now().UnixNano()
	skew := int64(eventTimeSkew)
	d := *stamp - now
	if d < 0 {
		d = -d
	}
	if d > skew {
		return nil
	}
	return stamp
}

// normalizeSDFSession turns an sdf.session log into the open or close name
// the summary already reads. event_time_unix_nano is stored as event_time
// only when it is within eventTimeSkew of the collector clock. The summary
// window stays the collector clock, not that client stamp. A name that is
// already sdf.session.open or sdf.session.close is left as that name. An
// sdf.session log with no open or close edge stays sdf.session.
func normalizeSDFSession(rec record.Record) record.Record {
	if rec.Name == nil {
		return rec
	}
	switch *rec.Name {
	case "sdf.session", "sdf.session.open", "sdf.session.close":
	default:
		return rec
	}
	if *rec.Name == "sdf.session" {
		switch sessionEdge(rec.Attributes) {
		case "open":
			rec.Name = record.Str("sdf.session.open")
		case "close":
			rec.Name = record.Str("sdf.session.close")
		}
	}
	if stamped := unixNanoAttr(rec.Attributes, "event_time_unix_nano"); stamped != nil {
		rec.EventTime = clampEventTime(stamped)
	}
	if rec.Name != nil && (*rec.Name == "sdf.session.open" || *rec.Name == "sdf.session.close") {
		now := time.Now().UnixNano()
		rec.TimeUnixNano = &now
	}
	return rec
}

// acceptSessionLog applies the same rules as POST /v1/sessions to an OTLP
// sdf.session log. A bad tool or a missing session id drops the log. A cwd
// that is too long or contains a NUL or a newline is dropped, and the log
// is kept. Other logs are unchanged.
func acceptSessionLog(rec record.Record) (record.Record, bool) {
	name := ""
	if rec.Name != nil {
		name = *rec.Name
	}
	if name != "sdf.session" && name != "sdf.session.open" && name != "sdf.session.close" {
		return rec, true
	}
	if name != "sdf.session.open" && name != "sdf.session.close" {
		return rec, false
	}
	tool := ""
	if rec.ServiceName != nil {
		tool = *rec.ServiceName
	}
	switch tool {
	case "claude-code", "codex", "pi", "grok", "grok-cli":
	default:
		return rec, false
	}
	if rec.SessionID == nil || strings.TrimSpace(*rec.SessionID) == "" {
		return rec, false
	}
	if rec.Attributes != nil {
		if cwd, ok := rec.Attributes["sdf.session.cwd"].(string); ok {
			if len(cwd) > 4096 || strings.ContainsAny(cwd, "\x00\n\r") {
				delete(rec.Attributes, "sdf.session.cwd")
			}
		}
	}
	return rec, true
}

func sessionEdge(attrs map[string]any) string {
	if attrs == nil {
		return ""
	}
	for _, key := range []string{"sdf.session.edge", "edge"} {
		if s := record.OTLPText(attrs[key]); s != nil {
			switch strings.ToLower(strings.TrimSpace(*s)) {
			case "open", "close":
				return strings.ToLower(strings.TrimSpace(*s))
			}
		}
	}
	return ""
}

func unixNanoAttr(attrs map[string]any, key string) *int64 {
	if attrs == nil {
		return nil
	}
	v, ok := attrs[key]
	if !ok || v == nil {
		return nil
	}
	var n int64
	switch t := v.(type) {
	case int64:
		n = t
	case int:
		n = int64(t)
	case float64:
		if t <= 0 || t > float64(math.MaxInt64) {
			return nil
		}
		n = int64(t)
	case json.Number:
		parsed, err := t.Int64()
		if err != nil {
			return nil
		}
		n = parsed
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		if err != nil || parsed <= 0 {
			return nil
		}
		n = parsed
	default:
		return nil
	}
	if n <= 0 {
		return nil
	}
	return &n
}

func spanStatus(span *tracepb.Span) (string, *string) {
	st := span.GetStatus()
	if st == nil {
		return "UNSET", nil
	}
	code := "UNSET"
	switch st.GetCode() {
	case tracepb.Status_STATUS_CODE_OK:
		code = "OK"
	case tracepb.Status_STATUS_CODE_ERROR:
		code = "ERROR"
	}
	if st.GetMessage() == "" {
		return code, nil
	}
	return code, record.Str(st.GetMessage())
}

func attributesOf(items []*commonpb.KeyValue) map[string]any {
	parsed := map[string]any{}
	for _, item := range items {
		if item == nil || item.Key == "" {
			continue
		}
		parsed[item.Key] = anyValue(item.GetValue())
	}
	return parsed
}

func anyValue(v *commonpb.AnyValue) any {
	if v == nil || v.Value == nil {
		return nil
	}
	switch t := v.Value.(type) {
	case *commonpb.AnyValue_StringValue:
		return t.StringValue
	case *commonpb.AnyValue_IntValue:
		return t.IntValue
	case *commonpb.AnyValue_DoubleValue:
		return t.DoubleValue
	case *commonpb.AnyValue_BoolValue:
		return t.BoolValue
	case *commonpb.AnyValue_ArrayValue:
		values := t.ArrayValue.GetValues()
		out := make([]any, 0, len(values))
		for _, item := range values {
			out = append(out, anyValue(item))
		}
		return out
	case *commonpb.AnyValue_KvlistValue:
		return attributesOf(t.KvlistValue.GetValues())
	case *commonpb.AnyValue_BytesValue:
		if len(t.BytesValue) == 0 {
			return ""
		}
		return base64.StdEncoding.EncodeToString(t.BytesValue)
	default:
		return nil
	}
}

func bodyText(v *commonpb.AnyValue) *string {
	parsed := anyValue(v)
	if parsed == nil {
		return nil
	}
	if s, ok := parsed.(string); ok {
		return record.Str(s)
	}
	return record.Str(pythonStr(parsed))
}

func eventName(body *string, attributes, resource map[string]any, eventField string) *string {
	// OTEL LogRecord.event_name (JSON eventName) is a first-class field.
	// A live Grok Build 1.0.92 session on 2026-11-23 exported logs with an
	// empty body and no event.name attribute; the event id belongs here.
	// 2.0.13 (Cursor login) still attributed grok_code.* events this way.
	field := emptyAsNil(eventField)
	attr := record.OTLPText(attributes["event.name"])
	if body != nil && (strings.HasPrefix(*body, "claude_code.") || strings.HasPrefix(*body, "codex.") || strings.HasPrefix(*body, "grok_code.")) {
		return body
	}
	if field != nil && (strings.HasPrefix(*field, "claude_code.") || strings.HasPrefix(*field, "codex.") || strings.HasPrefix(*field, "grok_code.")) {
		return field
	}
	if attr != nil && (strings.HasPrefix(*attr, "claude_code.") || strings.HasPrefix(*attr, "codex.") || strings.HasPrefix(*attr, "grok_code.")) {
		return attr
	}
	service := ""
	if s := record.OTLPText(resource["service.name"]); s != nil {
		service = *s
	}
	if name := prefixAgentEvent(service, field); name != nil {
		return name
	}
	if name := prefixAgentEvent(service, attr); name != nil {
		return name
	}
	if field != nil {
		return field
	}
	if attr != nil {
		return attr
	}
	return body
}

func prefixAgentEvent(service string, raw *string) *string {
	if raw == nil || strings.Contains(*raw, ".") {
		return nil
	}
	if strings.HasPrefix(service, "claude-code") {
		return record.Str("claude_code." + *raw)
	}
	if grokService(service) {
		return record.Str("grok_code." + *raw)
	}
	return nil
}

func sessionID(sources ...map[string]any) *string {
	if id := firstSessionKey(sessionKeys, sources...); id != nil {
		return id
	}
	return firstSessionKey([]string{sessionIDAlias}, sources...)
}

func firstSessionKey(keys []string, sources ...map[string]any) *string {
	for _, source := range sources {
		if source == nil {
			continue
		}
		for _, key := range keys {
			if text := record.OTLPText(source[key]); text != nil {
				return text
			}
		}
	}
	return nil
}

func numberPoint(point *metricspb.NumberDataPoint) *float64 {
	switch point.GetValue().(type) {
	case *metricspb.NumberDataPoint_AsInt:
		v := float64(point.GetAsInt())
		return &v
	case *metricspb.NumberDataPoint_AsDouble:
		v := point.GetAsDouble()
		return &v
	default:
		return nil
	}
}

func temporality(v metricspb.AggregationTemporality) string {
	switch v {
	case metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA:
		return "delta"
	case metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE:
		return "cumulative"
	default:
		text := strings.ToUpper(v.String())
		if strings.Contains(text, "DELTA") || text == "1" {
			return "delta"
		}
		if strings.Contains(text, "CUMULATIVE") || text == "2" {
			return "cumulative"
		}
		return "unspecified"
	}
}

// nano treats 0 as missing. Proto3 scalar timestamps have no presence bit,
// and MessageToDict omits the default, which the Python decoder reads as None.
// A value above math.MaxInt64 does not fit the int64 column. Wrapping it to a
// negative time would invent a duration, so it is missing too.
func nano(v uint64) *int64 {
	if v == 0 || v > math.MaxInt64 {
		return nil
	}
	n := int64(v)
	return &n
}

func emptyAsNil(s string) *string {
	if s == "" {
		return nil
	}
	return record.Str(s)
}

// otelID normalizes an OTLP trace or span id to the string the Python
// receiver stores. See the package comment.
func otelID(raw []byte) *string {
	if len(raw) == 0 {
		return nil
	}
	text := base64.StdEncoding.EncodeToString(raw)
	if (len(text) == 16 || len(text) == 32) && isHex(text) {
		return record.Str(strings.ToLower(text))
	}
	decoded, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(decoded) == 0 {
		return nil
	}
	return record.Str(hex.EncodeToString(decoded))
}

func isHex(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// pythonStr approximates Python's str() for a non-string log body.
func pythonStr(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case bool:
		if t {
			return "True"
		}
		return "False"
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case []any:
		parts := make([]string, len(t))
		for i, item := range t {
			parts[i] = pythonRepr(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = pythonRepr(k) + ": " + pythonRepr(t[k])
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case nil:
		return "None"
	default:
		return fmt.Sprint(t)
	}
}

func pythonRepr(v any) string {
	s, ok := v.(string)
	if ok {
		return "'" + strings.ReplaceAll(s, "'", "\\'") + "'"
	}
	if v == nil {
		return "None"
	}
	return pythonStr(v)
}
