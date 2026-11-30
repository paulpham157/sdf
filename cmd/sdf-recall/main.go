// Command sdf-recall runs the opt-in live decision-recall measurement.
// It is not the sdf collector. With no API key it exits 0 and does not
// call a model. --judge, --judge-cases, and --propose-sessions read the
// judge key only when those flags are set. --harness, --export-sessions,
// and --score-review do not.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/paulpham157/sdf/internal/decision/recall/live"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		// os.Exit skips defers, so sdf serve and the temp directory can remain.
		os.Exit(130)
	}()
	os.Exit(live.RunCLI(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
