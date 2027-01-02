package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type otlpValue struct {
	String *string `json:"stringValue,omitempty"`
	Int    string  `json:"intValue,omitempty"`
}

type otlpAttr struct {
	Key   string    `json:"key"`
	Value otlpValue `json:"value"`
}

func otlpString(key, value string) otlpAttr {
	return otlpAttr{Key: key, Value: otlpValue{String: &value}}
}

var errHookSession = errors.New("sdf hook emit: unusable session event")

// hookSessionURL maps the /v1/sessions URL that installed hooks pass to
// /v1/logs on the same receiver.
func hookSessionURL(target *url.URL) *url.URL {
	base, ok := strings.CutSuffix(target.Path, "/v1/sessions")
	if !ok {
		return target
	}
	out := *target
	out.Path, out.RawPath = base+"/v1/logs", ""
	return &out
}

// hookSessionLog turns a hook's flat session event into one OTLP/JSON
// sdf.session log. It applies the rules of POST /v1/sessions. The
// sdf.event_id is a hash of the event and its time, fixed here so a
// spooled log keeps it.
func hookSessionLog(body []byte, now time.Time) ([]byte, error) {
	var ev struct {
		Tool      string `json:"tool"`
		SessionID string `json:"session_id"`
		Edge      string `json:"edge"`
		Reason    string `json:"reason"`
		Cwd       string `json:"cwd"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return nil, err
	}
	tool, id, edge := strings.TrimSpace(ev.Tool), strings.TrimSpace(ev.SessionID), strings.TrimSpace(ev.Edge)
	reason, cwd := strings.TrimSpace(ev.Reason), strings.TrimSpace(ev.Cwd)
	switch tool {
	case "claude-code", "codex", "pi", "grok", "grok-cli":
	default:
		return nil, errHookSession
	}
	if id == "" || (edge != "open" && edge != "close") {
		return nil, errHookSession
	}
	if len(cwd) > 4096 || strings.ContainsAny(cwd, "\x00\n\r") {
		return nil, errHookSession
	}
	stamp := strconv.FormatInt(now.UnixNano(), 10)
	identity, err := json.Marshal([]string{tool, id, edge, reason, cwd, stamp})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(identity)
	attrs := []otlpAttr{
		otlpString("session.id", id),
		otlpString("sdf.session.edge", edge),
		otlpString("sdf.event_id", hex.EncodeToString(sum[:16])),
		{Key: "event_time_unix_nano", Value: otlpValue{Int: stamp}},
	}
	if reason != "" {
		attrs = append(attrs, otlpString("sdf.session.reason", reason))
	}
	if cwd != "" {
		attrs = append(attrs, otlpString("sdf.session.cwd", cwd))
	}
	type obj = map[string]any
	return json.Marshal(obj{"resourceLogs": []obj{{
		"resource": obj{"attributes": []otlpAttr{otlpString("service.name", tool)}},
		"scopeLogs": []obj{{"logRecords": []obj{{
			"timeUnixNano": stamp,
			"eventName":    "sdf.session",
			"attributes":   attrs,
		}}}},
	}}})
}

// hookSpooledSession converts a flat session event that an older sdf
// spooled. An OTLP log passes through unchanged.
func hookSpooledSession(body []byte) ([]byte, bool) {
	var probe struct {
		ResourceLogs json.RawMessage `json:"resourceLogs"`
	}
	if json.Unmarshal(body, &probe) == nil && probe.ResourceLogs != nil {
		return body, true
	}
	out, err := hookSessionLog(body, time.Now())
	return out, err == nil
}
