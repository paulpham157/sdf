// Package ui is the local read-only session browser.
//
// It listens on its own address, 127.0.0.1:4320 by default, and does not
// follow the OTLP bind address. sdf-server --host 0.0.0.0 therefore exposes
// the receivers without exposing this page. The HTML, stylesheets, script, and
// favicons are embedded in the binary. Nothing on the page is loaded from the
// network. tokens.css is a byte-identical copy of design/tokens.css.
//
// Every route checks Host before the handler runs. localhost, 127.0.0.1,
// and [::1] are allowed, plus the host --ui-addr bound. The port may be
// omitted; a port that is present has to be the bound port. Any other host
// is 403, including static files, so a name that rebinds onto the loopback
// address cannot read the summary or trigger a GitHub lookup.
//
// GET /api/summary is the sdf summary JSON document: summary.SummarizeWith
// with the default span view, then outcome.Attach (outcome.Summarize). GET
// /api/snapshot is that same report arranged for the page, including
// activity_by_day (sessions and computed cost by UTC day). The summary is
// cached for the current records snapshot and price catalog, so a repeat
// request does not read every record again. An insert or a content scrub
// advances that snapshot and the next request recomputes. Outcomes are
// attached on every request. CPAO is attached with them: computed cost
// divided by unique accepted outcomes (policy github_merge_tree). The live
// path does not supply acceptance evidence yet, so the status is none, the
// reason is that evidence was not supplied, and the page shows "not yet"
// next to the policy name with the note that it is not computed in this
// view. GET /api/decisions reads the append-only
// decision records; it is empty when none have been recorded, and it is
// not part of the summary. GET /api/decisions/graph arranges those records
// into chapters for the Decisions tab (see package decisiongraph), over
// the same report without the budget, as sdf decision graph builds it.
// GET /api/overview-charts is the decision-recall and unlinked-gap series
// for the overview, built with store.OpenReadOnly so it does not hold the
// writer mutex (issue #272). The summary and the snapshot use their own
// read-only connection too. Requests that arrive while a report is being
// built share it when it covers the snapshot they observed, so one page
// load makes one round of GitHub calls, not one per route. Computed cost
// the summary marks unknown is returned without a USD value. A budget
// file, when one is configured, adds a comparison of computed session cost
// with one local ceiling. The comparison is reported only. GET
// /api/snapshot returns one page of sessions. The default page holds 20.
// The response names the total and leaves the other pages out. GET and
// POST /api/recall/review read and update the gitignored review file when
// SDF_RECALL_REVIEW names it. That write does not insert a decision or an
// edge, and it does not call GitHub. No route writes the store.
package ui

import (
	"bytes"
	"context"
	"crypto/tls"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decisiongraph"
	"github.com/paulpham157/sdf/internal/httphost"
	"github.com/paulpham157/sdf/internal/netlimit"
	"github.com/paulpham157/sdf/internal/pricing"
	"github.com/paulpham157/sdf/internal/store"
	"github.com/paulpham157/sdf/internal/summary"
)

// DefaultAddr is the UI listen address. It is loopback, and it is not the
// OTLP port.
const DefaultAddr = "127.0.0.1:4320"

// defaultSessionPage is how many sessions one GET /api/snapshot response
// holds when the request omits limit.
const defaultSessionPage = 20

// maxSessionPage is the largest limit the session list accepts.
const maxSessionPage = 200

const csp = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'none'; font-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// uiWriteTimeout includes handler time, and a --github refresh calls the
// GitHub API inside the handler, so the write budget is long enough for
// a few of those calls. Header, read, and idle timeouts come from
// netlimit so they match the OTLP receiver.
const uiWriteTimeout = 3 * time.Minute

//go:embed assets/index.html assets/tokens.css assets/app.css assets/app.js assets/favicon.svg assets/favicon.ico
var assetFS embed.FS

