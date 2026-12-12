package server_test

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/summary"
)

func TestOTLPSessionLogIsIdempotentAndOpensTheSummary(t *testing.T) {
	base, db := start(t)
	stamp := time.Now().Add(-time.Hour).UnixNano()
	body := `{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"claude-code"}}]},"scopeLogs":[{"logRecords":[{"timeUnixNano":"5000","eventName":"sdf.session","attributes":[{"key":"session.id","value":{"stringValue":"sess-otlp"}},{"key":"sdf.session.edge","value":{"stringValue":"open"}},{"key":"sdf.event_id","value":{"stringValue":"evt-session-1"}},{"key":"event_time_unix_nano","value":{"intValue":"` + strconv.FormatInt(stamp, 10) + `"}}]}]}]}]}`
	for i := 0; i < 2; i++ {
		resp, err := http.Post(base+"/v1/logs", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("post %d: %d %s", i, resp.StatusCode, got)
		}
	}
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("%d rows", len(rows))
	}
	row := rows[0]
	if deref(row.Name) != "sdf.session.open" || deref(row.SessionID) != "sess-otlp" {
		t.Fatalf("%+v", row)
	}
	if row.EventTime == nil || *row.EventTime != stamp || row.TimeUnixNano == nil || *row.TimeUnixNano == stamp {
		t.Fatalf("times event=%v window=%v", row.EventTime, row.TimeUnixNano)
	}
	if row.DedupKey == nil || *row.DedupKey != "evt:logs:claude-code:sess-otlp:evt-session-1" {
		t.Fatalf("dedup %v", row.DedupKey)
	}
	report := summary.Summarize(rows, false)
	if len(report.Sessions) != 1 || report.Sessions[0].SessionID != "sess-otlp" {
		t.Fatalf("%+v", report.Sessions)
	}
}

func TestSessionEndpointDoesNotStoreClientEventTime(t *testing.T) {
	base, db := start(t)
	resp, err := http.Post(base+"/v1/sessions", "application/json", strings.NewReader(`{"tool":"claude-code","session_id":"sess-http","edge":"open"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("%d", resp.StatusCode)
	}
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || deref(rows[0].Name) != "sdf.session.open" || rows[0].EventTime != nil {
		t.Fatalf("%+v", rows)
	}
}
