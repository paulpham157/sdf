//go:build !windows

package forwarder

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
)

type upload struct {
	signal, ctype string
	body          []byte
}

func samples(t *testing.T, agent string) []upload {
	var out []upload
	for _, sig := range signals {
		b, err := os.ReadFile(filepath.Join("..", "samples", agent+"_"+sig+".json"))
		if os.IsNotExist(err) {
			continue
		}
		must(t, err)
		out = append(out, upload{sig, jsonType, b})
	}
	return out
}

func fixture(t *testing.T) []upload {
	id := func() *commonpb.KeyValue { return kv("session.id", "fixture-session") }
	commit := randHex(20)
	free := logRec("claude_code.api_error", id(), kv("error", "overloaded"), kv("model", "claude-sonnet-5"))
	free.Body = sv("some free text in the body")
	logs := logsOf(resource(kv("service.version", "2.0.0")), nil,
		logRec("claude_code.user_prompt", id(), kv("prompt", "fix the parser"), kvi("prompt_length", 14)),
		logRec("claude_code.api_request", id(), kv("model", "claude-sonnet-5"), kvi("input_tokens", 1200), kvi("output_tokens", 300)),
		logRec("claude_code.tool_result", id(), kv("tool_name", "Bash"), kv("tool_use_id", "t1"), kv("success", "true"),
			kv("tool_parameters", `{"full_command":"git commit -m wip","git_commit_id":"`+commit+`"}`), kv("tool_output", "all good")),
		logRec("claude_code.tool_result", id(), kv("tool_name", "Bash"), kv("tool_use_id", "t2"), kv("success", "false"),
			kv("full_command", "make test"), kv("tool_output", "FAIL parser")),
		logRec("claude_code.tool_result", id(), kv("tool_name", "Edit"), kv("tool_use_id", "t3"), kv("success", "true"),
			kv("tool_input", `{"file_path":"/srv/app/main.go","old_string":"x"}`)),
		logRec("claude_code.tool_decision", id(), kv("tool_name", "Bash"), kv("decision", "accept"), kv("tool_parameters", `{"bash_command":"ls"}`)),
		free,
	)
	ok := span("claude_code.interaction", id(), kv("user_prompt", "fix the parser"), kv("gen_ai.tool.definitions", "defs"))
	bad := span("claude_code.llm_request", id(), kv("model", "claude-sonnet-5"), kvi("input_tokens", 50))
	bad.TraceId, bad.ParentSpanId = ok.TraceId, ok.SpanId
	bad.Status = &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: "request failed"}
	metrics := metricsOf(resource(), nil, point(id(), kv("type", "input"), kv("model", "claude-sonnet-5")))
	return []upload{{"logs", protoType, marshal(t, logs)}, {"traces", protoType, marshal(t, tracesOf(resource(), nil, ok, bad))}, {"metrics", protoType, marshal(t, metrics)}}
}

func (tm *team) ingest(t *testing.T, ups []upload) {
	t.Helper()
	for _, u := range ups {
		if r := send(t, tm.base+"/v1/"+u.signal, u.ctype, u.body, "Authorization", "Bearer "+tm.admin); r.code != 200 {
			t.Fatalf("direct ingest of %s = %d: %s", u.signal, r.code, r.body)
		}
	}
}

func (tm *team) rows(t *testing.T) int {
	return count(t, openDB(t, tm.db()), `SELECT COUNT(*) FROM records`)
}

func through(t *testing.T, tm *team, ups []upload, want int) {
	t.Helper()
	h := newClient(t, tm.base, tm.admin)
	f := h.forward()
	for _, u := range ups {
		if r := send(t, f.base+"/v1/"+u.signal, u.ctype, u.body); r.code != 200 {
			t.Fatalf("forwarded %s = %d: %s", u.signal, r.code, r.body)
		}
	}
	db := openDB(t, tm.db())
	deadline := time.Now().Add(patience)
	for count(t, db, `SELECT COUNT(*) FROM records`) < want && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
}

func strip(raw string) map[string]any {
	m := map[string]any{}
	_ = json.Unmarshal([]byte(raw), &m)
	for k := range m {
		if strings.HasPrefix(k, "sdf.redactor") || k == "sdf.event_id" {
			delete(m, k)
		}
	}
	return m
}