// Config is the read-only view over one store.
// Prices, Repo, and GitHub match the sdf summary flags of the same names.
// GitHub false does not query pull requests; accepted stays unknown.
// Budget is a path to one local ceiling file. Empty means no budget, and
// the report stays as it is without one.
type Config struct {
	Addr   string
	Store  *store.Store
	Prices string
	Repo   string
	GitHub bool
	Budget string
	// Log receives a line when a response cannot be encoded. Nil is
	// os.Stderr.
	Log io.Writer
	// MaxConns, MaxConnsPerIP, and the timeouts match the OTLP receiver.
	// Zero uses the same defaults. The write timeout stays long enough
	// for a --github refresh and is not taken from ReadTimeout.
	MaxConns          int
	MaxConnsPerIP     int
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	IdleTimeout       time.Duration
	// Auth, when set, requires a token or a login session.
	Auth Authenticator
	// TLS, when set, serves the UI over HTTPS.
	TLS *tls.Config
}

type uiConnKey struct{}

// Server is the UI listener.
type Server struct {
	ln      net.Listener
	http    *http.Server
	warning string
	h       *handler
	secure  bool

	phaseMu sync.Mutex
	// conns maps an admitted connection to whether it is still reading.
	// Shutdown closes the ones that are. A handler that has started is left
	// to finish so http.Shutdown can write its response.
	conns map[net.Conn]bool
	// blockHandler, when set, runs after the connection is marked in the
	// handler and before the route. Tests use it. It is not set in production.
	blockHandler func(context.Context)
}

// Start listens and serves until Shutdown. A non-loopback address returns a
// server and a warning; the caller prints the warning. The bound URL may
// differ from Addr when the port is 0.
func Start(cfg Config) (*Server, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("store is required")
	}
	addr, host, err := normalizeAddr(cfg.Addr)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	lnHost, lnPort, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	logw := cfg.Log
	if logw == nil {
		logw = os.Stderr
	}
	h := &handler{
		log:    logw,
		store:  cfg.Store,
		prices: cfg.Prices,
		repo:   cfg.Repo,
		github: cfg.GitHub,
		budget: cfg.Budget,
		port:   lnPort,
		hosts:  []string{host, lnHost},
		mux:    http.NewServeMux(),
		gate:   newGate(cfg.Auth),
	}
	h.routes()
	hdr, read, idle, maxConns, maxPerIP, err := cfg.listenerLimits()
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	wrapped := netlimit.Wrap(ln, maxConns, maxPerIP)
	srv := &Server{ln: ln, warning: bindWarning(host), h: h}
	httpSrv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// The handler has the request. Leave the connection out of the
			// set Shutdown closes, so an in-flight response can finish.
			if c, ok := r.Context().Value(uiConnKey{}).(net.Conn); ok {
				srv.noteConn(c, false)
			}
			if fn := srv.handlerBlock(); fn != nil {
				fn(r.Context())
			}
			h.ServeHTTP(w, r)
		}),
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, uiConnKey{}, c)
		},
		ConnState: func(c net.Conn, state http.ConnState) {
			switch state {
			case http.StateNew, http.StateActive, http.StateIdle:
				srv.noteConn(c, true)
			case http.StateClosed, http.StateHijacked:
				srv.dropConn(c)
			}
		},
		ReadHeaderTimeout: hdr,
		ReadTimeout:       read,
		WriteTimeout:      uiWriteTimeout,
		IdleTimeout:       idle,
		MaxHeaderBytes:    1 << 20,
	}
	srv.http = httpSrv
	var serveLn net.Listener = wrapped
	if cfg.Auth != nil {
		srv.warning = ""
	}
	if cfg.TLS != nil {
		wrapped.Silent = true
		srv.secure = true
		httpSrv.ErrorLog = log.New(io.Discard, "", 0)
		serveLn = tls.NewListener(wrapped, cfg.TLS.Clone())
	}
	go func() { _ = httpSrv.Serve(serveLn) }()
	return srv, nil
}

