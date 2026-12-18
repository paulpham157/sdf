package ui_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decision/recall/corpus"
	"github.com/paulpham157/sdf/internal/record"
)

func TestRecallReviewRejectsCrossSiteAndNonJSON(t *testing.T) {
	db := openDB(t)
	if _, err := db.Insert([]record.Record{{
		Signal: "logs", ServiceName: record.Str("claude-code"), SessionID: record.Str("sess-csrf"),
		Name: record.Str("claude_code.user_prompt"), TimeUnixNano: record.Int64(1_000_000_000),
		Attributes: map[string]any{"prompt": "csrf test"},
		Resource:   map[string]any{},
	}}); err != nil {
		t.Fatal(err)
	}
	reviewPath := filepath.Join(t.TempDir(), "review.json")
	review := corpus.File{
		Schema: corpus.SchemaReview,
		Sessions: []corpus.Session{{
			SessionID: "sess-csrf", Review: "pending", ProposalStatus: "proposed",
			Items: []corpus.Item{{
				Kind: "decision", Review: "pending",
				Proposal: &corpus.Label{ID: "d1", Statement: "Keep CSRF blocked.", Status: decision.StatusDecision},
			}},
			Added: []corpus.Item{}, Commits: []string{},
		}},
	}
	if err := corpus.WriteReview(reviewPath, review); err != nil {
		t.Fatal(err)
	}
	base := recallBase(t, db, reviewPath)
	payload := []byte(`{"session_id":"sess-csrf","items":[{"index":0,"review":"accept"}]}`)

	postWithHeaders := func(contentType, origin, secFetchSite string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, base+"api/recall/review", bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if secFetchSite != "" {
			req.Header.Set("Sec-Fetch-Site", secFetchSite)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.ReadAll(resp.Body)
		return resp.StatusCode
	}

	rejected := []struct {
		name         string
		contentType  string
		origin       string
		secFetchSite string
		wantStatus   int
	}{
		{"cross-site text/plain", "text/plain", "https://evil.example", "cross-site", http.StatusUnsupportedMediaType},
		{"missing content-type", "", "", "", http.StatusUnsupportedMediaType},
		{"text/plain same-origin", "text/plain", strings.TrimSuffix(base, "/"), "same-origin", http.StatusUnsupportedMediaType},
		{"evil origin", "application/json", "https://evil.example", "same-origin", http.StatusForbidden},
		{"null origin", "application/json", "null", "same-origin", http.StatusForbidden},
		{"wrong port origin", "application/json", "http://127.0.0.1:1", "same-origin", http.StatusForbidden},
		{"cross-site fetch metadata", "application/json", strings.TrimSuffix(base, "/"), "cross-site", http.StatusForbidden},
		{"same-site fetch metadata", "application/json", strings.TrimSuffix(base, "/"), "same-site", http.StatusForbidden},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			status := postWithHeaders(tc.contentType, tc.origin, tc.secFetchSite)
			if status != tc.wantStatus {
				t.Fatalf("POST (%s) status = %d, want %d", tc.name, status, tc.wantStatus)
			}
			got, err := corpus.ReadReviewFile(reviewPath)
			if err != nil {
				t.Fatal(err)
			}
			if got.Sessions[0].Items[0].Review != "pending" {
				t.Fatalf("rejected POST (%s) modified review file to %q", tc.name, got.Sessions[0].Items[0].Review)
			}
		})
	}

	// Same-origin JSON POST succeeds.
	if status := postWithHeaders("application/json; charset=utf-8", strings.TrimSuffix(base, "/"), "same-origin"); status != http.StatusOK {
		t.Fatalf("same-origin JSON POST status = %d, want 200", status)
	}
	got, err := corpus.ReadReviewFile(reviewPath)
	if err != nil {
		t.Fatal(err)
	}
	if got.Sessions[0].Items[0].Review != "accept" {
		t.Fatalf("same-origin POST review = %q, want accept", got.Sessions[0].Items[0].Review)
	}
}

