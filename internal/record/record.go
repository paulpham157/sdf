// Package record is one stored span, metric point, or log record.
package record

// Record is a flattened OTLP span, metric point, or log record.
// Optional fields are nil when the telemetry did not carry them.
// Attribute and resource values are strings, bools, int64s, float64s,
// []any, or map[string]any, matching the Python decoder's JSON types.
type Record struct {
	ID                int64
	Signal            string
	ServiceName       *string
	SessionID         *string
	Name              *string
	StartUnixNano     *int64
	EndUnixNano       *int64
	TimeUnixNano      *int64
	Value             *float64
	MetricUnit        *string
	MetricTemporality *string
	MetricKind        *string
	Attributes        map[string]any
	Resource          map[string]any
	Body              *string
	TraceID           *string
	SpanID            *string
	ParentSpanID      *string
	// StatusCode is UNSET, OK, or ERROR for a span. Empty means the row is
	// not a span. A missing column in an older database is UNSET.
	StatusCode    string
	StatusMessage *string
	// DedupKey is the idempotency key for this row. Nil when the row was
	// stored before the column existed, or when no key could be derived.
	// A nil key is not unique: several such rows may coexist.
	DedupKey *string
	// EventTime is the client timestamp in Unix nanoseconds, when the
	// export carried one. It is independent of the server received_at.
	// Nil when the client did not stamp a time.
	EventTime *int64
}

// WithSession returns a copy tagged with sessionID. Maps are shared.
func (r Record) WithSession(sessionID string) Record {
	r.SessionID = &sessionID
	return r
}