// listenerLimits fills the same defaults the OTLP receiver uses. A
// negative value is rejected. The per-address cap is never above the
// total cap.
func (cfg Config) listenerLimits() (hdr, read, idle time.Duration, maxConns, maxPerIP int, err error) {
	hdr = cfg.ReadHeaderTimeout
	if hdr == 0 {
		hdr = netlimit.DefaultReadHeaderTimeout
	}
	read = cfg.ReadTimeout
	if read == 0 {
		read = netlimit.DefaultReadTimeout
	}
	idle = cfg.IdleTimeout
	if idle == 0 {
		idle = netlimit.DefaultIdleTimeout
	}
	maxConns = cfg.MaxConns
	if maxConns == 0 {
		maxConns = netlimit.DefaultMaxConns
	}
	maxPerIP = cfg.MaxConnsPerIP
	if maxPerIP == 0 {
		maxPerIP = netlimit.DefaultMaxConnsPerIP
	}
	if hdr < 0 || read < 0 || idle < 0 || maxConns < 1 || maxPerIP < 1 {
		return 0, 0, 0, 0, 0, fmt.Errorf("ui limits must be positive")
	}
	if maxPerIP > maxConns {
		maxPerIP = maxConns
	}
	return hdr, read, idle, maxConns, maxPerIP, nil
}

// URL is the browser address, including the trailing slash.
func (s *Server) URL() string {
	if s == nil || s.ln == nil {
		return ""
	}
	if s.secure {
		return "https://" + s.ln.Addr().String() + "/"
	}
	return "http://" + s.ln.Addr().String() + "/"
}

// BindWarning is set when the UI is not bound to a loopback address.
// Telemetry shown on the page can include prompts and paths.
func (s *Server) BindWarning() string {
	if s == nil {
		return ""
	}
	return s.warning
}

// Shutdown stops the listener. Connections that are still reading are
// closed so a stalled client cannot hold the process for the header
// timeout. A request whose handler has started is left to finish, and
// http.Shutdown waits for it. A nil server is a no-op.
func (s *Server) Shutdown(ctx context.Context) error {
	if s == nil || s.http == nil {
		return nil
	}
	s.closeReading()
	err := s.http.Shutdown(ctx)
	if s.h != nil {
		s.h.closeReadOnly()
	}
	return err
}

func (s *Server) handlerBlock() func(context.Context) {
	s.phaseMu.Lock()
	defer s.phaseMu.Unlock()
	return s.blockHandler
}

func (s *Server) noteConn(c net.Conn, reading bool) {
	s.phaseMu.Lock()
	if s.conns == nil {
		s.conns = map[net.Conn]bool{}
	}
	s.conns[c] = reading
	s.phaseMu.Unlock()
}

func (s *Server) dropConn(c net.Conn) {
	s.phaseMu.Lock()
	delete(s.conns, c)
	s.phaseMu.Unlock()
}

func (s *Server) closeReading() {
	s.phaseMu.Lock()
	var reading []net.Conn
	for c, still := range s.conns {
		if still {
			reading = append(reading, c)
		}
	}
	s.phaseMu.Unlock()
	for _, c := range reading {
		_ = c.Close()
	}
}

func normalizeAddr(addr string) (string, string, error) {
	if strings.TrimSpace(addr) == "" {
		addr = DefaultAddr
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", "", fmt.Errorf("ui address: %w", err)
	}
	if host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port), host, nil
}

func bindWarning(host string) string {
	if loopbackHost(host) {
		return ""
	}
	return "the UI has no authentication; binding beyond localhost exposes telemetry that can include prompts and paths"
}

