// Command jobledger appends one job evidence entry to $SDF_LEDGER.
// .github/actions/sdf-verify/verify.sh runs it with `go run` when the
// action input ledger is true. Directories named `.github` are skipped by
// `go test` and `go vet`.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/paulpham157/sdf/internal/ledger"
)

func main() {
	path := os.Getenv("SDF_LEDGER")
	if path == "" {
		fmt.Fprintln(os.Stderr, "jobledger: SDF_LEDGER is empty")
		os.Exit(2)
	}
	s, err := ledger.Open(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "jobledger: %s\n", err)
		os.Exit(1)
	}
	defer s.Close()

	// Keys are in sorted order. The ledger stores these bytes as given.
	const payload = `{"record":"job","source":"sdf-verify-action"}`
	kind := ledger.Kind("sdf.evidence/v1")
	canonical := []byte(payload)
	entry, err := s.Append(context.Background(), kind, "github-action-job", canonical, ledger.PayloadHash(kind, canonical))
	if err != nil {
		fmt.Fprintf(os.Stderr, "jobledger: %s\n", err)
		os.Exit(1)
	}
	fmt.Printf("appended seq %d\n", entry.Seq)
}
