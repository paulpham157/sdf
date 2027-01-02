package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/paulpham157/sdf/internal/auth"
	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decision/recall/corpus"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

const (
	seedTotal = 25
	pageSize  = 20
	commitSHA = "0123456789abcdef0123456789abcdef01234567"
)

// Seeds a throwaway store with more sessions than one page, and a review
// file whose newest label is on the first page and whose oldest label is
// on the next page.
func main() {
	dbPath := flag.String("db", "", "sqlite database to create")
	reviewPath := flag.String("review", "", "review file to write")
	manifestPath := flag.String("manifest", "", "json description of the seed")
	tokenPath := flag.String("token", "", "file that receives a throwaway UI token")
	flag.Parse()
	if *dbPath == "" || *reviewPath == "" || *manifestPath == "" {
		fmt.Fprintln(os.Stderr, "usage: drive-seed -db PATH -review PATH -manifest PATH")
		os.Exit(2)
	}
	if err := os.MkdirAll(filepath.Dir(*dbPath), 0o700); err != nil {
		fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(*reviewPath), 0o700); err != nil {
		fatal(err)
	}
	db, err := store.Open(*dbPath)
	if err != nil {
		fatal(err)
	}
	db.KeepContent(func(record.Record) bool { return true })
	recs := make([]record.Record, 0, seedTotal)
	for i := 0; i < seedTotal; i++ {
		id := sessionID(i)
		recs = append(recs, record.Record{
			Signal:       "logs",
			ServiceName:  record.Str("claude-code"),
			SessionID:    record.Str(id),
			Name:         record.Str("claude_code.user_prompt"),
			TimeUnixNano: record.Int64(int64(i+1) * 1_000_000_000),
			Attributes:   map[string]any{"prompt": turnText(i)},
			Resource:     map[string]any{},
		})
	}
	if _, err := db.Insert(recs); err != nil {
		fatal(err)
	}
	if *tokenPath != "" {
		token, _, _, err := auth.Create(db, "r", "verify-ui")
		if err != nil {
			fatal(err)
		}
		if err := os.WriteFile(*tokenPath, []byte(token), 0o600); err != nil {
			fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		fatal(err)
	}

	on := seedTotal - 1
	off := seedTotal - pageSize - 1
	sessions := make([]corpus.Session, 0, pageSize+1)
	for i := off; i <= on; i++ {
		sessions = append(sessions, reviewSession(i, on, off))
	}
	file := corpus.File{Schema: corpus.SchemaReview, Sessions: sessions}
	if err := corpus.WriteReview(*reviewPath, file); err != nil {
		fatal(err)
	}
	manifest := map[string]any{
		"total":              seedTotal,
		"page_size":          pageSize,
		"newest":             sessionID(on),
		"next_page":          sessionID(off),
		"on_page_review":     sessionID(on),
		"off_page_review":    sessionID(off),
		"on_page_statement":  "Use WAL mode for the store.",
		"unset_statement":    "Leave this label pending.",
		"commit":             commitSHA,
		"off_page_statement": "Keep the older label pending.",
		"off_page_turn":      turnText(off),
	}
	body, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		fatal(err)
	}
	if err := os.WriteFile(*manifestPath, append(body, '\n'), 0o600); err != nil {
		fatal(err)
	}
}

func sessionID(i int) string {
	return fmt.Sprintf("sess-%02d", i)
}

func turnText(i int) string {
	if i == seedTotal-pageSize-1 {
		return "older turn that must stay off this page"
	}
	return "turn text for " + sessionID(i)
}

func reviewSession(i, on, off int) corpus.Session {
	id := sessionID(i)
	sess := corpus.Session{
		SessionID:      id,
		Review:         "pending",
		ProposalStatus: "proposed",
		Items:          []corpus.Item{},
		Added:          []corpus.Item{},
		Commits:        []string{},
	}
	if i == off {
		sess.Items = []corpus.Item{{
			Kind:   "decision",
			Review: "pending",
			Proposal: &corpus.Label{
				ID:        "old-choice",
				Statement: "Keep the older label pending.",
				Status:    decision.StatusDecision,
			},
		}}
		return sess
	}
	if i != on {
		sess.Items = []corpus.Item{{
			Kind:   "decision",
			Review: "pending",
			Proposal: &corpus.Label{
				ID:        "filler-" + id,
				Statement: "Filler label for " + id + ".",
				Status:    decision.StatusHypothesis,
			},
		}}
		return sess
	}
	sess.Commits = []string{commitSHA}
	sess.Items = []corpus.Item{
		{
			Kind:   "decision",
			Review: "pending",
			Proposal: &corpus.Label{
				ID:        "use-wal",
				Statement: "Use WAL mode for the store.",
				Status:    decision.StatusDecision,
			},
		},
		{
			Kind:   "link",
			Review: "pending",
			Proposal: &corpus.Label{
				Commit:   commitSHA,
				Decision: "use-wal",
			},
		},
		{
			Kind:   "decision",
			Review: "pending",
			Proposal: &corpus.Label{
				ID:        "leave-pending",
				Statement: "Leave this label pending.",
				Status:    decision.StatusHypothesis,
			},
		},
	}
	return sess
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
