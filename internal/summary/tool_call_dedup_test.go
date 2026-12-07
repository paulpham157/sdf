package summary

import (
	"reflect"
	"testing"

	"github.com/paulpham157/sdf/internal/record"
)

// Issue #258: a retried or re-sent OTLP export stores tool spans and tool
// logs again under new row ids. Each tool call is still listed once: a span by
// trace id + span id, a tool log only when it is an exact copy. Two real
// calls of the same tool with the same result are both listed.

func sampleRows(t *testing.T, files ...[2]string) []record.Record {
	t.Helper()
	var rows []record.Record
	for _, f := range files {
		rows = append(rows, loadSignal(t, f[0], f[1])...)
	}
	return rows
}

// withSpanIDs gives spans that have no ids (claude_traces.json has none) a
// trace and span id, as a real export carries. A span without ids is never
// merged (TestDistinctExecuteToolSpansAreAllListed).
func withSpanIDs(rows []record.Record) []record.Record {
	for i := range rows {
		if rows[i].Signal == "traces" && deref(rows[i].SpanID) == "" {
			rows[i].TraceID = record.Str("4bf92f3577b34da6a3ce929d0e0e4736")
			rows[i].SpanID = record.Str("00f067aa0ba902" + itoa(10+i))
		}
	}
	return rows
}

// resend returns rows followed by a second copy of each, with new row ids, as
// a retried export batch is stored.
func resend(rows []record.Record) []record.Record {
	out := append([]record.Record{}, rows...)
	for i, rec := range rows {
		rec.ID = int64(1000 + i)
		out = append(out, rec)
	}
	return out
}

func allToolCalls(report Report) map[string][]ToolCall {
	out := map[string][]ToolCall{}
	for _, s := range report.Sessions {
		out[s.SessionID] = s.ToolCalls
	}
	return out
}

func TestResentExportListsEachToolCallOnce(t *testing.T) {
	cases := map[string][]record.Record{
		"grok":             sampleRows(t, [2]string{"traces", "grok_traces.json"}),
		"pi":               piRows(t),
		"qwen":             sampleRows(t, [2]string{"logs", "qwen_logs.json"}, [2]string{"traces", "qwen_traces.json"}),
		"claude":           withSpanIDs(sampleRows(t, [2]string{"logs", "claude_logs.json"}, [2]string{"traces", "claude_traces.json"}, [2]string{"metrics", "claude_metrics.json"})),
		"claude logs only": sampleRows(t, [2]string{"logs", "claude_logs.json"}),
		"codex logs":       sampleRows(t, [2]string{"logs", "codex_logs.json"}),
	}
	for name, rows := range cases {
		once := allToolCalls(Summarize(rows, false))
		twice := allToolCalls(Summarize(resend(rows), false))
		calls := 0
		for _, c := range once {
			calls += len(c)
		}
		if calls == 0 {
			t.Fatalf("%s: sample has no tool calls", name)
		}
		if !reflect.DeepEqual(once, twice) {
			n := 0
			for _, c := range twice {
				n += len(c)
			}
			t.Errorf("%s: %d tool calls once, %d after a re-sent export", name, calls, n)
		}
	}
}

func TestDistinctExecuteToolSpansAreAllListed(t *testing.T) {
	const s1 = int64(1_000_000_000)
	span := func(trace, id, parent string) record.Record {
		rec := record.Record{
			Signal: "traces", ServiceName: record.Str("pi"), SessionID: record.Str("pi-tools"),
			Name: record.Str("execute_tool view"), TraceID: record.Str(trace), SpanID: record.Str(id),
			StartUnixNano: record.Int64(2 * s1), EndUnixNano: record.Int64(3 * s1),
			Attributes: map[string]any{"gen_ai.tool.name": "view"},
			Resource:   map[string]any{"service.name": "pi"},
		}
		if parent != "" {
			rec.ParentSpanID = record.Str(parent)
		}
		return rec
	}
	first := span("t1", "b1", "a1")
	sameIDOtherTrace := span("t2", "b1", "")
	other := span("t1", "b2", "a1")
	noIDs := span("t1", "", "a1")
	noIDs.SpanID = nil
	rows := []record.Record{first, sameIDOtherTrace, other, noIDs}
	if got := len(Summarize(rows, false).Sessions[0].ToolCalls); got != 4 {
		t.Fatalf("once: %d tool calls, want 4", got)
	}
	// The span without ids is never merged, so its re-sent copy is listed too.
	if got := len(Summarize(resend(rows), false).Sessions[0].ToolCalls); got != 5 {
		t.Fatalf("re-sent: %d tool calls, want 3 keyed spans + 2 copies of the span without ids", got)
	}
}
