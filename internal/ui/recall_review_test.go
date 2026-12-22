package ui_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decision/recall/corpus"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

// Ticket 545: the daily review is local. One response is one page of
// sessions (20 by default), and a saved choice updates the gitignored
// review file without inserting a decision or an edge.

const recallPageSize = 20

func TestSnapshotSessionListIsOnePage(t *testing.T) {
	db := openDB(t)
	const total = recallPageSize + 5
	recs := make([]record.Record, 0, total)
	for i := 0; i < total; i++ {
		id := recallSessionID(i)
		recs = append(recs, record.Record{
			Signal: "logs", ServiceName: record.Str("claude-code"), SessionID: record.Str(id),
			Name: record.Str("claude_code.user_prompt"), TimeUnixNano: record.Int64(int64(i+1) * 1_000_000_000),
			Attributes: map[string]any{"prompt": "turn text for " + id},
			Resource:   map[string]any{},
		})
	}
	if _, err := db.Insert(recs); err != nil {
		t.Fatal(err)
	}
	base := recallBase(t, db, "")

	body := recallGET(t, base, "/api/snapshot")
	page := decodeRecallPage(t, body)
	if !page.HasTotal || page.Total != total {
		t.Fatalf("response total %d (present %v), want %d and the other pages left out", page.Total, page.HasTotal, total)
	}
	if page.Limit != recallPageSize {
		t.Fatalf("limit %d, want the default page of %d", page.Limit, recallPageSize)
	}
	if len(page.Sessions) != recallPageSize {
		t.Fatalf("page holds %d sessions, want %d", len(page.Sessions), recallPageSize)
	}
	// Newest first: the first page is the latest 20. A session that
	// belongs on the next page is not in this JSON.
	nextPageID := recallSessionID(total - recallPageSize - 1)
	if strings.Contains(body, nextPageID) {
		t.Fatalf("first page JSON contains %s, which belongs on the next page", nextPageID)
	}
	if got := page.Sessions[0].Summary.SessionID; got != recallSessionID(total-1) {
		t.Fatalf("newest session %s, want %s", got, recallSessionID(total-1))
	}
	for _, id := range []string{recallSessionID(0), nextPageID} {
		if strings.Contains(body, "turn text for "+id) {
			t.Fatalf("first page loaded turn text for %s, which is outside the page", id)
		}
	}

	second := recallGET(t, base, "/api/snapshot?offset="+strconv.Itoa(recallPageSize))
	if strings.Contains(second, recallSessionID(total-1)) {
		t.Fatalf("second page JSON contains %s, which belongs on the first page", recallSessionID(total-1))
	}
	if !strings.Contains(second, nextPageID) {
		t.Fatalf("second page JSON omits %s", nextPageID)
	}
}

