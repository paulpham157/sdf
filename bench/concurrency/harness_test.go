package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPercentile(t *testing.T) {
	if _, ok := percentile(nil, 0.5); ok {
		t.Fatal("empty")
	}
	xs := []time.Duration{10, 30, 20}
	p50, ok := percentile(xs, 0.50)
	if !ok || p50 != 20 {
		t.Fatalf("p50 %s", p50)
	}
	p99, ok := percentile(xs, 0.99)
	if !ok || p99 != 30 {
		t.Fatalf("p99 %s", p99)
	}
	if got := classifyText("database is locked (5) (SQLITE_BUSY)"); got != kindLocked {
		t.Fatalf("locked %v", got)
	}
	if got := classifyText("context deadline exceeded"); got != kindTimeout {
		t.Fatalf("timeout %v", got)
	}
}

func TestInprocAndGroup(t *testing.T) {
	dur := 400 * time.Millisecond
	in, err := runInproc(1, dur, 0)
	if err != nil {
		t.Fatal(err)
	}
	in.finalize()
	if in.Flat["insert"].OK < 1 {
		t.Fatalf("insert %+v", in.Flat["insert"])
	}
	one, err := runGroup(dur, "NORMAL", 1)
	if err != nil {
		t.Fatal(err)
	}
	one.finalize()
	grouped, err := runGroup(dur, "NORMAL", 8)
	if err != nil {
		t.Fatal(err)
	}
	grouped.finalize()
	if one.Flat["commit"].OK < 1 || grouped.Flat["commit"].OK < 1 {
		t.Fatalf("commits %+v %+v", one.Flat["commit"], grouped.Flat["commit"])
	}
	if grouped.RowsPerSec < one.RowsPerSec {
		// Grouping can lose on a very short window. It must not error.
		t.Logf("grouped rows/s %.1f below single %.1f on a short window", grouped.RowsPerSec, one.RowsPerSec)
	}
}

func TestSmokeProcess(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	root, err := moduleRoot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatal(err)
	}
	bin, cleanup, err := buildBinary(root)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	bodies, err := buildExports()
	if err != nil {
		t.Fatal(err)
	}
	res, err := runCell(cell{
		bin:      bin,
		mode:     modeOTLP,
		agents:   2,
		duration: time.Second,
		bodies:   bodies,
	})
	if err != nil {
		t.Fatal(err)
	}
	res.finalize()
	if res.Flat["otlp"].OK < 1 {
		t.Fatalf("otlp %+v example %q", res.Flat["otlp"], res.Flat["otlp"].Example)
	}
	cli, err := runCell(cell{
		bin:      bin,
		mode:     modeCLI,
		agents:   2,
		duration: time.Second,
		bodies:   bodies,
	})
	if err != nil {
		t.Fatal(err)
	}
	cli.finalize()
	if cli.Flat["decision-add"].OK < 1 {
		t.Fatalf("decision-add %+v example %q", cli.Flat["decision-add"], cli.Flat["decision-add"].Example)
	}
}
