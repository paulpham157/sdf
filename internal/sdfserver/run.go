// Package sdfserver is the foreground process that listens for OTLP/HTTP,
// OTLP/gRPC, and the read-only UI. The sdf binary does not import it.
package sdfserver

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/paulpham157/sdf/internal/auth"
	"github.com/paulpham157/sdf/internal/cli"
	"github.com/paulpham157/sdf/internal/httphost"
	"github.com/paulpham157/sdf/internal/otlpgrpc"
	"github.com/paulpham157/sdf/internal/pricing"
	"github.com/paulpham157/sdf/internal/server"
	"github.com/paulpham157/sdf/internal/store"
	"github.com/paulpham157/sdf/internal/summary"
	"github.com/paulpham157/sdf/internal/teamapi"
	"github.com/paulpham157/sdf/internal/ui"
)

// Main runs sdf-server with args, which do not include the program name.
// It returns the process exit code.
func Main(args []string) int {
	return Run(args, os.Stdout, os.Stderr)
}

// Run parses args and serves HTTP, gRPC, and the UI until a signal.
func Run(args []string, stdout, stderr io.Writer) int {
	opts, code := cli.ParseServerArgs(args, stdout, stderr)
	if code == -1 {
		return 0
	}
	if code != 0 {
		return code
	}
	return serve(opts, stdout, stderr)
}

