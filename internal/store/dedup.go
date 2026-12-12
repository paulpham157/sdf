package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/paulpham157/sdf/internal/record"
)

// DedupKey is the idempotency key for rec.
//
// A span with both a trace id and a span id uses trace_id:span_id. A log or
// a metric uses the sdf.event_id attribute when that attribute is a non-empty
// string. Anything else, including a span that has no ids, is a SHA-256 of
// the record's identifying fields. Server-assigned fields (the row id and
// received_at) are not part of the hash, so a replay of the same export
// produces the same key. The empty string means no key: the row is stored
// with NULL and is not covered by the unique index.
func DedupKey(rec record.Record) string {
	if rec.Signal == "traces" {
		if key := spanDedupKey(rec); key != "" {
			return key
		}
	}
	if id := eventID(rec.Attributes); id != "" {
		return id
	}
	sum, err := identityHash(rec)
	if err != nil {
		return ""
	}
	return sum
}

func spanDedupKey(rec record.Record) string {
	if rec.TraceID == nil || rec.SpanID == nil {
		return ""
	}
	trace := strings.TrimSpace(*rec.TraceID)
	span := strings.TrimSpace(*rec.SpanID)
	if trace == "" || span == "" {
		return ""
	}
	return trace + ":" + span
}

func eventID(attrs map[string]any) string {
	if attrs == nil {
		return ""
	}
	v, ok := attrs["sdf.event_id"]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return strings.TrimSpace(t.String())
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return ""
	}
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
