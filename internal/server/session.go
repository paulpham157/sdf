package server

import (
	"bufio"
	"encoding/json"
	"net"
	"strings"
	"time"

	"github.com/paulpham157/sdf/internal/netlimit"
	"github.com/paulpham157/sdf/internal/otlp"
	"github.com/paulpham157/sdf/internal/record"
)

// sessionEvent is what an agent hook posts to /v1/sessions. Tool is the agent
// name the summary already classifies on (claude-code, codex, pi, grok). A
// hook file installed by an older sdf still posts grok-cli. That value is
// accepted and stored as sent so the session is not dropped; the summary
// maps it to grok when the row is read. The error text does not list it.
// A post whose tool is a removed agent is rejected. Rows already stored
// under that service name stay in the database.
// Edge is open or close. Reason is whatever the agent said about why, and is
// empty when the agent has nothing to say.
type sessionEvent struct {
	Tool      string `json:"tool"`
	SessionID string `json:"session_id"`
	Edge      string `json:"edge"`
	Reason    string `json:"reason"`
	// Cwd is the working directory the hook read from the agent. Only the
	// Grok Build hook sends it, because Grok's telemetry has none. It is
	// stored as sdf.session.cwd and the summary treats it as the session's
	// working directory.
	Cwd string `json:"cwd"`
}

// handleSession reads one hook event and stores it. The body is the hook's own
// JSON, not an OTLP export, so it never reaches the OTLP decoder. A body the
// collector cannot use is a 400 and stores nothing. A hook that posts nothing
// useful still gets a response, so the agent is never blocked on it.
func (s *Server) handleSession(conn net.Conn, reader *bufio.Reader, writer *bufio.Writer, headers []header, method, path string, closeAfter bool, plan *bodyPlan, hold *netlimit.Hold, actor string) (bool, error) {
	body, err := s.readBody(reader, plan, hold)
	if err != nil {
		return s.writeBodyError(conn, writer, method, path, err, closeAfter)
	}
	// The hook posts application/json. text/plain is a CORS simple type, so a
	// page could submit this JSON without a preflight if the type were ignored.
	media, ok := otlp.HTTPMedia(headerGet(headers, "Content-Type"))
	if !ok || media != "application/json" {
		s.reply(conn, writer, 415, "text/plain", []byte("unsupported media type"), closeAfter)
		s.logRequest(method, path, 415)
		return closeAfter, nil
	}
	rec, err := sessionRecord(body, time.Now())
	if err != nil {
		return s.writeBodyError(conn, writer, method, path, err, closeAfter)
	}
	if err := s.beginHTTPCommit(conn); err != nil {
		s.reply(conn, writer, 503, "text/plain", []byte(MsgStopping), true)
		s.logRequest(method, path, 503)
		return true, nil
	}
	prepared, err := s.Store.PrepareInsert([]record.Record{rec})
	if err != nil {
		return s.writeInsertResult(conn, writer, method, path, err)
	}
	if err := s.submit(prepared.WithActor(actor)); err != nil {
		return s.writeInsertResult(conn, writer, method, path, err)
	}
	s.reply(conn, writer, 200, "application/json", []byte("{}"), closeAfter)
	s.logRequest(method, path, 200)
	return closeAfter, nil
}

// sessionRecord turns one hook event into the log record the summary reads.
// The name is sdf.session.open or sdf.session.close, the session id is set, and
// service.name is the tool, so the record lands in that session at ingest and
// ToolOf classifies it. The timestamp is the collector's clock, because a hook
// reports the moment it fired and the agents do not send their own.
func sessionRecord(body []byte, now time.Time) (record.Record, error) {
	var ev sessionEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		return record.Record{}, &bodyStatus{400, "could not parse session event"}
	}
	ev.Tool = strings.TrimSpace(ev.Tool)
	ev.SessionID = strings.TrimSpace(ev.SessionID)
	ev.Edge = strings.TrimSpace(ev.Edge)
	ev.Reason = strings.TrimSpace(ev.Reason)
	ev.Cwd = strings.TrimSpace(ev.Cwd)
	switch ev.Tool {
	case "claude-code", "codex", "pi", "grok", "grok-cli":
	default:
		return record.Record{}, &bodyStatus{400, "session event tool must be claude-code, codex, pi, or grok"}
	}
	if ev.SessionID == "" {
		return record.Record{}, &bodyStatus{400, "session event requires a session_id"}
	}
	var name string
	switch ev.Edge {
	case "open":
		name = "sdf.session.open"
	case "close":
		name = "sdf.session.close"
	default:
		return record.Record{}, &bodyStatus{400, "session event edge must be open or close"}
	}
	attrs := map[string]any{"session.id": ev.SessionID}
	if ev.Reason != "" {
		attrs["sdf.session.reason"] = ev.Reason
	}
	if ev.Cwd != "" {
		if len(ev.Cwd) > 4096 || strings.ContainsAny(ev.Cwd, "\x00\n\r") {
			return record.Record{}, &bodyStatus{400, "session event cwd must be one line of at most 4096 bytes"}
		}
		attrs["sdf.session.cwd"] = ev.Cwd
	}
	return record.Record{
		Signal:       "logs",
		ServiceName:  record.Str(ev.Tool),
		SessionID:    record.Str(ev.SessionID),
		Name:         record.Str(name),
		TimeUnixNano: record.Int64(now.UnixNano()),
		Attributes:   attrs,
		Resource:     map[string]any{"service.name": ev.Tool},
	}, nil
}
