package server_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestSessionEventIsStoredAsALog(t *testing.T) {
	base, db := start(t)
	body := `{"tool":"claude-code","session_id":"sess-1","edge":"open","reason":"startup"}`
	resp, err := http.Post(base+"/v1/sessions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(got) != "{}" {
		t.Fatalf("%d %s", resp.StatusCode, got)
	}
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("%d rows", len(rows))
	}
	row := rows[0]
	if row.Signal != "logs" || deref(row.Name) != "sdf.session.open" || deref(row.SessionID) != "sess-1" || deref(row.ServiceName) != "claude-code" {
		t.Fatalf("%+v", row)
	}
	if row.TimeUnixNano == nil || row.Attributes["sdf.session.reason"] != "startup" {
		t.Fatalf("%+v", row)
	}
	grokBody := `{"tool":"grok","session_id":"grok-1","edge":"close"}`
	resp, err = http.Post(base+"/v1/sessions", "application/json", strings.NewReader(grokBody))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("grok %d", resp.StatusCode)
	}
	alias := `{"tool":"grok-cli","session_id":"grok-old","edge":"close"}`
	resp, err = http.Post(base+"/v1/sessions", "application/json", strings.NewReader(alias))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("grok-cli alias %d", resp.StatusCode)
	}
}

func TestSessionEventRejectsABadPayloadAndStoresNothing(t *testing.T) {
	base, db := start(t)
	for _, body := range []string{
		`{"tool":"claude-code","session_id":"sess-1"}`,
		`{"tool":"nope","session_id":"sess-1","edge":"open"}`,
		`{"tool":"pi","session_id":"  ","edge":"close"}`,
		`not json`,
	} {
		resp, err := http.Post(base+"/v1/sessions", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Fatalf("%q got %d", body, resp.StatusCode)
		}
	}
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("stored %d", len(rows))
	}
}

func TestSessionEventAcceptsGrok(t *testing.T) {
	base, db := start(t)
	body := `{"tool":"grok","session_id":"0199a1b2-c3d4","edge":"close","reason":"exit"}`
	resp, err := http.Post(base+"/v1/sessions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("got %d", resp.StatusCode)
	}
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || deref(rows[0].Name) != "sdf.session.close" || deref(rows[0].ServiceName) != "grok" || rows[0].Attributes["sdf.session.reason"] != "exit" {
		t.Fatalf("%+v", rows)
	}
}

func TestSessionEventKeepsGrokCLIToolAsStored(t *testing.T) {
	base, db := start(t)
	body := `{"tool":"grok-cli","session_id":"0199a1b2-c3d4","edge":"close","reason":"exit"}`
	resp, err := http.Post(base+"/v1/sessions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("got %d", resp.StatusCode)
	}
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || deref(rows[0].ServiceName) != "grok-cli" || rows[0].Resource["service.name"] != "grok-cli" {
		t.Fatalf("stored tool was rewritten: %+v", rows)
	}
}

func TestSessionEventStoresTheHookWorkingDirectory(t *testing.T) {
	base, db := start(t)
	body := `{"tool":"grok","session_id":"g1","edge":"open","reason":"startup","cwd":"/tmp/my repo/it's \"q\""}`
	resp, err := http.Post(base+"/v1/sessions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("got %d", resp.StatusCode)
	}
	bad := `{"tool":"grok","session_id":"g1","edge":"open","cwd":"/a\nb"}`
	resp, err = http.Post(base+"/v1/sessions", "application/json", strings.NewReader(bad))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("multi-line cwd got %d", resp.StatusCode)
	}
	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Attributes["sdf.session.cwd"] != `/tmp/my repo/it's "q"` {
		t.Fatalf("%+v", rows)
	}
}
