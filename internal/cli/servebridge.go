package cli

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"syscall"

	"github.com/paulpham157/sdf/internal/netlimit"
	"github.com/paulpham157/sdf/internal/store"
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

// ApplyStoreContent parses --store-content or SDF_STORE_CONTENT and, when
// it is on, keeps that text on db. A bad value is already printed.
func ApplyStoreContent(db *store.Store, opts ServeOpts, getenv func(string) string, stderr io.Writer) int {
	flag := opts.StoreContent
	source := "--store-content"
	if !opts.ContentSet {
		flag, source = getenv("SDF_STORE_CONTENT"), "SDF_STORE_CONTENT"
	}
	content, err := parseStoreContent(flag)
	if err != nil {
		fmt.Fprintf(stderr, "sdf serve: %s: %s\n", source, displayErr(err))
		return 2
	}
	if content.on() {
		db.KeepContent(content.keep())
		fmt.Fprintf(stderr, "sdf serve: storing prompt, response, tool, and error text for %s (%s); rows are marked sdf.content=kept\n", content.describe(), source)
	}
	return 0
}

// ReadSessionsFrom resolves --read-sessions and SDF_READ_SESSIONS.
func ReadSessionsFrom(opts ServeOpts, getenv func(string) string) (bool, string, int) {
	return resolveReadSessions(opts, getenv)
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
// holds rows from before content was dropped by default.
func WarnUnscrubbed(db *store.Store, path string, stderr io.Writer) {
	warnUnscrubbed(db, path, stderr)
}