func TestSessionDetailWorksForPageTwoSession(t *testing.T) {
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
	srv := startUI(t, db)
	base := srv.URL()

	// Page 1 snapshot must still omit page-2 session and its turn text.
	page1 := recallGET(t, base, "/api/snapshot")
	targetID := recallSessionID(4) // newest session on page 2
	if strings.Contains(page1, targetID) || strings.Contains(page1, "turn text for "+targetID) {
		t.Fatalf("page 1 snapshot leaked page-2 session %s", targetID)
	}

	// By-id API returns the page-2 session.
	status, _, body := get(t, base+"api/session?id="+targetID)
	if status != http.StatusOK {
		t.Fatalf("GET /api/session?id=%s status = %d, want 200 (%s)", targetID, status, body)
	}
	var view struct {
		Summary struct {
			SessionID string `json:"session_id"`
		} `json:"summary"`
	}
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatalf("decode session view: %v\n%s", err, body)
	}
	if view.Summary.SessionID != targetID {
		t.Fatalf("session_id = %q, want %q", view.Summary.SessionID, targetID)
	}

	// Unknown session id returns 404.
	missingStatus, _, _ := get(t, base+"api/session?id=no-such-session")
	if missingStatus != http.StatusNotFound {
		t.Fatalf("GET /api/session?id=no-such-session status = %d, want 404", missingStatus)
	}

	// Direct URL and reload to a page-2 session render its detail view, not "No session with that id.".
	for attempt := 1; attempt <= 2; attempt++ {
		text := renderedPageAt(t, srv, "#/sessions/"+targetID)
		if strings.Contains(text, "No session with that id.") {
			t.Fatalf("attempt %d: direct URL #/sessions/%s showed 'No session with that id.'", attempt, targetID)
		}
		if !strings.Contains(text, targetID) {
			t.Fatalf("attempt %d: direct URL #/sessions/%s omitted session id from rendered page", attempt, targetID)
		}
	}
}

