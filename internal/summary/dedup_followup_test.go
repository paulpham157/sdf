package summary

import (
	"testing"

	"github.com/paulpham157/sdf/internal/record"
)

// Follow-ups to #250 (issue #248): exact-copy keys cannot be forged by
// values that contain the separators, and integer encoding keeps trailing
// zeros so 900 and 9 do not share a key.

func TestFreezeIsUnambiguous(t *testing.T) {
	pairs := [][2]map[string]any{
		{{"a": "x;b=s:y"}, {"a": "x", "b": "y"}},
		{{"a=s:x;b": "y"}, {"a": "x", "b": "y"}},
		{{"a": []any{"x,s:y"}}, {"a": []any{"x", "y"}}},
		{{"a": map[string]any{"k": "v};b=s:w"}}, {"a": map[string]any{"k": "v"}, "b": "w"}},
	}
	for _, p := range pairs {
		if freeze(p[0]) == freeze(p[1]) {
			t.Fatalf("freeze(%v) == freeze(%v) = %q", p[0], p[1], freeze(p[0]))
		}
	}
}

func TestExactCopyKeyIsUnambiguous(t *testing.T) {
	a := record.Record{
		SessionID: record.Str("s|1000"), TimeUnixNano: record.Int64(1), Body: record.Str("x"),
		Attributes: map[string]any{"event.timestamp": "t", "n": 1},
	}
	b := record.Record{
		SessionID: record.Str("s"), TimeUnixNano: record.Int64(1000), Body: record.Str("1|x"),
		Attributes: map[string]any{"event.timestamp": "t", "n": 1},
	}
	if ka, kb := exactCopyKey(a), exactCopyKey(b); ka == "" || ka == kb {
		t.Fatalf("distinct logs share key %q", ka)
	}
	b.SessionID = a.SessionID
	b.TimeUnixNano = a.TimeUnixNano
	b.Body = a.Body
	b.Attributes = map[string]any{"event.timestamp": "t", "n": 1}
	a.Body = record.Str("x|n:1")
	if exactCopyKey(a) == exactCopyKey(b) {
		t.Fatal("body and attributes are not separated")
	}
}

func TestFreezeKeepsTrailingIntegerZeros(t *testing.T) {
	if freeze(map[string]any{"duration_ms": 900}) == freeze(map[string]any{"duration_ms": 9}) {
		t.Fatal("900 and 9 share an encoding")
	}
	if got := strconvFormat(100); got != "100" {
		t.Fatalf("strconvFormat(100) = %q", got)
	}
	if got := strconvFormat(1.5); got != "1.5" {
		t.Fatalf("strconvFormat(1.5) = %q", got)
	}
	a := record.Record{
		SessionID: record.Str("s"), TimeUnixNano: record.Int64(1), Body: record.Str("x"),
		Attributes: map[string]any{"event.timestamp": "t", "duration_ms": 900},
	}
	b := a
	b.Attributes = map[string]any{"event.timestamp": "t", "duration_ms": 9000}
	if exactCopyKey(a) == exactCopyKey(b) {
		t.Fatal("duration_ms 900 and 9000 were merged")
	}
}