func loopbackHost(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type handler struct {
	log    io.Writer
	store  *store.Store
	prices string
	repo   string
	github bool
	budget string
	port   string
	hosts  []string
	mux    *http.ServeMux
	gate   *gate

	flightMu sync.Mutex
	flight   *reportFlight // the report being built now, if any
	hooks    *reportHooks  // set by tests only; nil in production

	roMu  sync.Mutex
	ro    *store.Store // long-lived read-only connection; nil for an in-memory store
	cache summaryCache
}

// reportHooks lets a test see report sharing. beforeBuild runs when a
// build will read the records table, not when the cached summary is
// reused. joined runs when a request waits for a build already running.
// loadedRecords runs as that read starts. afterLoad runs after the rows
// are in memory and before the summary is cached.
type reportHooks struct {
	beforeBuild   func()
	joined        func()
	loadedRecords func()
	afterLoad     func()
}

// reportFlight is one report build that concurrent requests share.
// snap is the records snapshot the report was computed from. haveSnap is
// false when the file has no generation row.
type reportFlight struct {
	done     chan struct{}
	report   summary.Report
	cat      *pricing.Catalog
	snap     store.RecordSnapshot
	haveSnap bool
	err      error
}

func (h *handler) routes() {
	h.mux.HandleFunc("GET /{$}", h.page)
	h.mux.HandleFunc("GET /tokens.css", h.asset("assets/tokens.css", "text/css; charset=utf-8"))
	h.mux.HandleFunc("GET /app.css", h.asset("assets/app.css", "text/css; charset=utf-8"))
	h.mux.HandleFunc("GET /app.js", h.asset("assets/app.js", "text/javascript; charset=utf-8"))
	h.mux.HandleFunc("GET /favicon.ico", h.asset("assets/favicon.ico", "image/x-icon"))
	h.mux.HandleFunc("GET /favicon.svg", h.asset("assets/favicon.svg", "image/svg+xml; charset=utf-8"))
	h.mux.HandleFunc("GET /api/summary", h.summary)
	h.mux.HandleFunc("GET /api/snapshot", h.snapshot)
	h.mux.HandleFunc("GET /api/session", h.sessionByID)
	h.mux.HandleFunc("GET /api/recall/review", h.recallReview)
	h.mux.HandleFunc("POST /api/recall/review", h.saveRecallReview)
	h.mux.HandleFunc("GET /api/decisions", h.decisions)
	h.mux.HandleFunc("GET /api/decisions/graph", h.decisionGraph)
	h.mux.HandleFunc("GET /api/overview-charts", h.overviewCharts)
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", csp)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Cache-Control", "no-store")
	if !httphost.Allowed(r.Host, h.port, h.hosts...) {
		writeText(w, http.StatusForbidden, "forbidden")
		return
	}
	if h.gate != nil && h.serveAuth(w, r) {
		return
	}
	h.mux.ServeHTTP(w, r)
}

func (h *handler) page(w http.ResponseWriter, r *http.Request) {
	h.serveFile(w, r, "assets/index.html", "text/html; charset=utf-8")
}

func (h *handler) asset(name, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.serveFile(w, r, name, contentType)
	}
}

func (h *handler) serveFile(w http.ResponseWriter, r *http.Request, name, contentType string) {
	body, err := assetFS.ReadFile(name)
	if err != nil {
		writeText(w, http.StatusNotFound, "not found")
		return
	}
	w.Header().Set("Content-Type", contentType)
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(body)
}