func TestRecallReviewConcurrentSavesPreserveAllChoices(t *testing.T) {
	db := openDB(t)
	const nSessions = 20
	const nItems = 8

	recs := make([]record.Record, 0, nSessions+1)
	sessions := make([]corpus.Session, 0, nSessions+1)
	for i := 0; i < nSessions; i++ {
		id := fmt.Sprintf("conc-sess-%02d", i)
		recs = append(recs, record.Record{
			Signal: "logs", ServiceName: record.Str("claude-code"), SessionID: record.Str(id),
			Name: record.Str("claude_code.user_prompt"), TimeUnixNano: record.Int64(int64(i+1) * 1_000_000_000),
			Attributes: map[string]any{"prompt": "p"},
			Resource:   map[string]any{},
		})
		sessions = append(sessions, corpus.Session{
			SessionID: id, Review: "pending", ProposalStatus: "proposed",
			Items: []corpus.Item{{
				Kind: "decision", Review: "pending",
				Proposal: &corpus.Label{ID: "d-" + id, Statement: "stmt " + id, Status: decision.StatusDecision},
			}},
			Added: []corpus.Item{}, Commits: []string{},
		})
	}
	multiID := "conc-multi-items"
	recs = append(recs, record.Record{
		Signal: "logs", ServiceName: record.Str("claude-code"), SessionID: record.Str(multiID),
		Name: record.Str("claude_code.user_prompt"), TimeUnixNano: record.Int64(int64(nSessions+1) * 1_000_000_000),
		Attributes: map[string]any{"prompt": "multi"},
		Resource:   map[string]any{},
	})
	multiItems := make([]corpus.Item, 0, nItems)
	for i := 0; i < nItems; i++ {
		multiItems = append(multiItems, corpus.Item{
			Kind: "decision", Review: "pending",
			Proposal: &corpus.Label{ID: fmt.Sprintf("m-%d", i), Statement: fmt.Sprintf("multi %d", i), Status: decision.StatusDecision},
		})
	}
	sessions = append(sessions, corpus.Session{
		SessionID: multiID, Review: "pending", ProposalStatus: "proposed",
		Items: multiItems, Added: []corpus.Item{}, Commits: []string{},
	})
	if _, err := db.Insert(recs); err != nil {
		t.Fatal(err)
	}
	reviewPath := filepath.Join(t.TempDir(), "review.json")
	if err := corpus.WriteReview(reviewPath, corpus.File{Schema: corpus.SchemaReview, Sessions: sessions}); err != nil {
		t.Fatal(err)
	}
	base := recallBase(t, db, reviewPath)

	// Part 1: 20 parallel POSTs for different sessions.
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, nSessions+nItems)
	for i := 0; i < nSessions; i++ {
		id := fmt.Sprintf("conc-sess-%02d", i)
		wg.Add(1)
		go func(sessionID string) {
			defer wg.Done()
			<-start
			raw := []byte(fmt.Sprintf(`{"session_id":%q,"items":[{"index":0,"review":"accept"}]}`, sessionID))
			resp, err := http.Post(base+"api/recall/review", "application/json", bytes.NewReader(raw))
			if err != nil {
				errs <- err
				return
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK {
				errs <- fmt.Errorf("%s: status %d: %s", sessionID, resp.StatusCode, body)
			}
		}(id)
	}
	// Part 2: 8 parallel POSTs for different items of the same session.
	for i := 0; i < nItems; i++ {
		choice := "accept"
		if i%2 == 1 {
			choice = "reject"
		}
		wg.Add(1)
		go func(idx int, rev string) {
			defer wg.Done()
			<-start
			raw := []byte(fmt.Sprintf(`{"session_id":%q,"items":[{"index":%d,"review":%q}]}`, multiID, idx, rev))
			resp, err := http.Post(base+"api/recall/review", "application/json", bytes.NewReader(raw))
			if err != nil {
				errs <- err
				return
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK {
				errs <- fmt.Errorf("%s[%d]: status %d: %s", multiID, idx, resp.StatusCode, body)
			}
		}(i, choice)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	got, err := corpus.ReadReviewFile(reviewPath)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]corpus.Session{}
	for _, s := range got.Sessions {
		byID[s.SessionID] = s
	}
	lost := 0
	for i := 0; i < nSessions; i++ {
		id := fmt.Sprintf("conc-sess-%02d", i)
		if byID[id].Items[0].Review != "accept" {
			lost++
		}
	}
	if lost > 0 {
		t.Fatalf("lost %d of %d concurrent single-session saves", lost, nSessions)
	}
	for i := 0; i < nItems; i++ {
		want := "accept"
		if i%2 == 1 {
			want = "reject"
		}
		if gotRev := byID[multiID].Items[i].Review; gotRev != want {
			t.Fatalf("%s item %d review = %q, want %q", multiID, i, gotRev, want)
		}
	}
}

func TestRecallReviewMatchesSnapshotPageSessionIDs(t *testing.T) {
	db := openDB(t)
	const total = recallPageSize + 5
	recs := make([]record.Record, 0, total)
	for i := 0; i < total; i++ {
		id := recallSessionID(i)
		recs = append(recs, record.Record{
			Signal: "logs", ServiceName: record.Str("claude-code"), SessionID: record.Str(id),
			Name: record.Str("claude_code.user_prompt"), TimeUnixNano: record.Int64(int64(i+1) * 1_000_000_000),
			Attributes: map[string]any{"prompt": "p"},
			Resource:   map[string]any{},
		})
	}
	if _, err := db.Insert(recs); err != nil {
		t.Fatal(err)
	}

	// Build a review file missing the newest session (sess-24, on page 1),
	// ordered oldest-first, plus an orphan session not in the store.
	reviewSessions := make([]corpus.Session, 0, total)
	reviewSessions = append(reviewSessions, corpus.Session{
		SessionID: "sess-orphan", Review: "pending", ProposalStatus: "proposed",
		Items: []corpus.Item{{
			Kind: "decision", Review: "pending",
			Proposal: &corpus.Label{ID: "orphan", Statement: "Orphan.", Status: decision.StatusDecision},
		}},
		Added: []corpus.Item{}, Commits: []string{},
	})
	for i := 0; i < total-1; i++ { // omit sess-24
		id := recallSessionID(i)
		reviewSessions = append(reviewSessions, corpus.Session{
			SessionID: id, Review: "pending", ProposalStatus: "proposed",
			Items: []corpus.Item{{
				Kind: "decision", Review: "pending",
				Proposal: &corpus.Label{ID: "d-" + id, Statement: "stmt " + id, Status: decision.StatusDecision},
			}},
			Added: []corpus.Item{}, Commits: []string{},
		})
	}
	reviewPath := filepath.Join(t.TempDir(), "review.json")
	if err := corpus.WriteReview(reviewPath, corpus.File{Schema: corpus.SchemaReview, Sessions: reviewSessions}); err != nil {
		t.Fatal(err)
	}
	base := recallBase(t, db, reviewPath)

	decodeReviewIDs := func(body string) []string {
		t.Helper()
		var page struct {
			Sessions []struct {
				SessionID string `json:"session_id"`
			} `json:"sessions"`
		}
		if err := json.Unmarshal([]byte(body), &page); err != nil {
			t.Fatalf("decode review page: %v\n%s", err, body)
		}
		ids := make([]string, 0, len(page.Sessions))
		for _, s := range page.Sessions {
			ids = append(ids, s.SessionID)
		}
		return ids
	}

	// Page 1 snapshot has sess-24..sess-5. Since sess-24 is missing from the
	// review file, review page 1 must hold sess-23..sess-5 (19 sessions) and
	// must NOT pull sess-4 from page 2 or sess-orphan.
	p1Body := recallGET(t, base, "/api/recall/review?limit=20&offset=0")
	p1IDs := decodeReviewIDs(p1Body)
	if len(p1IDs) != recallPageSize-1 {
		t.Fatalf("review page 1 len = %d (%v), want %d (sess-23..sess-5)", len(p1IDs), p1IDs, recallPageSize-1)
	}
	for _, id := range p1IDs {
		if id == recallSessionID(4) || id == "sess-orphan" {
			t.Fatalf("review page 1 leaked out-of-page session %q", id)
		}
	}
	if p1IDs[0] != recallSessionID(total-2) || p1IDs[len(p1IDs)-1] != recallSessionID(5) {
		t.Fatalf("review page 1 order = [%s .. %s], want [%s .. %s]", p1IDs[0], p1IDs[len(p1IDs)-1], recallSessionID(total-2), recallSessionID(5))
	}

	// Page 2 snapshot has sess-4..sess-0.
	p2Body := recallGET(t, base, "/api/recall/review?limit=20&offset=20")
	p2IDs := decodeReviewIDs(p2Body)
	if len(p2IDs) != 5 || p2IDs[0] != recallSessionID(4) || p2IDs[4] != recallSessionID(0) {
		t.Fatalf("review page 2 = %v, want [sess-4 .. sess-0]", p2IDs)
	}
}

func TestSnapshotFilterAndSortAcrossFullStore(t *testing.T) {
	db := openDB(t)
	const total = recallPageSize + 5
	recs := make([]record.Record, 0, total)
	reviewSessions := make([]corpus.Session, 0, total)
	for i := 0; i < total; i++ {
		id := recallSessionID(i)
		tool := "claude-code"
		name := "claude_code.user_prompt"
		if i < 5 {
			tool = "codex" // only on page 2 when sorted newest-first
			name = "codex.user_prompt"
		}
		recs = append(recs, record.Record{
			Signal: "logs", ServiceName: record.Str(tool), SessionID: record.Str(id),
			Name: record.Str(name), TimeUnixNano: record.Int64(int64(i+1) * 1_000_000_000),
			Attributes: map[string]any{"prompt": "p"},
			Resource:   map[string]any{},
		})
		reviewSessions = append(reviewSessions, corpus.Session{
			SessionID: id, Review: "pending", ProposalStatus: "proposed",
			Items: []corpus.Item{{
				Kind: "decision", Review: "pending",
				Proposal: &corpus.Label{ID: "d-" + id, Statement: "stmt " + id, Status: decision.StatusDecision},
			}},
			Added: []corpus.Item{}, Commits: []string{},
		})
	}
	if _, err := db.Insert(recs); err != nil {
		t.Fatal(err)
	}
	reviewPath := filepath.Join(t.TempDir(), "review.json")
	if err := corpus.WriteReview(reviewPath, corpus.File{Schema: corpus.SchemaReview, Sessions: reviewSessions}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SDF_RECALL_REVIEW", reviewPath)
	srv := startUI(t, db)
	base := srv.URL()

	// 1. Agent filter across full store: codex sessions (on page 2 by default) are returned with total=5.
	codexBody := recallGET(t, base, "/api/snapshot?agent=codex&limit=20&offset=0")
	codexPage := decodeRecallPage(t, codexBody)
	if codexPage.Total != 5 || len(codexPage.Sessions) != 5 {
		t.Fatalf("agent=codex got total=%d len=%d, want 5 and 5", codexPage.Total, len(codexPage.Sessions))
	}
	if codexPage.Sessions[0].Summary.SessionID != recallSessionID(4) {
		t.Fatalf("agent=codex newest = %s, want %s", codexPage.Sessions[0].Summary.SessionID, recallSessionID(4))
	}

	// 2. Recall review respects the same agent filter.
	revBody := recallGET(t, base, "/api/recall/review?agent=codex&limit=20&offset=0")
	var revPage struct {
		Sessions []struct {
			SessionID string `json:"session_id"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(revBody), &revPage); err != nil {
		t.Fatal(err)
	}
	if len(revPage.Sessions) != 5 || revPage.Sessions[0].SessionID != recallSessionID(4) {
		t.Fatalf("recall review agent=codex got %d sessions (%v), want 5 starting with sess-4", len(revPage.Sessions), revPage.Sessions)
	}

	// 3. Column sort across full store: started ascending puts sess-0 first.
	ascBody := recallGET(t, base, "/api/snapshot?sort=started&dir=asc&limit=20&offset=0")
	ascPage := decodeRecallPage(t, ascBody)
	if len(ascPage.Sessions) != recallPageSize || ascPage.Sessions[0].Summary.SessionID != recallSessionID(0) {
		t.Fatalf("sort=started&dir=asc first = %s, want %s", ascPage.Sessions[0].Summary.SessionID, recallSessionID(0))
	}

	// 4. Column sort by agent descending puts codex sessions first (codex > claude-code).
	agentDescBody := recallGET(t, base, "/api/snapshot?sort=agent&dir=desc&limit=20&offset=0")
	agentDescPage := decodeRecallPage(t, agentDescBody)
	if len(agentDescPage.Sessions) != recallPageSize || agentDescPage.Sessions[0].Summary.SessionID != recallSessionID(4) {
		t.Fatalf("sort=agent&dir=desc first = %s, want %s", agentDescPage.Sessions[0].Summary.SessionID, recallSessionID(4))
	}

	// 5. Rendered Sessions view includes the codex filter button even though codex is only on page 2.
	rendered := renderPage(t, srv, "#/sessions", "")
	if !strings.Contains(rendered.Markup, ">codex</button>") {
		t.Fatalf("rendered #/sessions missing codex filter button for page-2 agent")
	}
}
