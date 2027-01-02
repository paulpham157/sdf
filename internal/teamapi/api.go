package teamapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/paulpham157/sdf/internal/auth"
	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decision/brief"
	"github.com/paulpham157/sdf/internal/server"
	"github.com/paulpham157/sdf/internal/store"
	"github.com/paulpham157/sdf/internal/summary"
)

// SummaryFunc renders the summary for the given query.
type SummaryFunc func(q url.Values, asJSON bool) ([]byte, error)

// API implements server.Team.
type API struct {
	Auth    *auth.Verifier
	Store   *store.Store
	Summary SummaryFunc
	Log     io.Writer

	// writes serializes the duplicate check and the insert after it.
	writes sync.Mutex
}

var routes = map[string]string{
	"GET " + PathBrief:        auth.ScopeQuery,
	"GET " + PathSummary:      auth.ScopeQuery,
	"GET " + PathDecisions:    auth.ScopeQuery,
	"POST " + PathDecisions:   auth.ScopeModerate,
	"POST " + PathEdges:       auth.ScopeModerate,
	"POST " + PathRetractions: auth.ScopeModerate,
}

// Handles reports an API route.
func (a *API) Handles(method, path string) bool {
	_, ok := routes[method+" "+path]
	return ok
}

// Authorize verifies the bearer token and the scope the route needs.
func (a *API) Authorize(authorization, method, path string) (string, int) {
	p, err := a.Auth.Verify(auth.Bearer(authorization))
	if errors.Is(err, auth.ErrUnauthenticated) {
		return "", 401
	}
	if err != nil {
		a.logf("auth lookup: %v", err)
		return "", 503
	}
	scope := routes[method+" "+path]
	if server.IsIngest(path) {
		scope = auth.ScopeIngest
	}
	if scope != "" && !p.Can(scope) {
		return "", 403
	}
	return p.ID, 0
}

func (a *API) logf(format string, args ...any) {
	if a.Log != nil {
		fmt.Fprintf(a.Log, "sdf-server: "+format+"\n", args...)
	}
}

func fail(status int, msg string) server.TeamResponse {
	return server.TeamResponse{Status: status, ContentType: "text/plain", Body: []byte(msg)}
}

func (a *API) internal(err error) server.TeamResponse {
	a.logf("%v", err)
	if store.SQLiteLock(err) {
		return fail(503, "database is locked")
	}
	return fail(500, "store error")
}

func (a *API) encode(v any) server.TeamResponse {
	var buf bytes.Buffer
	if err := summary.EncodeJSON(&buf, v); err != nil {
		return a.internal(err)
	}
	return server.TeamResponse{Status: 200, ContentType: "application/json", Body: buf.Bytes()}
}

// Serve answers one admitted request.
func (a *API) Serve(r server.TeamRequest) server.TeamResponse {
	switch r.Method + " " + r.Path {
	case "GET " + PathDecisions:
		g, err := decision.LoadWithActors(a.Store)
		if err != nil {
			return a.internal(err)
		}
		return a.encode(g)
	case "GET " + PathBrief:
		return a.brief(r.Query)
	case "GET " + PathSummary:
		asJSON := !strings.HasPrefix(r.Accept, "text/plain")
		body, err := a.Summary(r.Query, asJSON)
		if err != nil {
			return a.internal(err)
		}
		ct := "application/json"
		if !asJSON {
			ct = "text/plain; charset=utf-8"
		}
		return server.TeamResponse{Status: 200, ContentType: ct, Body: body}
	case "POST " + PathDecisions:
		var in DecisionRequest
		if json.Unmarshal(r.Body, &in) != nil {
			return fail(400, "could not parse decision JSON")
		}
		return a.add(r.Actor, in)
	case "POST " + PathEdges:
		var in EdgeRequest
		if json.Unmarshal(r.Body, &in) != nil {
			return fail(400, "could not parse edge JSON")
		}
		return a.link(r.Actor, in)
	case "POST " + PathRetractions:
		var in RetractRequest
		if json.Unmarshal(r.Body, &in) != nil {
			return fail(400, "could not parse retraction JSON")
		}
		_, err := decision.Retract(a.Store, decision.RetractInput{ID: in.ID, Reason: in.Reason, RetractedBy: in.RetractedBy})
		if errors.Is(err, decision.ErrAlreadyRetracted) {
			return a.encode(WriteResponse{ID: in.ID, ActorID: r.Actor, Duplicate: true})
		}
		if err != nil {
			return a.refused(err)
		}
		return a.encode(WriteResponse{ID: in.ID, ActorID: r.Actor})
	}
	return fail(404, "not found")
}

func limit(q url.Values, name string, def int) (int, error) {
	v := q.Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < -1 {
		return 0, fmt.Errorf("%s must be an integer of -1 or more", name)
	}
	return n, nil
}