func (h *handler) summary(w http.ResponseWriter, r *http.Request) {
	report, _, err := h.load()
	if err != nil {
		writeText(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	h.writeJSON(w, r, func(buf io.Writer) error { return summary.WriteJSON(buf, report) })
}

func (h *handler) snapshot(w http.ResponseWriter, r *http.Request) {
	report, cat, err := h.load()
	if err != nil {
		writeText(w, http.StatusInternalServerError, err.Error())
		return
	}
	table := ""
	if cat != nil {
		table = cat.Table
	}
	snap := BuildSnapshot(report, SnapshotMeta{GitHub: h.github, PriceTable: table})
	q, err := parseSessionQuery(r)
	if err != nil {
		writeText(w, http.StatusBadRequest, err.Error())
		return
	}
	paged := pageSnapshot(snap, q)
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	h.writeJSON(w, r, func(buf io.Writer) error { return summary.EncodeJSON(buf, paged) })
}

func (h *handler) sessionByID(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		writeText(w, http.StatusBadRequest, "id is required")
		return
	}
	report, cat, err := h.load()
	if err != nil {
		writeText(w, http.StatusInternalServerError, err.Error())
		return
	}
	table := ""
	if cat != nil {
		table = cat.Table
	}
	snap := BuildSnapshot(report, SnapshotMeta{GitHub: h.github, PriceTable: table})
	for _, view := range snap.Sessions {
		if view.Summary.SessionID == id {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusOK)
				return
			}
			v := view
			h.writeJSON(w, r, func(buf io.Writer) error { return summary.EncodeJSON(buf, v) })
			return
		}
	}
	writeText(w, http.StatusNotFound, "no session with that id")
}

// sessionQuery names one page, optional agent filter, and sort order for
// GET /api/snapshot and GET /api/recall/review.
type sessionQuery struct {
	limit  int
	offset int
	agent  string
	sort   string
	dir    int // -1 descending, +1 ascending
}

// parseSessionQuery reads limit, offset, agent, sort, and dir.
func parseSessionQuery(r *http.Request) (sessionQuery, error) {
	limit, offset, err := sessionPage(r)
	if err != nil {
		return sessionQuery{}, err
	}
	q := sessionQuery{
		limit:  limit,
		offset: offset,
		agent:  strings.TrimSpace(r.URL.Query().Get("agent")),
		sort:   strings.TrimSpace(r.URL.Query().Get("sort")),
	}
	if q.agent == "all" {
		q.agent = ""
	}
	if q.sort == "" {
		q.sort = "started"
	}
	switch q.sort {
	case "session", "agent", "started", "input", "output", "computed", "agent_cost", "outcome", "duration", "link", "model":
	default:
		return sessionQuery{}, fmt.Errorf("unsupported sort %q", q.sort)
	}
	dir := strings.TrimSpace(r.URL.Query().Get("dir"))
	switch dir {
	case "":
		if q.sort == "started" {
			q.dir = -1
		} else {
			q.dir = 1
		}
	case "asc":
		q.dir = 1
	case "desc":
		q.dir = -1
	default:
		return sessionQuery{}, fmt.Errorf("dir must be asc or desc")
	}
	return q, nil
}

// sessionPage reads limit and offset. An omitted limit is
// defaultSessionPage. An omitted offset is 0. A value that is not a
// non-negative integer, or a limit above maxSessionPage, is an error.
func sessionPage(r *http.Request) (int, int, error) {
	limit := defaultSessionPage
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxSessionPage {
			return 0, 0, fmt.Errorf("limit must be 1 to %d", maxSessionPage)
		}
		limit = n
	}
	offset := 0
	if raw := r.URL.Query().Get("offset"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return 0, 0, fmt.Errorf("offset must be 0 or greater")
		}
		offset = n
	}
	return limit, offset, nil
}

// pagedSnapshot is one page of the session list. Totals, agents, and
// activity stay on the whole report. Sessions holds only this page.
// Total is the count of sessions matching the active filter.
type pagedSnapshot struct {
	Sessions          []SessionView             `json:"sessions"`
	Total             int                       `json:"total"`
	Limit             int                       `json:"limit"`
	Offset            int                       `json:"offset"`
	Unattributed      []summary.Unattributed    `json:"unattributed"`
	MergedSessionCost summary.MergedSessionCost `json:"merged_session_cost"`
	CPAO              summary.CPAO              `json:"cpao"`
	Budget            *summary.BudgetStatus     `json:"budget,omitempty"`
	Totals            Totals                    `json:"totals"`
	Agents            []AgentRollup             `json:"agents"`
	GitHub            bool                      `json:"github"`
	PriceTable        string                    `json:"price_table,omitempty"`
	PriceSource       string                    `json:"price_source,omitempty"`
	PriceDate         string                    `json:"price_date,omitempty"`
	ActivityByDay     []ActivityDay             `json:"activity_by_day"`
	UndatedSessions   int                       `json:"undated_sessions"`
	PathWarnings      []summary.PathWarning     `json:"path_warnings,omitempty"`
}

