//go:build !windows

package cli

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// forwardSeams are the package-level variables in internal/cli that
// testdata/forward_seam.go.txt drives. No flag or environment variable
// may set them.
//
//	// Called inside the forwarder's redactor for every batch when non-nil.
//	// An error it returns is a redactor error, a panic is a redactor
//	// panic, and a call that outlasts forwardRedactTimeout is a timeout.
//	var forwardRedactFault func() error
//
//	// How long one redaction may take.
//	var forwardRedactTimeout time.Duration
//
//	// How long one delivery attempt may take.
//	var forwardSendTimeout time.Duration
//
//	// The wait before retry n (n starts at 1). retryAfter is the server's
//	// Retry-After, or 0. The result never exceeds 60 seconds.
//	var forwardBackoff func(n int, retryAfter time.Duration) time.Duration
var forwardSeams = []string{"forwardRedactFault", "forwardRedactTimeout", "forwardSendTimeout", "forwardBackoff"}

func TestForwardSeams(t *testing.T) {
	if os.Getenv("FORWARD_SEAM_INNER") == "1" {
		t.Skip("inner run")
	}
	declared := map[string]bool{}
	srcs, _ := filepath.Glob("*.go")
	for _, src := range srcs {
		if strings.HasSuffix(src, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), src, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.VAR {
				continue
			}
			for _, s := range g.Specs {
				for _, n := range s.(*ast.ValueSpec).Names {
					declared[n.Name] = true
				}
			}
		}
	}
	var missing []string
	for _, name := range forwardSeams {
		if !declared[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("internal/cli declares no package-level var %s; see the contract in forward_seam_test.go", strings.Join(missing, ", "))
	}

	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(dir, "testdata", "forward_seam.go.txt")
	overlay, _ := json.Marshal(map[string]map[string]string{"Replace": {filepath.Join(dir, "zz_forward_seam_inner_test.go"): inner}})
	file := filepath.Join(t.TempDir(), "overlay.json")
	if err := os.WriteFile(file, overlay, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "test", "-overlay", file, "-count=1", "-v", "-run", "^TestForwardSeamInner$", ".")
	cmd.Env = append(os.Environ(), "FORWARD_SEAM_INNER=1", "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestForwardSeamInner") {
		t.Fatalf("forwarder seam cases failed: %v\n%s", err, out)
	}
}
