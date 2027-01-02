package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/otlp"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/server"
	"github.com/paulpham157/sdf/internal/store"
)

func sessionText(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// assertSessionLog decodes one posted OTLP/JSON body and checks that it
// holds a single session log with that name, tool, and session id.
func assertSessionLog(t *testing.T, body, name, tool, id string) record.Record {
	t.Helper()
	if strings.Contains(body, hookEmitFixtureSecret) {
		t.Fatal("posted session log still contains the fixture secret")
	}
	recs, err := otlp.Decode("logs", []byte(body), "application/json")
	if err != nil || len(recs) != 1 {
		t.Fatalf("want one OTLP/JSON sdf.session log, got %d (%v): %s", len(recs), err, body)
	}
	rec := recs[0]
	if sessionText(rec.Name) != name || sessionText(rec.ServiceName) != tool || sessionText(rec.SessionID) != id {
		t.Fatalf("session log name=%q tool=%q id=%q; want %q %q %q", sessionText(rec.Name), sessionText(rec.ServiceName), sessionText(rec.SessionID), name, tool, id)
	}
	return rec
}

type sessionCapture struct {
	mu     sync.Mutex
	status int
	paths  []string
	bodies []string
	url    string
}

func startSessionCapture(t *testing.T, status int) *sessionCapture {
	t.Helper()
	c := &sessionCapture{status: status}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.paths = append(c.paths, r.URL.Path)
		c.bodies = append(c.bodies, string(b))
		status := c.status
		c.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	c.url = srv.URL
	return c
}

func (c *sessionCapture) last(t *testing.T) (string, string) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.bodies) == 0 {
		t.Fatal("receiver got no session post")
	}
	return c.paths[len(c.paths)-1], c.bodies[len(c.bodies)-1]
}

func emitSession(t *testing.T, target, body string) {
	t.Helper()
	withEmitStdin(t, body)
	if code := cmdHookEmit([]string{"session", "--url", target}, io.Discard, io.Discard); code != 0 {
		t.Fatalf("sdf hook emit session exited %d", code)
	}
}

// sessionWireStamp finds event_time_unix_nano on the wire, as an OTLP
// attribute or as a field of the log record.
func sessionWireStamp(v any) (int64, bool) {
	num := func(v any) (int64, bool) {
		if m, ok := v.(map[string]any); ok {
			for _, inner := range m {
				v = inner
			}
		}
		n, err := strconv.ParseInt(fmt.Sprint(v), 10, 64)
		return n, err == nil
	}
	switch t := v.(type) {
	case map[string]any:
		if t["key"] == "event_time_unix_nano" {
			return num(t["value"])
		}
		if raw, ok := t["event_time_unix_nano"]; ok {
			return num(raw)
		}
		for _, child := range t {
			if n, ok := sessionWireStamp(child); ok {
				return n, true
			}
		}
	case []any:
		for _, child := range t {
			if n, ok := sessionWireStamp(child); ok {
				return n, true
			}
		}
	}
	return 0, false
}

func sessionEventID(t *testing.T, rec record.Record) string {
	t.Helper()
	if !strings.HasPrefix(store.DedupKey(rec), "evt:") {
		t.Fatalf("session log has no usable sdf.event_id: %v", rec.Attributes)
	}
	return fmt.Sprint(rec.Attributes["sdf.event_id"])
}

func TestHookSessionLogIsOTLP(t *testing.T) {
	for _, path := range []string{"/v1/logs", "/v1/sessions"} {
		t.Run(path, func(t *testing.T) {
			pinHookEmitHome(t, t.TempDir())
			c := startSessionCapture(t, 200)
			before := time.Now().Add(-time.Minute).UnixNano()
			emitSession(t, c.url+path, `{"tool":"claude-code","session_id":"sess-wire","edge":"open","reason":"startup"}`)
			after := time.Now().Add(time.Minute).UnixNano()
			got, body := c.last(t)
			if got != "/v1/logs" {
				t.Fatalf("--url %s posted to %s, want /v1/logs", path, got)
			}
			if !strings.Contains(body, `"sdf.session`) {
				t.Fatalf("posted body names no sdf.session log: %s", body)
			}
			rec := assertSessionLog(t, body, "sdf.session.open", "claude-code", "sess-wire")
			dec := json.NewDecoder(strings.NewReader(body))
			dec.UseNumber()
			var doc any
			if err := dec.Decode(&doc); err != nil {
				t.Fatal(err)
			}
			stamp, ok := sessionWireStamp(doc)
			if !ok || stamp < before || stamp > after {
				t.Fatalf("event_time_unix_nano = %d (present %v), want the emit time: %s", stamp, ok, body)
			}
			sessionEventID(t, rec)
		})
	}
}

