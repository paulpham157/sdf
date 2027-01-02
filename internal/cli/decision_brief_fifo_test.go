//go:build unix

package cli_test

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestDecisionBriefFIFOIsUnavailable(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan result, 1)
	go func() {
		done <- run(t, "decision", "brief", "--db", fifo, "--format", "json")
	}()
	select {
	case out := <-done:
		if out.code != 0 || out.stderr != "" || out.stdout != "{\"unavailable\":true}\n" {
			t.Fatalf("fifo: %d %q %q", out.code, out.stdout, out.stderr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("fifo brief did not return")
	}
}