func selectSessions(all []SessionView, q sessionQuery) []SessionView {
	filtered := make([]SessionView, 0, len(all))
	for _, view := range all {
		if q.agent != "" && sessionTool(view) != q.agent {
			continue
		}
		filtered = append(filtered, view)
	}
	slices.SortStableFunc(filtered, func(a, b SessionView) int {
		return compareSessionViews(a, b, q.sort, q.dir)
	})
	return filtered
}

func sessionTool(view SessionView) string {
	if view.Summary.Tool == "" {
		return "unknown"
	}
	return view.Summary.Tool
}

func compareSessionViews(a, b SessionView, key string, dir int) int {
	switch key {
	case "started":
		av, aok := parseOptionalBigInt(a.StartedUnixNano)
		bv, bok := parseOptionalBigInt(b.StartedUnixNano)
		return compareOptionalBigInt(av, aok, bv, bok, dir)
	case "duration":
		av, aok := amountFloat(a.Duration)
		bv, bok := amountFloat(b.Duration)
		return compareOptionalFloat(av, aok, bv, bok, dir)
	case "input":
		av, aok := amountFloat(a.InputTokens)
		bv, bok := amountFloat(b.InputTokens)
		return compareOptionalFloat(av, aok, bv, bok, dir)
	case "output":
		av, aok := amountFloat(a.OutputTokens)
		bv, bok := amountFloat(b.OutputTokens)
		return compareOptionalFloat(av, aok, bv, bok, dir)
	case "computed":
		av, aok := amountFloat(a.ComputedCostUSD)
		bv, bok := amountFloat(b.ComputedCostUSD)
		return compareOptionalFloat(av, aok, bv, bok, dir)
	case "agent_cost":
		av, aok := amountFloat(a.AgentReportedUSD)
		bv, bok := amountFloat(b.AgentReportedUSD)
		return compareOptionalFloat(av, aok, bv, bok, dir)
	case "outcome":
		av, aok := outcomeRank(a)
		bv, bok := outcomeRank(b)
		return compareOptionalInt(av, aok, bv, bok, dir)
	case "model":
		av, aok := firstModel(a)
		bv, bok := firstModel(b)
		return compareOptionalString(av, aok, bv, bok, dir)
	case "session":
		return compareStrings(a.Summary.SessionID, b.Summary.SessionID) * dir
	case "agent":
		return compareStrings(a.Summary.Tool, b.Summary.Tool) * dir
	case "link":
		al := a.LinkMethod
		if al == "" {
			al = "none"
		}
		bl := b.LinkMethod
		if bl == "" {
			bl = "none"
		}
		return compareStrings(al, bl) * dir
	default:
		return 0
	}
}

func parseOptionalBigInt(raw string) (*big.Int, bool) {
	if raw == "" {
		return nil, false
	}
	v, ok := new(big.Int).SetString(raw, 10)
	return v, ok
}

func compareOptionalBigInt(av *big.Int, aok bool, bv *big.Int, bok bool, dir int) int {
	if !aok && !bok {
		return 0
	}
	if !aok {
		return 1
	}
	if !bok {
		return -1
	}
	return av.Cmp(bv) * dir
}

