package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/paulpham157/sdf/internal/record"
)

// maxEventIDLen is the longest sdf.event_id that becomes an evt key.
// A longer value, or one that is not printable ASCII, is ignored.
const maxEventIDLen = 128

// DedupKey is the idempotency key for rec.
//
// A span with both a trace id and a span id uses
// span:<lower(trace)>:<lower(span)>. A log or a metric uses
// evt:<signal>:<service>:<session>:<id> when sdf.event_id is at most 128
// printable ASCII characters. Anything else is h:<sha256> of the record's
// identifying fields, except a log or a metric that has no client
// timestamp: that key is empty, so a repeated delivery is stored rather
// than dropped. Server-assigned fields (the row id and received_at) are
// not part of the hash. The empty string means no key: the row is stored
// with NULL and is not covered by the unique index.
func DedupKey(rec record.Record) string {
	if rec.Signal == "traces" {
		if key := spanDedupKey(rec); key != "" {
			return key
		}
	}
	if id := eventID(rec.Attributes); id != "" {
		return eventDedupKey(rec, id)
	}
	if (rec.Signal == "logs" || rec.Signal == "metrics") && !hasClientTimestamp(rec) {
		return ""
	}
	sum, err := identityHash(rec)
	if err != nil {
		return ""
	}
	return "h:" + sum
}

func spanDedupKey(rec record.Record) string {
	if rec.TraceID == nil || rec.SpanID == nil {
		return ""
	}
	trace := strings.ToLower(strings.TrimSpace(*rec.TraceID))
	span := strings.ToLower(strings.TrimSpace(*rec.SpanID))
	if trace == "" || span == "" {
		return ""
	}
	return "span:" + trace + ":" + span
}

func eventDedupKey(rec record.Record, id string) string {
	service := ""
	if rec.ServiceName != nil {
		service = *rec.ServiceName
	}
	session := ""
	if rec.SessionID != nil {
		session = *rec.SessionID
	}
	return "evt:" + rec.Signal + ":" + service + ":" + session + ":" + id
}

func eventID(attrs map[string]any) string {
	if attrs == nil {
		return ""
	}
	v, ok := attrs["sdf.event_id"]
	if !ok || v == nil {
		return ""
	}
	var id string
	switch t := v.(type) {
	case string:
		id = strings.TrimSpace(t)
	case json.Number:
		id = strings.TrimSpace(t.String())
	case int:
		id = strconv.Itoa(t)
	case int64:
		id = strconv.FormatInt(t, 10)
	case float64:
		id = strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return ""
	}
	if !printableEventID(id) {
		return ""
	}
	return id
}

func printableEventID(id string) bool {
	if id == "" || len(id) > maxEventIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 0x20 || id[i] > 0x7e {
			return false
		}
	}
	return true
}

// hasClientTimestamp reports a time the exporter sent. A log or a metric
// with none of these leaves dedup_key NULL.
func hasClientTimestamp(rec record.Record) bool {
	return rec.TimeUnixNano != nil || rec.EventTime != nil || rec.StartUnixNano != nil || rec.EndUnixNano != nil
}

// identityHash is a canonical hash of the fields that identify a record.
// Map keys are sorted by encoding/json. received_at and the row id are absent.
func identityHash(rec record.Record) (string, error) {
	attrs, err := marshalSorted(rec.Attributes)
	if err != nil {
		return "", err
	}
	res, err := marshalSorted(rec.Resource)
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(struct {
		Signal        string          `json:"signal"`
		Service       *string         `json:"service_name,omitempty"`
		Session       *string         `json:"session_id,omitempty"`
		Name          *string         `json:"name,omitempty"`
		Start         *int64          `json:"start_unix_nano,omitempty"`
		End           *int64          `json:"end_unix_nano,omitempty"`
		When          *int64          `json:"time_unix_nano,omitempty"`
		EventTime     *int64          `json:"event_time,omitempty"`
		Value         *float64        `json:"value,omitempty"`
		Unit          *string         `json:"metric_unit,omitempty"`
		Temporality   *string         `json:"metric_temporality,omitempty"`
		Kind          *string         `json:"metric_kind,omitempty"`
		Attributes    json.RawMessage `json:"attributes"`
		Resource      json.RawMessage `json:"resource"`
		Body          *string         `json:"body,omitempty"`
		Trace         *string         `json:"trace_id,omitempty"`
		Span          *string         `json:"span_id,omitempty"`
		Parent        *string         `json:"parent_span_id,omitempty"`
		StatusCode    string          `json:"status_code,omitempty"`
		StatusMessage *string         `json:"status_message,omitempty"`
	}{
		Signal: rec.Signal, Service: rec.ServiceName, Session: rec.SessionID, Name: rec.Name,
		Start: rec.StartUnixNano, End: rec.EndUnixNano, When: rec.TimeUnixNano, EventTime: rec.EventTime,
		Value: rec.Value, Unit: rec.MetricUnit, Temporality: rec.MetricTemporality, Kind: rec.MetricKind,
		Attributes: attrs, Resource: res, Body: rec.Body,
		Trace: rec.TraceID, Span: rec.SpanID, Parent: rec.ParentSpanID,
		StatusCode: rec.StatusCode, StatusMessage: rec.StatusMessage,
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}
