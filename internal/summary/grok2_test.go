package summary

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/otlp"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/samplepath"
)

// grok2_logs.json and grok2_metrics.json are the logs and metrics of one real
// Grok Build 2.0.13 (unified line, Cursor login) `grok -p` run on 2026-12-07
// with GROK_EXTERNAL_OTEL=1, exported to sdf. Only ids were replaced (session,
// prompt, tool call, service instance, user.id); names, attributes, values,
// timestamps, and resource fields are as captured. The span tests below are not
// captured: no internal span reached sdf on 2.0.13, so their names come from
// the strings in the 2.0.13 binary and their shape mirrors claude_code spans.

const grok2Session = "grok2-sample-session-1"

func grok2Rows(t *testing.T) []record.Record {
	t.Helper()
	return append(loadSignal(t, "logs", "grok2_logs.json"), loadSignal(t, "metrics", "grok2_metrics.json")...)
}

func TestGrok2SamplesAreScrubbedLiveShapes(t *testing.T) {
	for _, name := range []string{"grok2_logs.json", "grok2_metrics.json"} {
		body, err := os.ReadFile(filepath.Join(samplepath.Dir(), name))
		if err != nil {
			t.Fatal(err)
		}
		text := string(body)
		for _, banned := range []string{`"user.email"`, "Bearer", "@", "/home/", "/tmp/", "/workspace", "grok.com", `"prompt"`, `"response"`, `"full_command"`} {
			if strings.Contains(text, banned) {
				t.Fatalf("%s contains %q", name, banned)
			}
		}
		if id := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`).FindString(text); id != "" {
			t.Fatalf("%s contains a UUID-shaped id %s", name, id)
		}
	}
	for _, rec := range grok2Rows(t) {
		if rec.Resource["sdf.fixture"] != "sample" {
			t.Fatalf("%s fixture=%v", deref(rec.Name), rec.Resource["sdf.fixture"])
		}
	}
}

func TestGrok2ResourceFieldsDecodeAndStayOpaque(t *testing.T) {
	rows := grok2Rows(t)
	if len(rows) == 0 {
		t.Fatal("no rows")
	}
	for _, rec := range rows {
		want := map[string]string{
			"service.name":              "grok-cli",
			"service.version":           "2.0.13 (c886b8920efa, public 1.0.104)",
			"client.version":            "2.0.13",
			"app.entrypoint":            "headless",
			"grok_code.schema.version":  "v1",
			"grok_code.release_line":    "unified",
			"grok_code.release_channel": "unified",
		}
		for k, v := range want {
			if got, _ := rec.Resource[k].(string); got != v {
				t.Fatalf("%s resource %s=%q, want %q", deref(rec.Name), k, got, v)
			}
		}
		if deref(rec.ServiceName) != "grok-cli" || ToolOf(rec) != toolGrok {
			t.Fatalf("%s service %q tool %q", deref(rec.Name), deref(rec.ServiceName), ToolOf(rec))
		}
	}
	// Every 2.0.13 metric point repeats release_line as a data-point attribute.
	metrics := 0
	for _, rec := range rows {
		if rec.Signal == "metrics" {
			metrics++
			if rec.Attributes["grok_code.release_line"] != "unified" {
				t.Fatalf("%s lacks the release_line attribute: %v", deref(rec.Name), rec.Attributes)
			}
		}
	}
	if metrics == 0 {
		t.Fatal("no metrics")
	}

	// The release fields are stored, never interpreted: the same run described
	// with the 1.x-style values (public line, stable channel, one-part
	// service.version, as the monitoring guide describes them) summarizes
	// identically.
	old := grok2Rows(t)
	for i := range old {
		res := map[string]any{}
		for k, v := range old[i].Resource {
			res[k] = v
		}
		res["grok_code.release_line"] = "public"
		res["grok_code.release_channel"] = "stable"
		res["service.version"] = "1.0.104 (c886b8920efa)"
		res["client.version"] = "1.0.104"
		old[i].Resource = res
		if old[i].Signal == "metrics" {
			attrs := map[string]any{}
			for k, v := range old[i].Attributes {
				attrs[k] = v
			}
			attrs["grok_code.release_line"] = "public"
			old[i].Attributes = attrs
		}
	}
	if a, b := marshalReport(t, Summarize(rows, false)), marshalReport(t, Summarize(old, false)); a != b {
		t.Fatalf("summary depends on release fields:\n%s\n%s", a, b)
	}
}

func marshalReport(t *testing.T, r Report) string {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestGrok2LiveSessionSummary(t *testing.T) {
	report := Summarize(grok2Rows(t), false)
	if len(report.Sessions) != 1 {
		t.Fatalf("sessions %+v", report.Sessions)
	}
	got := report.Sessions[0]
	if got.SessionID != grok2Session || got.Tool != "grok" || !reflect.DeepEqual(got.Models, []string{"grok-4.7"}) {
		t.Fatalf("session %q tool %q models %v", got.SessionID, got.Tool, got.Models)
	}
	// input includes cache_read (33975 = 26039 + 7936), as captured live.
	if got.Tokens.Vals["input"] != 33975 || got.Tokens.Vals["cache_read"] != 7936 || got.Tokens.Vals["output"] != 88 || got.Tokens.Vals["reasoning"] != 65 {
		t.Fatalf("tokens %v", got.Tokens.Vals)
	}
	if deref(got.TokensSource) != "metrics grok_code.token.usage" {
		t.Fatalf("tokens source %q", deref(got.TokensSource))
	}
	if got.AgentReportedCostUSD != nil || got.CostUSD != nil {
		t.Fatalf("a Cursor login reported cost: %+v", got)
	}
	if got.DurationMS == nil || *got.DurationMS != 4000 || deref(got.DurationSource) != "logs grok_code.session_end" {
		t.Fatalf("duration %v %q", got.DurationMS, deref(got.DurationSource))
	}
	if len(got.ToolCalls) != 1 || deref(got.ToolCalls[0].Name) != "run_terminal_command" || deref(got.ToolCalls[0].Success) != "true" || got.ToolCalls[0].DurationMS == nil || *got.ToolCalls[0].DurationMS != 68 {
		t.Fatalf("tool calls %+v", got.ToolCalls)
	}
	// grok_code.auth has no session.id in 2.0.13; it still lands on the
	// session that process opened, and the startup histogram is the only
	// unattributed row.
	var auth int
	for _, ev := range got.LogEvents {
		if ev.Name == "grok_code.auth" {
			auth += ev.Count
		}
	}
	if auth != 1 {
		t.Fatalf("auth events on the session: %d", auth)
	}
	if len(report.Unattributed) != 1 || report.Unattributed[0].Tool != "grok" || !strings.HasPrefix(report.Unattributed[0].Names[0], "grok_code.startup.total") {
		t.Fatalf("unattributed %+v", report.Unattributed)
	}
}

// grokSpanRows builds one prompt with one tool call as OTLP JSON and decodes
// it, so the session attribute goes through the real decoder.
func grokSpanRows(t *testing.T, sessionKey, prompt, tool, blocked, exec string) []record.Record {
	t.Helper()
	str := func(k, v string) map[string]any {
		return map[string]any{"key": k, "value": map[string]any{"stringValue": v}}
	}
	const base = 30_000_000_000 // zero nanoseconds reads as unset
	span := func(id, parent, name string, start, end int64, attrs ...map[string]any) map[string]any {
		s := map[string]any{"traceId": "47474747474747474747474747474747", "spanId": id, "name": name,
			"startTimeUnixNano": nanoText(base + start), "endTimeUnixNano": nanoText(base + end)}
		if parent != "" {
			s["parentSpanId"] = parent
		}
		if len(attrs) > 0 {
			s["attributes"] = attrs
		}
		return s
	}
	call := []map[string]any{str("tool_name", "run_terminal_command"), str("tool_use_id", "call-sample-0")}
	spans := []map[string]any{span("a100000000000001", "", prompt, 0, 5_000_000_000, str(sessionKey, grok2Session))}
	if tool == "" {
		// 1.x shape: tool.execution is the call span itself.
		spans = append(spans, span("a100000000000002", "a100000000000001", exec, 1_000_000_000, 3_000_000_000, call...))
	} else {
		spans = append(spans,
			span("a100000000000002", "a100000000000001", tool, 1_000_000_000, 3_000_000_000, call...),
			span("a100000000000003", "a100000000000002", blocked, 1_000_000_000, 1_500_000_000),
			span("a100000000000004", "a100000000000002", exec, 1_500_000_000, 2_500_000_000))
	}
	body, err := json.Marshal(map[string]any{"resourceSpans": []any{map[string]any{
		"resource":   map[string]any{"attributes": []any{str("service.name", "grok-cli"), str("sdf.fixture", "sample")}},
		"scopeSpans": []any{map[string]any{"scope": map[string]any{"name": "grok-cli"}, "spans": spans}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := otlp.Decode("traces", body, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func nanoText(n int64) string { return strconv.FormatInt(n, 10) }

func spanNames(nodes []SpanNode, into map[string]int) {
	for _, n := range nodes {
		into[n.Name]++
		spanNames(n.Children, into)
	}
}

func TestGrokSpanNamesOldAndNewBothBuildTheTree(t *testing.T) {
	cases := []struct {
		label, sessionKey, prompt, tool, blocked, exec string
		wantNames                                      map[string]int
		wantSource                                     string
		wantWait, wantExec                             bool
	}{
		{"1.x", "session_id", "agent.prompt", "", "", "tool.execution",
			map[string]int{"agent.prompt": 1, "tool.execution": 1}, "traces agent.prompt", false, false},
		{"2.x", "session.id", "grok_code.interaction", "grok_code.tool", "grok_code.tool.blocked_on_user", "grok_code.tool.execution",
			map[string]int{"grok_code.interaction": 1, "grok_code.tool": 1, "grok_code.tool.blocked_on_user": 1, "grok_code.tool.execution": 1}, "traces grok_code.interaction", true, true},
		// The 2.x names with the 1.x session attribute, and the reverse.
		{"2.x names, session_id", "session_id", "grok_code.interaction", "grok_code.tool", "grok_code.tool.blocked_on_user", "grok_code.tool.execution",
			map[string]int{"grok_code.interaction": 1, "grok_code.tool": 1, "grok_code.tool.blocked_on_user": 1, "grok_code.tool.execution": 1}, "traces grok_code.interaction", true, true},
		{"1.x names, session.id", "session.id", "agent.prompt", "", "", "tool.execution",
			map[string]int{"agent.prompt": 1, "tool.execution": 1}, "traces agent.prompt", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			rows := grokSpanRows(t, tc.sessionKey, tc.prompt, tc.tool, tc.blocked, tc.exec)
			for _, rec := range rows {
				if rec.SessionID == nil && deref(rec.Name) == tc.prompt {
					t.Fatalf("%s has no session id: %+v", tc.prompt, rec)
				}
			}
			report := Summarize(rows, false)
			if len(report.Unattributed) != 0 || len(report.Sessions) != 1 {
				t.Fatalf("report %+v", report)
			}
			got := report.Sessions[0]
			if got.SessionID != grok2Session || got.Tool != "grok" || got.SpansHidden != 0 {
				t.Fatalf("session %q tool %q hidden %d", got.SessionID, got.Tool, got.SpansHidden)
			}
			names := map[string]int{}
			spanNames(got.Spans, names)
			if !reflect.DeepEqual(names, tc.wantNames) {
				t.Fatalf("span names %v, want %v", names, tc.wantNames)
			}
			if got.DurationMS == nil || *got.DurationMS != 5000 || deref(got.DurationSource) != tc.wantSource {
				t.Fatalf("duration %v from %q", got.DurationMS, deref(got.DurationSource))
			}
			if len(got.ToolCalls) != 1 || deref(got.ToolCalls[0].Name) != "run_terminal_command" || deref(got.ToolCalls[0].CallID) != "call-sample-0" {
				t.Fatalf("tool calls %+v", got.ToolCalls)
			}
			call := got.ToolCalls[0]
			if tc.wantWait != (call.WaitMS != nil && *call.WaitMS == 500) || tc.wantExec != (call.ExecutionMS != nil && *call.ExecutionMS == 1000) {
				t.Fatalf("wait %v exec %v", call.WaitMS, call.ExecutionMS)
			}
		})
	}
}

func TestGrok2SpanNameAloneAttributesToGrok(t *testing.T) {
	// With no service.name, a grok_code.* span name still means grok.
	rows := grokSpanRows(t, "session.id", "grok_code.interaction", "grok_code.tool", "grok_code.tool.blocked_on_user", "grok_code.tool.execution")
	for i := range rows {
		rows[i].ServiceName = nil
		rows[i].Resource = map[string]any{"sdf.fixture": "sample"}
	}
	if got := ToolOf(rows[0]); got != toolGrok {
		t.Fatalf("tool %q", got)
	}
}
