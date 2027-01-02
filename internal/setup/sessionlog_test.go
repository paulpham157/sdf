package setup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/otlp"
)

// postedSessionJSON reads the OTLP sdf.session log that sdf hook emit
// posts and returns its fields in the hook's own flat shape, so the hook
// tests can keep asserting what the hook script extracted.
func postedSessionJSON(t *testing.T, body []byte) string {
	t.Helper()
	recs, err := otlp.Decode("logs", body, "application/json")
	if err != nil || len(recs) != 1 {
		t.Errorf("session hook did not post one OTLP log: %v %s", err, body)
		return string(body)
	}
	rec := recs[0]
	text := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	attr := func(key string) string {
		if v, ok := rec.Attributes[key]; ok && v != nil {
			return fmt.Sprint(v)
		}
		return ""
	}
	out := struct {
		Tool      string `json:"tool"`
		SessionID string `json:"session_id"`
		Edge      string `json:"edge"`
		Reason    string `json:"reason"`
		Cwd       string `json:"cwd,omitempty"`
	}{text(rec.ServiceName), text(rec.SessionID), strings.TrimPrefix(text(rec.Name), "sdf.session."), attr("sdf.session.reason"), attr("sdf.session.cwd")}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(out); err != nil {
		t.Error(err)
	}
	return strings.TrimSpace(buf.String())
}
