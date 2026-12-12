// Command jobledger appends one job evidence entry to $SDF_LEDGER.
// .github/actions/sdf-verify/verify.sh runs it with `go run` when the
// action input ledger is true. Directories named `.github` are skipped by
// `go test` and `go vet`.
package main

import (
	"context"
	"encoding/json"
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

	// Field order is alphabetical. encoding/json writes struct fields in
	// that order, and the ledger stores these bytes as given.
	canonical, err := json.Marshal(struct {
		Repository string `json:"github_repository"`
		RunID      string `json:"github_run_id"`
		SHA        string `json:"github_sha"`
		Record     string `json:"record"`
		Source     string `json:"source"`
	}{
		Repository: os.Getenv("GITHUB_REPOSITORY"),
		RunID:      os.Getenv("GITHUB_RUN_ID"),
		SHA:        os.Getenv("GITHUB_SHA"),
		Record:     "job",
		Source:     "sdf-verify-action",
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "jobledger: %s\n", err)
		os.Exit(1)
	}
	kind := ledger.Kind("sdf.evidence/v1")
	entry, err := s.Append(context.Background(), kind, "github-action-job", canonical, ledger.PayloadHash(kind, canonical))
	if err != nil {
		fmt.Fprintf(os.Stderr, "jobledger: %s\n", err)
		os.Exit(1)
	}
	fmt.Printf("appended seq %d\n", entry.Seq)
}