func serve(opts cli.ServeOpts, stdout, stderr io.Writer) int {
	host := opts.Host
	port := opts.Port
	grpcPort := opts.GRPCPort
	dbPath := opts.DBPath
	uiOn := opts.UIOn
	uiAddr := opts.UIAddr

	if opts.TokenSet || opts.TokenFileSet || strings.TrimSpace(os.Getenv("SDF_OTLP_TOKEN")) != "" || strings.TrimSpace(os.Getenv("SDF_OTLP_TOKEN_FILE")) != "" {
		fmt.Fprintln(stderr, "warning: sdf-server ignores the shared OTLP token; use `sdf token create` for per-user tokens")
	}
	lim, err := cli.ResolveLimits(opts, os.Getenv)
	if err != nil {
		fmt.Fprintf(stderr, "sdf serve: %s\n", err.Error())
		return 2
	}
	if httphost.ServeLoopback(host) && cli.LoopbackExempt(opts, os.Getenv) {
		lim.ExemptPerIP = true
	}
	tlsCfg, err := serverTLS(opts)
	if err != nil {
		fmt.Fprintf(stderr, "sdf-server: %s\n", cli.DisplayErr(err))
		return 1
	}
	if _, err := summary.LoadBudget(opts.Budget); err != nil {
		fmt.Fprintf(stderr, "sdf serve: %s\n", cli.DisplayErr(err))
		return 1
	}
	if uiOn {
		if _, err := pricing.ResolveCatalog(opts.Prices); err != nil {
			fmt.Fprintf(stderr, "sdf serve: %s\n", cli.DisplayErr(err))
			return 1
		}
	}
	lock, err := store.LockForServe(dbPath)
	if errors.Is(err, store.ErrLocked) {
		fmt.Fprintf(stderr, "sdf serve: sdf redact%s is rewriting %s; start sdf serve again when it finishes\n", store.LockHolder(dbPath), cli.DisplayPath(dbPath))
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "warning: cannot take the lock file %s (%s); sdf redact will not see this serve\n", cli.DisplayPath(store.LockPath(dbPath)), cli.DisplayErr(err))
	}
	defer lock.Release()
	db, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "sdf serve: %s\n", cli.DisplayErr(err))
		return 1
	}
	defer db.Close()
	// A second connection keeps token checks off the writer's mutex.
	authDB, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "sdf-server: %s\n", cli.DisplayErr(err))
		return 1
	}
	defer authDB.Close()
	verifier, err := auth.Open(authDB)
	if err != nil {
		fmt.Fprintf(stderr, "sdf-server: %s\n", cli.DisplayErr(err))
		return 1
	}
	cli.WarnUnscrubbed(db, dbPath, stderr)
	if code := cli.ApplyStoreContent(db, opts, os.Getenv, stderr); code != 0 {
		return code
	}
	cli.NoteReadSessionsDeprecated(opts, os.Getenv, stderr)
	stopSessions := cli.StartSessionReader(db, stderr)
	defer stopSessions()
	srv := &server.Server{
		Host:     host,
		HTTPPort: port,
		Store:    db,
		Team: &teamapi.API{
			Auth:  verifier,
			Store: db,
			Log:   stderr,
			Summary: func(q url.Values, asJSON bool) ([]byte, error) {
				return cli.ServerSummary(db, opts, q, asJSON, stderr)
			},
		},
		TLS:    tlsCfg,
		Limits: lim,
		Log:    stderr,
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sig)
	if err := srv.Start(); err != nil {
		fmt.Fprintln(stderr, cli.ServerListenError(err, port, grpcPort, uiAddr))
		return 1
	}
	defer srv.Shutdown()
	side, err := otlpgrpc.Attach(srv, host, grpcPort)
	if err != nil {
		fmt.Fprintln(stderr, cli.ServerListenError(err, port, grpcPort, uiAddr))
		return 1
	}
	var uiSrv *ui.Server
	if uiOn {
		uiSrv, err = ui.Start(ui.Config{
			Addr:              uiAddr,
			Store:             db,
			Prices:            opts.Prices,
			Repo:              opts.Repo,
			GitHub:            opts.GitHub,
			Budget:            opts.Budget,
			MaxConns:          lim.MaxConns,
			MaxConnsPerIP:     lim.MaxConnsPerIP,
			ReadHeaderTimeout: lim.ReadHeaderTimeout,
			ReadTimeout:       lim.ReadTimeout,
			IdleTimeout:       lim.IdleTimeout,
			Auth:              verifier,
			TLS:               tlsCfg,
		})
		if err != nil {
			fmt.Fprintln(stderr, cli.ServerListenError(err, port, grpcPort, uiAddr))
			return 1
		}
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = uiSrv.Shutdown(ctx)
		}()
		if warning := uiSrv.BindWarning(); warning != "" {
			fmt.Fprintln(stderr, "warning: "+warning)
		}
	}
	select {
	case <-sig:
		fmt.Fprintln(stderr, "\nstopped")
		return 0
	default:
	}
	scheme := "http"
	if tlsCfg != nil {
		scheme = "https"
	}
	fmt.Fprintf(stdout, "OTLP/HTTP listening on %s://%s db=%s\n", scheme, srv.HTTPAddress(), store.AbsPath(dbPath))
	fmt.Fprintf(stdout, "OTLP/gRPC listening on %s\n", side.Address())
	if uiSrv != nil {
		fmt.Fprintf(stdout, "UI listening on %s\n", uiSrv.URL())
	}
	<-sig
	fmt.Fprintln(stderr, "\nstopped")
	return 0
}

func serverTLS(opts cli.ServeOpts) (*tls.Config, error) {
	if (opts.TLSCert == "") != (opts.TLSKey == "") {
		return nil, errors.New("--tls-cert and --tls-key must be given together")
	}
	if opts.TLSCert == "" {
		if !httphost.Loopback(opts.Host) {
			return nil, fmt.Errorf("binding --host %s beyond loopback requires --tls-cert and --tls-key", opts.Host)
		}
		if uiHost, _, err := net.SplitHostPort(opts.UIAddr); opts.UIOn && err == nil && !httphost.Loopback(uiHost) {
			return nil, fmt.Errorf("binding --ui-addr %s beyond loopback requires --tls-cert and --tls-key", opts.UIAddr)
		}
		return nil, nil
	}
	cert, err := tls.LoadX509KeyPair(opts.TLSCert, opts.TLSKey)
	if err != nil {
		return nil, fmt.Errorf("load TLS certificate: %w", err)
	}
	return &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}, nil
}
