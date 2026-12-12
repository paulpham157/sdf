package otlp

import "testing"

func TestDecodeSDFSessionLogUsesClientStampAndEventID(t *testing.T) {
	body := []byte(`{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"claude-code"}}]},"scopeLogs":[{"logRecords":[{"timeUnixNano":"5000","eventName":"sdf.session","attributes":[{"key":"session.id","value":{"stringValue":"sess-otlp"}},{"key":"sdf.session.edge","value":{"stringValue":"open"}},{"key":"sdf.event_id","value":{"stringValue":"evt-session-1"}},{"key":"event_time_unix_nano","value":{"intValue":"1700000000000000001"}}]}]}]}]}`)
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
	if rec.EventTime == nil || *rec.EventTime != 1700000000000000001 {
		t.Fatalf("event_time %v", rec.EventTime)
	}
	if rec.TimeUnixNano == nil || *rec.TimeUnixNano != *rec.EventTime {
		t.Fatalf("window %v", rec.TimeUnixNano)
	}
	if rec.Attributes["sdf.event_id"] != "evt-session-1" {
		t.Fatalf("attrs %v", rec.Attributes)
	}
}

func TestDecodeSDFSessionCloseAndPlainLogEventTime(t *testing.T) {
	closeBody := []byte(`{"resourceLogs":[{"scopeLogs":[{"logRecords":[{"timeUnixNano":"9","eventName":"sdf.session","attributes":[{"key":"edge","value":{"stringValue":"close"}},{"key":"session.id","value":{"stringValue":"s"}}]}]}]}]}`)
	recs, err := Decode("logs", closeBody, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	if recs[0].Name == nil || *recs[0].Name != "sdf.session.close" || recs[0].EventTime == nil || *recs[0].EventTime != 9 {
		t.Fatalf("%+v", recs[0])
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
