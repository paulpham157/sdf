package ui

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/paulpham157/sdf/internal/decision/recall/corpus"
	"github.com/paulpham157/sdf/internal/summary"
)

// recallReviewPath is the gitignored review file the page reads and
// updates. SDF_RECALL_REVIEW overrides it. An empty result means the
// page has no review file.
func recallReviewPath() string {
	return strings.TrimSpace(os.Getenv("SDF_RECALL_REVIEW"))
}

// recallReview is GET /api/recall/review. One response is one page of
// sessions from the review file, newest first by the store's session
// order. The response names the file's session count. A session that is
// not on this page is left out, including its labels.
func (h *handler) recallReview(w http.ResponseWriter, r *http.Request) {
	path := recallReviewPath()
	if path == "" {
		writeText(w, http.StatusNotFound, "no recall review file")
		return
	}
	file, err := corpus.ReadReviewFile(path)
	if err != nil {
		writeText(w, http.StatusInternalServerError, err.Error())
		return
	}
	limit, offset, err := sessionPage(r)
	if err != nil {
		writeText(w, http.StatusBadRequest, err.Error())
		return
	}
	order, err := h.sessionOrder()
	if err != nil {
		writeText(w, http.StatusInternalServerError, err.Error())
		return
	}
	page := pageReview(file, order, limit, offset)
	w.Header().Set("Content-Type", "application/json")
	h.writeJSON(w, r, func(buf io.Writer) error { return summary.EncodeJSON(buf, page) })
}

// saveRecallReview is POST /api/recall/review. The body names one session
// and the labels to set. The review file is updated. The telemetry store
// is not.
func (h *handler) saveRecallReview(w http.ResponseWriter, r *http.Request) {
	path := recallReviewPath()
	if path == "" {
		writeText(w, http.StatusNotFound, "no recall review file")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeText(w, http.StatusBadRequest, err.Error())
		return
	}
	var req reviewSave
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeText(w, http.StatusBadRequest, err.Error())
		return
	}
	if dec.More() {
		writeText(w, http.StatusBadRequest, "request has trailing JSON")
		return
	}
	choices := make([]corpus.ItemChoice, 0, len(req.Items))
	for _, item := range req.Items {
		choice := corpus.ItemChoice{Index: item.Index, Review: item.Review}
		if item.Override != nil {
			label := corpus.Label{
				ID:        item.Override.ID,
				Statement: item.Override.Statement,
				Status:    item.Override.Status,
				Commit:    item.Override.Commit,
				Decision:  item.Override.Decision,
			}
			choice.Override = &label
		}
		choices = append(choices, choice)
	}
	file, err := corpus.ReadReviewFile(path)
	if err != nil {
		writeText(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := corpus.ApplyChoices(&file, req.SessionID, choices); err != nil {
		writeText(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := corpus.ReplaceReview(path, file); err != nil {
		writeText(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	h.writeJSON(w, r, func(buf io.Writer) error {
		return summary.EncodeJSON(buf, map[string]any{"ok": true, "session_id": req.SessionID})
	})
}

// sessionOrder is newest-first session ids from the summary.
func (h *handler) sessionOrder() ([]string, error) {
	report, _, err := h.load()
	if err != nil {
		return nil, err
	}
	snap := BuildSnapshot(report, SnapshotMeta{})
	ids := make([]string, 0, len(snap.Sessions))
	for _, view := range snap.Sessions {
		ids = append(ids, view.Summary.SessionID)
	}
	return ids, nil
}

// reviewPage is one page of the review file. Choices are the three
// labels a person can set. They are on the page so the view can offer
// them without a second request.
type reviewPage struct {
	Total    int              `json:"total"`
	Limit    int              `json:"limit"`
	Offset   int              `json:"offset"`
	Choices  []string         `json:"choices"`
	Sessions []corpus.Session `json:"sessions"`
}

func pageReview(file corpus.File, newestFirst []string, limit, offset int) reviewPage {
	byID := make(map[string]corpus.Session, len(file.Sessions))
	for _, sess := range file.Sessions {
		byID[sess.SessionID] = sess
	}
	ordered := make([]corpus.Session, 0, len(file.Sessions))
	seen := map[string]bool{}
	for _, id := range newestFirst {
		sess, ok := byID[id]
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		ordered = append(ordered, sess)
	}
	for _, sess := range file.Sessions {
		if seen[sess.SessionID] {
			continue
		}
		ordered = append(ordered, sess)
	}
	total := len(ordered)
	from := offset
	if from > total {
		from = total
	}
	to := from + limit
	if to > total {
		to = total
	}
	return reviewPage{
		Total:    total,
		Limit:    limit,
		Offset:   offset,
		Choices:  []string{"accept", "override", "reject"},
		Sessions: ordered[from:to],
	}
}

// reviewSave is the POST body. Items name labels on one session.
type reviewSave struct {
	SessionID string           `json:"session_id"`
	Items     []reviewSaveItem `json:"items"`
}

type reviewSaveItem struct {
	Index    int             `json:"index"`
	Review   string          `json:"review"`
	Override *reviewOverride `json:"override,omitempty"`
}

type reviewOverride struct {
	ID        string `json:"id"`
	Statement string `json:"statement"`
	Status    string `json:"status"`
	Commit    string `json:"commit"`
	Decision  string `json:"decision"`
}