func (a *API) brief(q url.Values) server.TeamResponse {
	items, err := limit(q, "max_items", 15)
	if err != nil {
		return fail(400, err.Error())
	}
	size, err := limit(q, "max_bytes", 2048)
	if err != nil {
		return fail(400, err.Error())
	}
	g, err := decision.LoadWithActors(a.Store)
	if err != nil {
		return a.internal(err)
	}
	res := brief.Select(g, items, size, brief.JSONBytes)
	return server.TeamResponse{Status: 200, ContentType: "application/json", Body: brief.JSONBytes(res)}
}

func (a *API) refused(err error) server.TeamResponse {
	if store.SQLiteLock(err) {
		return a.internal(err)
	}
	msg := err.Error()
	if strings.Contains(msg, "UNIQUE constraint failed") {
		return fail(409, "decision id already recorded")
	}
	return fail(400, msg)
}

// syncFields validates the dedup key and the time a sync carries.
func syncFields(key, at string) (string, error) {
	if key == "" {
		return "", nil
	}
	if len(key) > 128 {
		return "", errors.New("dedup_key is longer than 128 bytes")
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return "", errors.New("dedup_key must be printable ASCII")
		}
	}
	if at == "" {
		return "", nil
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return "", errors.New("recorded_at must be RFC3339")
	}
	return t.UTC().Format("2006-01-02T15:04:05.000000-07:00"), nil
}

func (a *API) add(actor string, in DecisionRequest) server.TeamResponse {
	at, err := syncFields(in.DedupKey, in.RecordedAt)
	if err != nil {
		return fail(400, err.Error())
	}
	rec := decision.RecordInput{
		ID: in.ID, Statement: in.Statement, Status: in.Status, Source: in.Source,
		DecidedBy: in.DecidedBy, DecidedBySource: in.DecidedBySource,
		Alternatives: in.Alternatives, Reason: in.Reason, Category: in.Category,
		Paths: in.Paths, ActorID: actor, DedupKey: in.DedupKey, RecordedAt: at,
	}
	if strings.TrimSpace(rec.DecidedBy) == "" && decision.ValidDecidedBy(actor) && !decision.LegacyDecidedBy(strings.ToLower(actor)) {
		rec.DecidedBy, rec.DecidedBySource = actor, ""
	}
	if err := decision.ValidateRecord(rec); err != nil {
		return fail(400, err.Error())
	}
	a.writes.Lock()
	defer a.writes.Unlock()
	if resp, done := a.seen(false, in.DedupKey, in.ID, actor); done {
		return resp
	}
	out, err := decision.Add(a.Store, rec)
	if errors.Is(err, store.ErrDuplicateDedupKey) {
		return a.encode(WriteResponse{ID: in.ID, ActorID: actor, Duplicate: true})
	}
	if err != nil {
		return a.refused(err)
	}
	return a.encode(WriteResponse{ID: out.ID, ActorID: actor})
}

func (a *API) seen(edge bool, key, id, actor string) (server.TeamResponse, bool) {
	if key == "" {
		return server.TeamResponse{}, false
	}
	dup, err := a.Store.DedupKeyStored(edge, key)
	if err != nil {
		return a.internal(err), true
	}
	if dup {
		return a.encode(WriteResponse{ID: id, ActorID: actor, Duplicate: true}), true
	}
	return server.TeamResponse{}, false
}

func (a *API) link(actor string, in EdgeRequest) server.TeamResponse {
	at, err := syncFields(in.DedupKey, in.RecordedAt)
	if err != nil {
		return fail(400, err.Error())
	}
	edge := decision.EdgeInput{
		Relation: in.Relation, From: in.From, To: in.To,
		ActorID: actor, DedupKey: in.DedupKey, RecordedAt: at,
		KnownLocal: in.DedupKey != "",
	}
	if in.DedupKey == "" {
		// The server cannot inspect the client's checkout. A full commit
		// id is accepted and stays unverified.
		for _, end := range []decision.Endpoint{in.From, in.To} {
			if sha, ok := decision.FullCommitSHA(end.Ref); ok && end.Kind == decision.KindCommit {
				edge.Exists = append(edge.Exists, sha)
			}
		}
	}
	a.writes.Lock()
	defer a.writes.Unlock()
	if resp, done := a.seen(true, in.DedupKey, "", actor); done {
		return resp
	}
	_, warnings, err := decision.LinkWithWarnings(a.Store, edge)
	if in.DedupKey != "" && (errors.Is(err, decision.ErrDuplicateEdge) || errors.Is(err, store.ErrDuplicateDedupKey)) {
		return a.encode(WriteResponse{ActorID: actor, Duplicate: true})
	}
	if err != nil {
		return a.refused(err)
	}
	return a.encode(WriteResponse{ActorID: actor, Warnings: warnings})
}