func TestRecallReviewSavesChoiceToReviewFile(t *testing.T) {
	db := openDB(t)
	const (
		onPage  = "sess-on-page"
		offPage = "sess-off-page"
		sha     = "0123456789abcdef0123456789abcdef01234567"
	)
	if _, err := db.Insert([]record.Record{
		{
			Signal: "logs", ServiceName: record.Str("claude-code"), SessionID: record.Str(offPage),
			Name: record.Str("claude_code.user_prompt"), TimeUnixNano: record.Int64(1_000_000_000),
			Attributes: map[string]any{"prompt": "older turn that must stay off this page"},
			Resource:   map[string]any{},
		},
		{
			Signal: "logs", ServiceName: record.Str("claude-code"), SessionID: record.Str(onPage),
			Name: record.Str("claude_code.user_prompt"), TimeUnixNano: record.Int64(2_000_000_000),
			Attributes: map[string]any{"prompt": "Use WAL mode for the store."},
			Resource:   map[string]any{},
		},
	}); err != nil {
		t.Fatal(err)
	}

	reviewPath := filepath.Join(t.TempDir(), "review.json")
	review := corpus.File{
		Schema: corpus.SchemaReview,
		Sessions: []corpus.Session{
			{
				SessionID: offPage, Review: "pending", ProposalStatus: "proposed",
				Items: []corpus.Item{{
					Kind: "decision", Review: "pending",
					Proposal: &corpus.Label{ID: "old-choice", Statement: "Keep the older label pending.", Status: decision.StatusDecision},
				}},
				Added: []corpus.Item{}, Commits: []string{},
			},
			{
				SessionID: onPage, Review: "pending", ProposalStatus: "proposed",
				Items: []corpus.Item{
					{
						Kind: "decision", Review: "pending",
						Proposal: &corpus.Label{ID: "use-wal", Statement: "Use WAL mode for the store.", Status: decision.StatusDecision},
					},
					{
						Kind: "link", Review: "pending",
						Proposal: &corpus.Label{Commit: sha, Decision: "use-wal"},
					},
					{
						Kind: "decision", Review: "pending",
						Proposal: &corpus.Label{ID: "leave-pending", Statement: "Leave this label pending.", Status: decision.StatusHypothesis},
					},
				},
				Added:   []corpus.Item{},
				Commits: []string{sha},
			},
		},
	}
	if err := corpus.WriteReview(reviewPath, review); err != nil {
		t.Fatal(err)
	}
	beforeDecisions, beforeEdges := decisionCounts(t, db)
	base := recallBase(t, db, reviewPath)

	pageBody := recallGET(t, base, "/api/recall/review?limit=1")
	if strings.Contains(pageBody, offPage) || strings.Contains(pageBody, "older turn") || strings.Contains(pageBody, "Keep the older label") {
		t.Fatalf("review page loaded a session outside the page:\n%s", pageBody)
	}
	var page struct {
		Total    int `json:"total"`
		Sessions []struct {
			SessionID string `json:"session_id"`
			Items     []struct {
				Kind     string `json:"kind"`
				Review   string `json:"review"`
				Proposal struct {
					Statement string `json:"statement"`
					Commit    string `json:"commit"`
					Decision  string `json:"decision"`
				} `json:"proposal"`
			} `json:"items"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(pageBody), &page); err != nil {
		t.Fatalf("review page: %v\n%s", err, pageBody)
	}
	if page.Total != 2 || len(page.Sessions) != 1 || page.Sessions[0].SessionID != onPage {
		t.Fatalf("page %+v, want total 2 and only %s", page, onPage)
	}
	var sawStatement, sawCommit bool
	for _, item := range page.Sessions[0].Items {
		if item.Review != "pending" {
			t.Fatalf("item review %q, want pending", item.Review)
		}
		if item.Proposal.Statement == "Use WAL mode for the store." {
			sawStatement = true
		}
		if item.Proposal.Commit == sha && item.Proposal.Decision == "use-wal" {
			sawCommit = true
		}
	}
	if !sawStatement || !sawCommit {
		t.Fatalf("page items missing the decision statement or the commit link: %+v", page.Sessions[0].Items)
	}
	for _, choice := range []string{"accept", "override", "reject"} {
		if !strings.Contains(pageBody, choice) {
			t.Fatalf("review page does not offer %s\n%s", choice, pageBody)
		}
	}

	save := map[string]any{
		"session_id": onPage,
		"items": []map[string]any{
			{"index": 0, "review": "accept"},
			{"index": 1, "review": "reject"},
			{
				"index": 2, "review": "override",
				"override": map[string]string{
					"id": "leave-pending", "statement": "Record the replacement label.", "status": decision.StatusDecision,
				},
			},
		},
	}
	raw, err := json.Marshal(save)
	if err != nil {
		t.Fatal(err)
	}
	status, saveBody := recallPOST(t, base, "/api/recall/review", raw)
	if status != http.StatusOK {
		t.Fatalf("save status %d %s", status, saveBody)
	}

	got, err := corpus.ReadReviewFile(reviewPath)
	if err != nil {
		t.Fatal(err)
	}
	if got.Schema != corpus.SchemaReview {
		t.Fatalf("schema %q", got.Schema)
	}
	byID := map[string]corpus.Session{}
	for _, sess := range got.Sessions {
		byID[sess.SessionID] = sess
	}
	saved, ok := byID[onPage]
	if !ok || len(saved.Items) != 3 {
		t.Fatalf("saved session %+v", saved)
	}
	if saved.Items[0].Review != "accept" || saved.Items[1].Review != "reject" || saved.Items[2].Review != "override" {
		t.Fatalf("saved reviews %+v", []string{saved.Items[0].Review, saved.Items[1].Review, saved.Items[2].Review})
	}
	if saved.Items[2].Override == nil || saved.Items[2].Override.Statement != "Record the replacement label." {
		t.Fatalf("override %+v", saved.Items[2].Override)
	}
	other := byID[offPage]
	if other.Review != "pending" || len(other.Items) != 1 || other.Items[0].Review != "pending" {
		t.Fatalf("unset label changed: %+v", other)
	}
	afterDecisions, afterEdges := decisionCounts(t, db)
	if afterDecisions != beforeDecisions || afterEdges != beforeEdges {
		t.Fatalf("save wrote the telemetry store: decisions %d -> %d, edges %d -> %d", beforeDecisions, afterDecisions, beforeEdges, afterEdges)
	}
}

func recallSessionID(i int) string {
	return "sess-" + strconv.Itoa(i)
}

func recallBase(t *testing.T, db *store.Store, reviewPath string) string {
	t.Helper()
	if reviewPath != "" {
		t.Setenv("SDF_RECALL_REVIEW", reviewPath)
	}
	return startUI(t, db).URL()
}

type recallPage struct {
	Sessions []struct {
		Summary struct {
			SessionID string `json:"session_id"`
		} `json:"summary"`
	} `json:"sessions"`
	Total    int  `json:"total"`
	HasTotal bool `json:"-"`
	Limit    int  `json:"limit"`
}

func decodeRecallPage(t *testing.T, body string) recallPage {
	t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		t.Fatalf("snapshot: %v\n%s", err, body)
	}
	var page recallPage
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		t.Fatalf("snapshot: %v\n%s", err, body)
	}
	_, page.HasTotal = raw["total"]
	return page
}

func recallGET(t *testing.T, base, path string) string {
	t.Helper()
	status, _, body := get(t, base+strings.TrimPrefix(path, "/"))
	if status != http.StatusOK {
		t.Fatalf("GET %s status %d %s", path, status, body)
	}
	return body
}

func recallPOST(t *testing.T, base, path string, raw []byte) (int, string) {
	t.Helper()
	resp, err := http.Post(base+strings.TrimPrefix(path, "/"), "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func decisionCounts(t *testing.T, db *store.Store) (int, int) {
	t.Helper()
	graph, err := decision.Load(db)
	if err != nil {
		t.Fatal(err)
	}
	return len(graph.Decisions), len(graph.Edges)
}
