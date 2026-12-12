package otlp

import (
	"strconv"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/store"
)

func TestDecodeSDFSessionLogUsesClientStampAndEventID(t *testing.T) {
	stamp := time.Now().Add(-time.Hour).UnixNano()
	body := []byte(`{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"claude-code"}}]},"scopeLogs":[{"logRecords":[{"timeUnixNano":"5000","eventName":"sdf.session","attributes":[{"key":"session.id","value":{"stringValue":"sess-otlp"}},{"key":"sdf.session.edge","value":{"stringValue":"open"}},{"key":"sdf.event_id","value":{"stringValue":"evt-session-1"}},{"key":"event_time_unix_nano","value":{"intValue":"` + strconv.FormatInt(stamp, 10) + `"}}]}]}]}]}`)
	recs, err := Decode("logs", body, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 {
		t.Fatalf("%d records", len(recs))
	}
	rec := recs[0]
	if rec.Name == nil || *rec.Name != "sdf.session.open" {
		t.Fatalf("name %v", rec.Name)
	}
	if rec.SessionID == nil || *rec.SessionID != "sess-otlp" {
		t.Fatalf("session %v", rec.SessionID)
	}
	if rec.EventTime == nil || *rec.EventTime != stamp {
		t.Fatalf("event_time %v", rec.EventTime)
	}
	if rec.TimeUnixNano == nil || *rec.TimeUnixNano == stamp {
		t.Fatalf("window used the client stamp %v", rec.TimeUnixNano)
	}
	delta := *rec.TimeUnixNano - time.Now().UnixNano()
	if delta < 0 {
		delta = -delta
	}
	if delta > int64(time.Minute) {
		t.Fatalf("window %d is not the collector clock", *rec.TimeUnixNano)
	}
	if rec.Attributes["sdf.event_id"] != "evt-session-1" {
		t.Fatalf("attrs %v", rec.Attributes)
	}
	if got := store.DedupKey(rec); got != "evt:logs:claude-code:sess-otlp:evt-session-1" {
		t.Fatalf("dedup %q", got)
	}
}

func TestDecodeSDFSessionDropsAStampOutsideTheWindow(t *testing.T) {
	body := []byte(`{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"claude-code"}}]},"scopeLogs":[{"logRecords":[{"timeUnixNano":"5000","eventName":"sdf.session","attributes":[{"key":"session.id","value":{"stringValue":"sess-otlp"}},{"key":"sdf.session.edge","value":{"stringValue":"open"}},{"key":"event_time_unix_nano","value":{"intValue":"1700000000000000001"}}]}]}]}]}`)
	recs, err := Decode("logs", body, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].EventTime != nil {
		t.Fatalf("%+v", recs)
	}
	if recs[0].TimeUnixNano == nil || *recs[0].TimeUnixNano == 1700000000000000001 {
		t.Fatalf("window %v", recs[0].TimeUnixNano)
	}
}

func TestDecodeSDFSessionCloseAndPlainLogEventTime(t *testing.T) {
	closeBody := []byte(`{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"codex"}}]},"scopeLogs":[{"logRecords":[{"timeUnixNano":"9","eventName":"sdf.session","attributes":[{"key":"edge","value":{"stringValue":"close"}},{"key":"session.id","value":{"stringValue":"s"}}]}]}]}]}`)
	recs, err := Decode("logs", closeBody, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].Name == nil || *recs[0].Name != "sdf.session.close" || recs[0].EventTime == nil || *recs[0].EventTime != 9 {
		t.Fatalf("%+v", recs)
	}
	if recs[0].TimeUnixNano == nil || *recs[0].TimeUnixNano == 9 {
		t.Fatalf("close window %v", recs[0].TimeUnixNano)
	}
	logBody := []byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"timeUnixNano":"11","body":{"stringValue":"note"}}]}]}]}`)
	recs, err = Decode("logs", logBody, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	if recs[0].EventTime == nil || *recs[0].EventTime != 11 || recs[0].TimeUnixNano == nil || *recs[0].TimeUnixNano != 11 {
		t.Fatalf("%+v", recs[0])
	}
}

func TestDecodeSDFSessionDropsInvalidToolAndCwd(t *testing.T) {
	badTool := []byte(`{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"not-a-tool"}}]},"scopeLogs":[{"logRecords":[{"eventName":"sdf.session","attributes":[{"key":"session.id","value":{"stringValue":"s"}},{"key":"sdf.session.edge","value":{"stringValue":"open"}}]}]}]}]}`)
	recs, err := Decode("logs", badTool, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 0 {
		t.Fatalf("kept invalid tool %+v", recs)
	}
	cwd := []byte(`{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"pi"}}]},"scopeLogs":[{"logRecords":[{"eventName":"sdf.session.open","attributes":[{"key":"session.id","value":{"stringValue":"s"}},{"key":"sdf.session.cwd","value":{"stringValue":"has\nnewline"}}]}]}]}]}`)
	recs, err = Decode("logs", cwd, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 {
		t.Fatalf("%d records", len(recs))
	}
	if _, ok := recs[0].Attributes["sdf.session.cwd"]; ok {
		t.Fatalf("kept cwd %v", recs[0].Attributes)
	}
}

func TestDecodeLogFallsBackToObservedTime(t *testing.T) {
	body := []byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"observedTimeUnixNano":"42","body":{"stringValue":"note"}}]}]}]}`)
	recs, err := Decode("logs", body, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].EventTime == nil || *recs[0].EventTime != 42 {
		t.Fatalf("%+v", recs)
	}
	if store.DedupKey(recs[0]) == "" {
		t.Fatal("observed time produced no dedup key")
	}
	none := []byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"body":{"stringValue":"note"}}]}]}]}`)
	recs, err = Decode("logs", none, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	if store.DedupKey(recs[0]) != "" {
		t.Fatalf("timestamp-less key %q", store.DedupKey(recs[0]))
	}
}

func TestDecodeSpanEventTimeIsStart(t *testing.T) {
	body := []byte(`{"resourceSpans":[{"scopeSpans":[{"spans":[{"traceId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","spanId":"bbbbbbbbbbbbbbbb","name":"work","startTimeUnixNano":"20","endTimeUnixNano":"30"}]}]}]}`)
	recs, err := Decode("traces", body, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	if recs[0].EventTime == nil || *recs[0].EventTime != 20 {
		t.Fatalf("event_time %v", recs[0].EventTime)
	}
}
