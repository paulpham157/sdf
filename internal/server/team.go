package server

import (
	"bufio"
	"net"
	"net/url"
	"regexp"
	"strings"

	"github.com/paulpham157/sdf/internal/netlimit"
	"github.com/paulpham157/sdf/internal/otlp"
)

// Team is the per-user authorization sdf-server installs. A Server with a
// nil Team is the solo receiver and keeps its behavior.
type Team interface {
	// Authorize checks an Authorization header for one route. It returns
	// the actor and 0, or a refusal status (401, 403, or 503).
	Authorize(authorization, method, path string) (actor string, status int)
	// Handles reports whether method and path are an API route.
	Handles(method, path string) bool
	// Serve answers an API route Authorize admitted.
	Serve(req TeamRequest) TeamResponse
}

// TeamRequest is one admitted API request.
type TeamRequest struct {
	Actor  string
	Method string
	Path   string
	Query  url.Values
	Accept string
	Body   []byte
}

// TeamResponse is the answer to a TeamRequest.
type TeamResponse struct {
	Status      int
	ContentType string
	Body        []byte
}

// IsIngest reports whether path stores telemetry.
func IsIngest(path string) bool {
	_, ok := writePaths[path]
	return ok
}

func teamMessage(status int) string {
	switch status {
	case 401:
		return "unauthorized"
	case 403:
		return "forbidden: token lacks the required scope"
	default:
		return "auth unavailable"
	}
}

func (s *Server) teamAuthorize(headers []header, method, path string) (string, int) {
	n := 0
	for _, h := range headers {
		if strings.EqualFold(h.name, "Authorization") {
			n++
		}
	}
	raw := headerGet(headers, "Authorization")
	if n != 1 {
		raw = ""
	}
	return s.Team.Authorize(raw, method, path)
}

func (s *Server) serveTeam(conn net.Conn, reader *bufio.Reader, writer *bufio.Writer, headers []header, hold *netlimit.Hold, actor, method, path, query string, closeAfter bool) (bool, error) {
	q, err := url.ParseQuery(query)
	if err != nil {
		return s.refuse(conn, reader, writer, method, path, 400, "invalid query")
	}
	var plan bodyPlan
	if err := s.acceptBody(headers, hold, &plan); err != nil {
		return s.writeBodyError(conn, writer, method, path, err, true)
	}
	if expect100(headers) {
		if err := s.writeContinue(conn, writer); err != nil {
			return true, err
		}
	}
	body, err := s.readBody(reader, &plan, hold)
	if err != nil {
		return s.writeBodyError(conn, writer, method, path, err, closeAfter)
	}
	if method == "POST" {
		if media, ok := otlp.HTTPMedia(headerGet(headers, "Content-Type")); !ok || media != "application/json" {
			s.reply(conn, writer, 415, "text/plain", []byte("unsupported media type"), closeAfter)
			s.logRequest(method, path, 415)
			return closeAfter, nil
		}
		if body, err = s.decodeContentEncoding(body, headers, hold); err != nil {
			return s.writeBodyError(conn, writer, method, path, err, closeAfter)
		}
		if err := s.beginHTTPCommit(conn); err != nil {
			s.reply(conn, writer, 503, "text/plain", []byte(MsgStopping), true)
			s.logRequest(method, path, 503)
			return true, nil
		}
	}
	resp := s.Team.Serve(TeamRequest{Actor: actor, Method: method, Path: path, Query: q, Accept: headerGet(headers, "Accept"), Body: body})
	s.reply(conn, writer, resp.Status, resp.ContentType, resp.Body, closeAfter)
	s.logRequest(method, path, resp.Status)
	return closeAfter, nil
}

var tokenInPath = regexp.MustCompile(`sdf_[a-z]_[A-Za-z0-9]+_[A-Za-z0-9]+`)