func stored(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT signal, COALESCE(service_name,''), COALESCE(session_id,''), COALESCE(name,''),
		COALESCE(start_unix_nano,0), COALESCE(end_unix_nano,0), COALESCE(time_unix_nano,0), COALESCE(value,0),
		COALESCE(metric_unit,''), COALESCE(metric_temporality,''), COALESCE(metric_kind,''), attributes_json, resource_json,
		COALESCE(body,''), COALESCE(trace_id,''), COALESCE(span_id,''), COALESCE(parent_span_id,''),
		COALESCE(status_code,''), COALESCE(status_message,'') FROM records`)
	must(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		v := make([]any, 19)
		p := make([]any, 19)
		for i := range v {
			p[i] = &v[i]
		}
		must(t, rows.Scan(p...))
		for _, i := range []int{11, 12} {
			v[i] = strip(fmt.Sprint(asString(v[i])))
		}
		for i := range v {
			v[i] = asString(v[i])
		}
		out = append(out, toJSON(v))
	}
	must(t, rows.Err())
	sort.Strings(out)
	return out
}

func asString(v any) any {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return v
}

func diffRows(t *testing.T, want, got []string) {
	t.Helper()
	have := map[string]int{}
	for _, g := range got {
		have[g]++
	}
	shown := 0
	for _, w := range want {
		if have[w] > 0 {
			have[w]--
			continue
		}
		if shown++; shown <= 5 {
			t.Errorf("direct ingest stored a row the forwarder did not:\n%s", w)
		}
	}
	shown = 0
	for _, g := range got {
		if have[g] > 0 {
			have[g]--
			if shown++; shown <= 5 {
				t.Errorf("forwarder stored a row direct ingest did not:\n%s", g)
			}
		}
	}
}

func summaryOf(t *testing.T, tm *team) []map[string]any {
	t.Helper()
	c := newClient(t, "", tm.admin)
	var doc struct {
		Sessions []map[string]any `json:"sessions"`
	}
	must(t, json.Unmarshal([]byte(c.ok("--server", tm.base, "summary", "--json")), &doc))
	var out []map[string]any
	for _, s := range doc.Sessions {
		keep := map[string]any{}
		for k, v := range s {
			if k == "session_id" || k == "models" || k == "tokens" || strings.Contains(k, "cost") {
				keep[k] = v
			}
		}
		out = append(out, keep)
	}
	sort.Slice(out, func(i, j int) bool { return fmt.Sprint(out[i]["session_id"]) < fmt.Sprint(out[j]["session_id"]) })
	return out
}

func TestForwardMatchesDirectIngest(t *testing.T) {
	t.Parallel()
	ups := fixture(t)
	for _, a := range []string{"claude", "codex", "pi"} {
		ups = append(ups, samples(t, a)...)
	}
	direct, fwd := newTeam(t), newTeam(t)
	direct.ingest(t, ups)
	want := stored(t, openDB(t, direct.db()))
	if len(want) == 0 {
		t.Fatal("direct ingest stored nothing")
	}
	through(t, fwd, ups, len(want))
	diffRows(t, want, stored(t, openDB(t, fwd.db())))

	ws, gs := summaryOf(t, direct), summaryOf(t, fwd)
	if len(ws) == 0 {
		t.Fatal("direct summary has no sessions")
	}
	if !reflect.DeepEqual(ws, gs) {
		t.Errorf("summary differs\ndirect:    %s\nforwarded: %s", toJSON(ws), toJSON(gs))
	}
}

func TestForwardKeepsIdentityFields(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	f := newClient(t, s.url, "").forward()
	session := "3f2b8c1e-9a4d-4e6f-8b7a-1c2d3e4f5a6b"
	commit := randHex(20)
	sp := span("claude_code.llm_request", kv("session.id", session), kv("model", "claude-sonnet-4-5-20250929"), kvi("input_tokens", 1234), kv("sdf.git_commit_id", commit))
	post(t, f.base, "traces", tracesOf(resource(), nil, sp))
	recs := records(t, s.wait(t, 1)[0])
	if len(recs) != 1 {
		t.Fatalf("%d records", len(recs))
	}
	r := recs[0]
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	if str(r.SessionID) != session || str(r.TraceID) != hex.EncodeToString(sp.TraceId) || str(r.SpanID) != hex.EncodeToString(sp.SpanId) {
		t.Errorf("ids changed: %s %s %s", str(r.SessionID), str(r.TraceID), str(r.SpanID))
	}
	if r.StartUnixNano == nil || *r.StartUnixNano != int64(sp.StartTimeUnixNano) || r.EndUnixNano == nil || *r.EndUnixNano != int64(sp.EndTimeUnixNano) {
		t.Error("timestamps changed")
	}
	if r.Attributes["model"] != "claude-sonnet-4-5-20250929" || fmt.Sprint(r.Attributes["input_tokens"]) != "1234" || r.Attributes["sdf.git_commit_id"] != commit {
		t.Errorf("attributes changed: %v", r.Attributes)
	}
}

func TestForwardReplayStoresOnce(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	p := newProxy(t, tm.base)
	h := newClient(t, p.url, tm.admin)
	f := h.forward()

	l1 := logRec("claude_code.user_prompt", kv("session.id", "replay"))
	l2 := logRec("claude_code.user_prompt", kv("session.id", "replay"))
	l1.TimeUnixNano, l2.TimeUnixNano = 0, 0
	m1, m2 := point(kv("session.id", "replay")), point(kv("session.id", "replay"))
	m1.TimeUnixNano, m2.TimeUnixNano = 0, 0

	p.always(401)
	post(t, f.base, "logs", logsOf(resource(), nil, l1, l2))
	post(t, f.base, "metrics", metricsOf(resource(), nil, m1, m2))
	if !strings.Contains(h.spoolHolds(t, "replay"), "sdf.event_id") {
		t.Error("sdf.event_id was not stamped before spooling")
	}
	eventually(t, patience, "a first attempt", func() bool { return len(p.posts()) > 0 })
	first := p.posts()[0]
	quiet()
	f.stop()
	p.always(200)
	f = h.forward()
	post(t, f.base, "traces", batch("traces", "replay"))
	delivered := p.wait(t, 3)
	db := openDB(t, tm.db())
	eventually(t, patience, "5 stored records", func() bool { return count(t, db, `SELECT COUNT(*) FROM records`) >= 5 })

	ids := func(g got) []string {
		var out []string
		for _, r := range records(t, g) {
			id := ""
			if v := r.Attributes["sdf.event_id"]; v != nil {
				id = fmt.Sprint(v)
			}
			out = append(out, id)
		}
		return out
	}
	for _, g := range delivered {
		if g.signal() != "traces" {
			got := ids(g)
			if len(got) != 2 || got[0] == "" || got[1] == "" || got[0] == got[1] {
				t.Errorf("%s event ids = %q, want two distinct ids", g.signal(), got)
			}
			if g.path == first.path && !reflect.DeepEqual(got, ids(first)) {
				t.Errorf("%s event ids changed between attempts", g.signal())
			}
		}
		hdr := []string{"Authorization", "Bearer " + tm.admin}
		if g.encoding != "" {
			hdr = append(hdr, "Content-Encoding", g.encoding)
		}
		if r := send(t, tm.base+g.path, g.ctype, g.raw, hdr...); r.code != 200 {
			t.Fatalf("replay = %d", r.code)
		}
	}
	if n := tm.rows(t); n != 5 {
		t.Errorf("%d records after replay, want 5", n)
	}
}

func TestForwardAttributesToTokenOwner(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	tok := tm.mint("u", "alice")
	f := newClient(t, tm.base, tok).forward()
	for _, sig := range signals {
		post(t, f.base, sig, batch(sig, "owned"))
	}
	db := openDB(t, tm.db())
	eventually(t, patience, "3 records owned by alice", func() bool {
		return count(t, db, `SELECT COUNT(*) FROM records WHERE session_id='owned' AND actor_id='alice'`) == 3
	})
}

func transcript(t *testing.T, home, session, text string) string {
	line := `{"type":"assistant","sessionId":"` + session + `","timestamp":"2026-12-12T14:59:00Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"` + text + `","signature":"sig"},{"type":"tool_use","name":"Write","input":{"file_path":"/srv/` + text + `.go"}}]}}` + "\n"
	return writeFile(t, filepath.Join(home, ".claude", "projects", "-tmp-proj", session+".jsonl"), line, 0o600)
}

func TestForwardLeavesLocalStoreAndTranscripts(t *testing.T) {
	t.Parallel()
	s := newStub(t)
	h := newClient(t, s.url, "")
	port := freePort(t)
	local := h.launch("sdf", "127.0.0.1", port, "serve", "--port", port)
	post(t, local.base, "logs", batch("logs", "before"))
	local.stop()

	text := word("transcript")
	dir := filepath.Join(h.home, ".claude", "projects", "-tmp-proj")
	must(t, os.MkdirAll(dir, 0o700))
	f := h.forward()
	touched := watchOpens(t, dir)
	transcript(t, h.home, "created", text)
	delivers(t, s, f.base)
	time.Sleep(3 * time.Second)
	f.stop()
	if touched() {
		t.Error("the forwarder opened a local session transcript")
	}
	if s.seen(text) {
		t.Error("transcript content reached the server")
	}
	db := openDB(t, h.db())
	if n := count(t, db, `SELECT COUNT(*) FROM records`); n != 1 {
		t.Errorf("local store holds %d records, want only the earlier one", n)
	}
	for _, table := range []string{"session_cursors", "path_writes"} {
		if n := count(t, db, `SELECT COUNT(*) FROM `+table); n != 0 {
			t.Errorf("local %s holds %d rows", table, n)
		}
	}

	fresh := newClient(t, s.url, "")
	g := fresh.forward()
	delivers(t, s, g.base)
	g.stop()
	if exists(fresh.db()) {
		if n := count(t, openDB(t, fresh.db()), `SELECT COUNT(*) FROM records`); n != 0 {
			t.Errorf("forwarder wrote %d local records", n)
		}
	}
}
