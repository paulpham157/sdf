package cli

import (
	"os"

	"fmt"
	"github.com/paulpham157/sdf/internal/egress"
	"io"
	"net/http"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/teamapi"
)

const syncUsage = "usage: sdf sync push [--server URL] [--db PATH]"

func cmdSync(args []string, stdout, stderr io.Writer) int {
	if wantsHelp(args) {
		fmt.Fprintln(stdout, syncUsage)
		fmt.Fprintln(stdout, "Copies the decisions, edges, and retractions of the local store to sdf-server.")
		fmt.Fprintln(stdout, "Each item carries a stable dedup_key, so pushing again stores nothing new.")
		fmt.Fprintln(stdout, "The token needs ledger:moderate (kind r or a). The local store is only read.")
		return 0
	}
	if len(args) == 0 || args[0] != "push" {
		fmt.Fprintln(stderr, syncUsage)
		return 2
	}
	flags, err := valueFlags("sync push", args[1:], "server", "db")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	failf := func(err error) int {
		fmt.Fprintf(stderr, "sdf sync push: %s\n", displayErr(err))
		return 1
	}
	raw := flags["server"]
	if raw == "" {
		cfg, err := egress.Load(os.Getenv)
		if err != nil {
			return failf(err)
		}
		raw = cfg.ServerURL
		if raw == "" {
			fmt.Fprintln(stderr, syncUsage)
			return 2
		}
	}
	c, err := newRemoteClient(raw)
	if err != nil {
		return failf(err)
	}
	dbPath := flags["db"]
	if dbPath == "" {
		dbPath = implicitStorePath()
	}
	db, err := openReadOnly(dbPath)
	if err != nil {
		return failf(err)
	}
	g, err := decision.Load(db)
	_ = db.Close()
	if err != nil {
		return failf(err)
	}

	added, skipped, failed := 0, 0, 0
	push := func(what, path string, in any) {
		var out teamapi.WriteResponse
		switch err := c.call(http.MethodPost, path, nil, in, &out); {
		case err != nil:
			failed++
			fmt.Fprintf(stderr, "sdf sync push: %s: %s\n", displayPath(what), displayErr(err))
		case out.Duplicate:
			skipped++
		default:
			added++
		}
	}
	for _, d := range g.Decisions {
		push("decision "+d.ID, teamapi.PathDecisions, teamapi.DecisionRequest{
			ID: d.ID, Statement: d.Statement, Status: d.Status, Source: d.Source,
			DecidedBy: d.DecidedBy, DecidedBySource: d.DecidedBySource,
			Alternatives: d.Alternatives, Reason: d.Reason, Category: d.Category,
			Paths: d.Paths, RecordedAt: d.RecordedAt,
			DedupKey: teamapi.DedupKey("decision", d.ID, d.RecordedAt, d.Statement),
		})
	}
	for _, e := range g.Edges {
		push("edge "+e.From.Ref+" "+e.Relation+" "+e.To.Ref, teamapi.PathEdges, teamapi.EdgeRequest{
			Relation: e.Relation, From: e.From, To: e.To, RecordedAt: e.RecordedAt,
			DedupKey: teamapi.DedupKey("edge", e.Relation, e.From.Kind, e.From.Ref, e.To.Kind, e.To.Ref),
		})
	}
	// Retractions go last: a retracted decision takes no new edges.
	for _, d := range g.Decisions {
		if r := d.Retraction; r != nil {
			push("retraction "+d.ID, teamapi.PathRetractions, teamapi.RetractRequest{ID: d.ID, Reason: r.Reason, RetractedBy: r.RetractedBy})
		}
	}
	fmt.Fprintf(stdout, "pushed %d, already present %d, failed %d\n", added, skipped, failed)
	if failed > 0 {
		return 1
	}
	return 0
}
