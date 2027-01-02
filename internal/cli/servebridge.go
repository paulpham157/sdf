package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/paulpham157/sdf/internal/netlimit"
	"github.com/paulpham157/sdf/internal/pricing"
	"github.com/paulpham157/sdf/internal/store"
	"github.com/paulpham157/sdf/internal/summary"
)

// ResolveLimits turns the parsed limit flags and SDF_* variables into the
// listener limits.
func ResolveLimits(opts ServeOpts, getenv func(string) string) (netlimit.Limits, error) {
	return opts.Limits.resolve(getenv)
}

// LoopbackExempt reports that a loopback bind should skip the per-address
// cap because the operator did not set one.
func LoopbackExempt(opts ServeOpts, getenv func(string) string) bool {
	return !opts.Limits.perIPExplicit(getenv)
}

// ResolveServeToken resolves --otlp-token, --otlp-token-file, and the
// matching environment variables. The error text is already written.
func ResolveServeToken(opts ServeOpts, getenv func(string) string, stderr io.Writer) (string, int) {
	return resolveServeOTLPToken(opts.OTLPToken, opts.TokenSet, opts.OTLPTokenFile, opts.TokenFileSet, getenv, stderr)
}

// ApplyStoreContent refuses the removed SDF_STORE_CONTENT variable.
func ApplyStoreContent(db *store.Store, opts ServeOpts, getenv func(string) string, stderr io.Writer) int {
	_ = db
	_ = opts
	if getenv != nil && strings.TrimSpace(getenv("SDF_STORE_CONTENT")) != "" {
		fmt.Fprintln(stderr, selectiveAlwaysOn)
		return 2
	}
	return 0
}

// ReadSessionsFrom resolves --read-sessions and SDF_READ_SESSIONS.
// Session reading is always on. The old flag is accepted and ignored.
func ReadSessionsFrom(opts ServeOpts, getenv func(string) string) (bool, string, int) {
	return resolveReadSessions(opts, getenv)
}

// NoteReadSessionsDeprecated prints one line when a deprecated
// read-sessions setting was present. Reading stays on either way.
// sdf-server uses this path, so the prefix is sdf-server.
func NoteReadSessionsDeprecated(opts ServeOpts, getenv func(string) string, log io.Writer) {
	noteReadSessionsDeprecatedAs("sdf-server", opts, getenv, log)
}

// StartSessionReader scans the process home until the returned function runs.
func StartSessionReader(db *store.Store, log io.Writer) func() {
	return startSessionReader(db, log)
}

// ServerListenError names the port that is taken for a process that binds
// HTTP, gRPC, and the UI. The prefix stays "sdf serve:".
func ServerListenError(err error, httpPort, grpcPort int, uiAddr string) string {
	if !errors.Is(err, syscall.EADDRINUSE) {
		return "sdf serve: " + err.Error()
	}
	addr := ""
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Addr != nil {
		addr = opErr.Addr.String()
	}
	_, port, splitErr := net.SplitHostPort(addr)
	if splitErr != nil {
		return "sdf serve: " + err.Error() + ". Another sdf serve may be running; stop it or choose other ports with --port, --grpc-port, and --ui-addr."
	}
	_, uiPort, _ := net.SplitHostPort(uiAddr)
	var what, fix string
	switch port {
	case strconv.Itoa(httpPort):
		what = "OTLP/HTTP"
		fix = "choose another with --port PORT, and point agents at it with sdf init <agent> --port PORT"
	case strconv.Itoa(grpcPort):
		what = "OTLP/gRPC"
		fix = "choose another with --grpc-port PORT, and point agents at it with sdf init <agent> --grpc-port PORT"
	case uiPort:
		what = "UI"
		fix = "choose another with --ui-addr 127.0.0.1:PORT, or run without the UI with --no-ui"
	default:
		return "sdf serve: " + err.Error() + ". Another sdf serve may be running; stop it or choose other ports with --port, --grpc-port, and --ui-addr."
	}
	return fmt.Sprintf("sdf serve: %s port %s (%s) is already in use. Another sdf serve or OTLP collector may be running there. Stop it, or %s.", what, port, addr, fix)
}

// DisplayErr quotes an error that may embed a user path.
func DisplayErr(err error) string { return displayErr(err) }

// DisplayPath quotes a path for an error line.
func DisplayPath(path string) string { return displayPath(path) }

// WarnUnscrubbed prints the serve-start warning when the database still
// holds rows written before selective storage kept only these fields.
func WarnUnscrubbed(db *store.Store, path string, stderr io.Writer) {
	warnUnscrubbed(db, path, stderr)
}

// ServerSummary renders sdf summary for GET /v1/summary with the server's
// own --prices, --repo, --github, and --budget.
func ServerSummary(db *store.Store, opts ServeOpts, q url.Values, asJSON bool, stderr io.Writer) ([]byte, error) {
	budget, err := summary.LoadBudget(opts.Budget)
	if err != nil {
		return nil, err
	}
	prices, err := pricing.ResolveCatalog(opts.Prices)
	if err != nil {
		return nil, err
	}
	records, err := db.Load()
	if err != nil {
		return nil, err
	}
	warns, err := db.PathWriteWarnings(time.Hour)
	if err != nil {
		return nil, err
	}
	var session *string
	if q.Has("session") {
		v := q.Get("session")
		session = &v
	}
	report := buildSummary(records, warns, q.Get("all_spans") == "1", prices, opts.Repo, opts.GitHub, session, stderr)
	summary.ApplyBudget(&report, budget)
	if !asJSON {
		return []byte(summary.Format(report)), nil
	}
	var buf bytes.Buffer
	err = summary.WriteJSON(&buf, report)
	return buf.Bytes(), err
}