// TestHookSessionLogEventIDIsDeterministic: the id is fixed when the
// event is emitted, so a spooled log keeps it on replay, and distinct
// events get distinct ids.
func TestHookSessionLogEventIDIsDeterministic(t *testing.T) {
	home := t.TempDir()
	pinHookEmitHome(t, home)
	c := startSessionCapture(t, 503)
	open := `{"tool":"codex","session_id":"sess-id","edge":"open","reason":"startup"}`
	emitSession(t, c.url+"/v1/sessions", open)
	files := spoolFiles(t, home)
	if len(files) != 1 {
		t.Fatalf("spool holds %d files, want 1", len(files))
	}
	spooled := assertSessionLog(t, string(readSpool(t, files[0])), "sdf.session.open", "codex", "sess-id")
	id := sessionEventID(t, spooled)

	c.mu.Lock()
	c.status, c.paths, c.bodies = 200, nil, nil
	c.mu.Unlock()
	emitSession(t, c.url+"/v1/sessions", `{"tool":"codex","session_id":"sess-id","edge":"close","reason":"exit"}`)
	c.mu.Lock()
	bodies := append([]string(nil), c.bodies...)
	c.mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("got %d posts, want the replay and the new log", len(bodies))
	}
	replayed := assertSessionLog(t, bodies[0], "sdf.session.open", "codex", "sess-id")
	if got := sessionEventID(t, replayed); got != id {
		t.Fatalf("replayed sdf.event_id %q, want %q", got, id)
	}
	closed := assertSessionLog(t, bodies[1], "sdf.session.close", "codex", "sess-id")
	if sessionEventID(t, closed) == id {
		t.Fatal("open and close share one sdf.event_id")
	}
}

func TestHookSessionLogIsStoredLikeTheSessionEndpoint(t *testing.T) {
	pinHookEmitHome(t, t.TempDir())
	db, err := store.Open(filepath.Join(t.TempDir(), "telemetry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	srv := &server.Server{Host: "127.0.0.1", HTTPPort: 0, Store: db, Quiet: true}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Shutdown() })
	base := "http://" + srv.HTTPAddress()

	event := func(id string) string {
		return `{"tool":"grok","session_id":"` + id + `","edge":"open","reason":"startup","cwd":"/srv/work/repo"}`
	}
	post := func(path, body string) {
		t.Helper()
		resp, err := http.Post(base+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("POST %s: %d %s", path, resp.StatusCode, b)
		}
	}
	post("/v1/sessions", event("sess-legacy"))

	c := startSessionCapture(t, 200)
	emitSession(t, c.url+"/v1/sessions", event("sess-otlp"))
	path, body := c.last(t)
	if path != "/v1/logs" {
		t.Fatalf("session emit posted to %s, want /v1/logs", path)
	}
	post(path, body)
	post(path, body)

	rows, err := db.Load()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string][]record.Record{}
	for _, r := range rows {
		byID[sessionText(r.SessionID)] = append(byID[sessionText(r.SessionID)], r)
	}
	if len(byID["sess-legacy"]) != 1 {
		t.Fatalf("/v1/sessions stored %d rows, want 1", len(byID["sess-legacy"]))
	}
	if len(byID["sess-otlp"]) != 1 {
		t.Fatalf("emitted log and its replay stored %d rows, want 1", len(byID["sess-otlp"]))
	}
	want, got := byID["sess-legacy"][0], byID["sess-otlp"][0]
	if sessionText(got.Name) != sessionText(want.Name) || sessionText(got.ServiceName) != sessionText(want.ServiceName) {
		t.Fatalf("stored %q/%q, want %q/%q", sessionText(got.Name), sessionText(got.ServiceName), sessionText(want.Name), sessionText(want.ServiceName))
	}
	if got.Attributes["session.id"] != "sess-otlp" {
		t.Errorf("session.id = %v", got.Attributes["session.id"])
	}
	for _, key := range []string{"sdf.session.reason", "sdf.session.cwd"} {
		if got.Attributes[key] != want.Attributes[key] {
			t.Errorf("%s = %v, want %v", key, got.Attributes[key], want.Attributes[key])
		}
	}
}
