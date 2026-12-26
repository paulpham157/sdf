package summary

import (
	"sort"
	"strings"

	"github.com/paulpham157/sdf/internal/record"
)

const reasoningEvent = "sdf.session.reasoning"

// withStoredText copies selective-storage text onto a tool call. The
// record is redacted first, so a leftover older row cannot surface a
// successful call's output or an edit payload.
func withStoredText(call ToolCall, recs ...*record.Record) ToolCall {
	for _, rec := range recs {
		if rec == nil {
			continue
		}
		stored := record.Redact([]record.Record{*rec})
		if len(stored) == 0 {
			continue
		}
		attrs := stored[0].Attributes
		if call.FilePath == nil {
			call.FilePath = storedAttr(attrs, "file_path")
		}
		if call.FullCommand == nil {
			call.FullCommand = storedAttr(attrs, "full_command")
		}
		if call.ToolOutput == nil {
			call.ToolOutput = storedAttr(attrs, "tool_output")
		}
	}
	return call
}

func storedAttr(attrs map[string]any, key string) *string {
	if attrs == nil {
		return nil
	}
	s, ok := attrs[key].(string)
	if !ok || s == "" {
		return nil
	}
	return &s
}

// sessionReasoning returns each stored sdf.session.reasoning block in
// stored order. Empty text is skipped. A session with no blocks returns nil.
func sessionReasoning(records []record.Record) []string {
	type item struct {
		order    float64
		hasOrder bool
		when     int64
		seq      int
		text     string
	}
	var items []item
	for i, rec := range records {
		if rec.Signal != "logs" {
			continue
		}
		if logEventName(rec) != reasoningEvent && deref(rec.Name) != reasoningEvent {
			continue
		}
		text, _ := rec.Attributes["reasoning"].(string)
		if strings.TrimSpace(text) == "" {
			continue
		}
		it := item{seq: i, text: text}
		if rec.TimeUnixNano != nil {
			it.when = *rec.TimeUnixNano
		}
		if n := record.Number(rec.Attributes["order"]); n != nil {
			it.order = *n
			it.hasOrder = true
		}
		items = append(items, it)
	}
	if len(items) == 0 {
		return nil
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].hasOrder && items[j].hasOrder && items[i].order != items[j].order {
			return items[i].order < items[j].order
		}
		if items[i].when != items[j].when {
			return items[i].when < items[j].when
		}
		return items[i].seq < items[j].seq
	})
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.text
	}
	return out
}
