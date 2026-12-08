//go:build windows

package cli_test

import (
	"strings"
	"testing"
)

func TestDaemonCommandsRefuseOnWindows(t *testing.T) {
	for _, name := range []string{"start", "stop", "status", "restart"} {
		out := run(t, name)
		if out.code == 0 {
			t.Fatalf("%s: want non-zero, got 0\nstdout=%q\nstderr=%q", name, out.stdout, out.stderr)
		}
		if !strings.Contains(out.stderr, "not supported on Windows") {
			t.Fatalf("%s stderr: %q", name, out.stderr)
		}
	}
}