func amountFloat(a Amount) (float64, bool) {
	if a.Status != "known" || a.Value == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(a.Value, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func compareOptionalFloat(av float64, aok bool, bv float64, bok bool, dir int) int {
	if !aok && !bok {
		return 0
	}
	if !aok {
		return 1
	}
	if !bok {
		return -1
	}
	if av < bv {
		return -1 * dir
	}
	if av > bv {
		return 1 * dir
	}
	return 0
}

func outcomeRank(view SessionView) (int, bool) {
	out := view.Summary.Outcome
	if out == nil || out.Status != "linked" {
		return 0, false
	}
	if out.Accepted == nil {
		return 1, true
	}
	if *out.Accepted {
		return 3, true
	}
	return 2, true
}

func compareOptionalInt(av int, aok bool, bv int, bok bool, dir int) int {
	if !aok && !bok {
		return 0
	}
	if !aok {
		return 1
	}
	if !bok {
		return -1
	}
	if av < bv {
		return -1 * dir
	}
	if av > bv {
		return 1 * dir
	}
	return 0
}

func firstModel(view SessionView) (string, bool) {
	if len(view.Summary.Models) == 0 || view.Summary.Models[0] == "" {
		return "", false
	}
	return view.Summary.Models[0], true
}

func compareOptionalString(av string, aok bool, bv string, bok bool, dir int) int {
	if !aok && !bok {
		return 0
	}
	if !aok {
		return 1
	}
	if !bok {
		return -1
	}
	return compareStrings(av, bv) * dir
}

func compareStrings(a, b string) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func slicePage[T any](items []T, limit, offset int) []T {
	total := len(items)
	from := offset
	if from > total {
		from = total
	}
	to := from + limit
	if to > total {
		to = total
	}
	out := make([]T, to-from)
	copy(out, items[from:to])
	return out
}

func pageSnapshot(snap Snapshot, q sessionQuery) pagedSnapshot {
	selected := selectSessions(snap.Sessions, q)
	return pagedSnapshot{
		Sessions:          slicePage(selected, q.limit, q.offset),
		Total:             len(selected),
		Limit:             q.limit,
		Offset:            q.offset,
		Unattributed:      snap.Unattributed,
		MergedSessionCost: snap.MergedSessionCost,
		CPAO:              snap.CPAO,
		Budget:            snap.Budget,
		Totals:            snap.Totals,
		Agents:            snap.Agents,
		GitHub:            snap.GitHub,
		PriceTable:        snap.PriceTable,
		PriceSource:       snap.PriceSource,
		PriceDate:         snap.PriceDate,
		ActivityByDay:     snap.ActivityByDay,
		UndatedSessions:   snap.UndatedSessions,
		PathWarnings:      snap.PathWarnings,
	}
}

func (h *handler) decisions(w http.ResponseWriter, r *http.Request) {
	graph, err := decision.Load(h.store)
	if err != nil {
		writeText(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	h.writeJSON(w, r, func(buf io.Writer) error { return decision.WriteJSON(buf, graph) })
}

// decisionGraph is the Decisions tab document: decisiongraph.Build over the
// decision records and the same summarized sessions GET /api/summary reads.
// sdf decision graph --json prints the same bytes for the same flags.
func (h *handler) decisionGraph(w http.ResponseWriter, r *http.Request) {
	// No budget: the graph does not show one, and a bad budget file must
	// not break this route. The same report sdf decision graph builds.
	report, _, err := h.report()
	if err != nil {
		writeText(w, http.StatusInternalServerError, err.Error())
		return
	}
	view, err := decisiongraph.FromStore(h.store, report)
	if err != nil {
		writeText(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	h.writeJSON(w, r, func(buf io.Writer) error { return decisiongraph.WriteJSON(buf, view) })
}

// overviewCharts is GET /api/overview-charts: decision-link recall and
// the unlinked commit/decision counts sdf decision audit reports, bucketed
// by UTC day. It opens a separate read-only connection to the same file
// (store.OpenReadOnly) and never calls Store.Load or holds the writer's
// mutex, so a long chart read does not block ingest (issue #272). Cost and
// session counts by day live on GET /api/snapshot as activity_by_day,
// computed from the report that handler already built.
func (h *handler) overviewCharts(w http.ResponseWriter, r *http.Request) {
	ro, err := store.OpenReadOnly(h.store.Path())
	if err != nil {
		writeText(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer ro.Close()
	doc, err := decision.Charts(ro, decision.AuditOptions{})
	if err != nil {
		writeText(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	h.writeJSON(w, r, func(buf io.Writer) error { return summary.EncodeJSON(buf, doc) })
}

// load is the report with the budget applied, for /api/summary and
// /api/snapshot.
func (h *handler) load() (summary.Report, *pricing.Catalog, error) {
	report, cat, err := h.report()
	if err != nil {
		return summary.Report{}, nil, err
	}
	budget, err := summary.LoadBudget(h.budget)
	if err != nil {
		return summary.Report{}, nil, err
	}
	// report is this caller's copy. ApplyBudget only sets report.Budget.
	summary.ApplyBudget(&report, budget)
	return report, cat, nil
}

// report is outcome.Summarize over the store, without the budget. The
// summary itself is reused while the records snapshot and the price
// catalog are unchanged, so a repeat request does not read every record.
// Outcomes are attached for each build, including a cache hit, so git and
// GitHub stay current. A request that arrives during a build shares that
// build when the build's snapshot covers the one this request observed,
// so one page load makes one round of git and GitHub lookups. A request
// that already observed a newer insert does not take an older build.
// The returned report is a deep copy of the cached value. A caller may
// write its slices and maps. The catalog pointer is shared and not written.
func (h *handler) report() (summary.Report, *pricing.Catalog, error) {
	floor, floorOK, err := h.probeSnapshot()
	if err != nil {
		return summary.Report{}, nil, err
	}
	// A build that started before this request's snapshot is discarded.
	// Eight attempts is the cap. Past that, the last report can be older
	// than the snapshot this request already observed, so it is not returned.
	for n := 0; n < 8; n++ {
		h.flightMu.Lock()
		if f := h.flight; f != nil {
			h.flightMu.Unlock()
			if h.hooks != nil {
				h.hooks.joined()
			}
			<-f.done
			if f.err != nil || !floorOK || !f.haveSnap || snapshotCovers(f.snap, floor) {
				return f.report, f.cat, f.err
			}
			continue
		}
		f := &reportFlight{done: make(chan struct{})}
		h.flight = f
		h.flightMu.Unlock()
		h.finishFlight(f, floor, floorOK)
		if f.err != nil || !floorOK || !f.haveSnap || snapshotCovers(f.snap, floor) {
			return f.report, f.cat, f.err
		}
	}
	return summary.Report{}, nil, fmt.Errorf("summary is stale: records snapshot %d (max id %d) was not read after 8 attempts", floor.Generation, floor.MaxID)
}

// finishFlight fills f and clears the in-flight slot even if the build
// panics, so a waiter is not left blocked on the done channel. The caller
// publishes f under h.flightMu before calling.
func (h *handler) finishFlight(f *reportFlight, floor store.RecordSnapshot, floorOK bool) {
	defer func() {
		h.flightMu.Lock()
		h.flight = nil
		h.flightMu.Unlock()
		close(f.done)
	}()
	f.report, f.cat, f.snap, f.haveSnap, f.err = h.summarizeCached(floor, floorOK)
}

// writeJSON runs encode into memory first, then sends the result with
// Content-Length. An encoding error is logged and answered with 500 and a
// short JSON error, never 200 with an empty or partial body (issue #267).
func (h *handler) writeJSON(w http.ResponseWriter, r *http.Request, encode func(io.Writer) error) {
	var buf bytes.Buffer
	if err := encode(&buf); err != nil {
		fmt.Fprintf(h.log, "sdf ui: %s %s: encode response: %v\n", r.Method, r.URL.Path, err)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		body, _ := json.Marshal(map[string]string{"error": "could not encode the response: " + err.Error()})
		_, _ = w.Write(append(body, '\n'))
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	_, _ = w.Write(buf.Bytes())
}

func writeText(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, msg)
}
