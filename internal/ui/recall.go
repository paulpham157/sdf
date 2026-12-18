package ui

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/paulpham157/sdf/internal/decision/recall/corpus"
	"github.com/paulpham157/sdf/internal/httphost"
	"github.com/paulpham157/sdf/internal/summary"
)

// recallFileMu serializes read-modify-write updates to the local recall
// review file so concurrent saves do not clobber each other.
var recallFileMu sync.Mutex

// recallReviewPath is the gitignored review file the page reads and
// updates. SDF_RECALL_REVIEW overrides it. An empty result means the
// page has no review file.
func recallReviewPath() string {
	return strings.TrimSpace(os.Getenv("SDF_RECALL_REVIEW"))
}

// recallReview is GET /api/recall/review. One response holds the review
// entries for the exact session ids on the matching snapshot page.
func (h *handler) recallReview(w http.ResponseWriter, r *http.Request) {
	path := recallReviewPath()
	if path == "" {
		writeText(w, http.StatusNotFound, "no recall review file")
		return
	}
	q, err := parseSessionQuery(r)
	if err != nil {
		writeText(w, http.StatusBadRequest, err.Error())
		return
	}
	file, err := corpus.ReadReviewFile(path)
	if err != nil {
		writeText(w, http.StatusInternalServerError, "could not read recall review file")
		return
	}
	pageIDs, err := h.sessionPageIDs(q)
	if err != nil {
		writeText(w, http.StatusInternalServerError, err.Error())
		return
	}
	page := pageReview(file, pageIDs, q.limit, q.offset)
	w.Header().Set("Content-Type", "application/json")
	h.writeJSON(w, r, func(buf io.Writer) error { return summary.EncodeJSON(buf, page) })
}

// saveRecallReview is POST /api/recall/review. The body names one session
// and the labels to set. The review file is updated. The telemetry store
// is not.
func (h *handler) saveRecallReview(w http.ResponseWriter, r *http.Request) {
	if status, msg := h.allowSameOriginJSON(r); status != 0 {
		writeText(w, status, msg)
		return
	}
	path := recallReviewPath()
	if path == "" {
		writeText(w, http.StatusNotFound, "no recall review file")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeText(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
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
		if item.Index == nil {
			writeText(w, http.StatusBadRequest, "item index is required")
			return
		}
		choice := corpus.ItemChoice{Index: *item.Index, Review: item.Review}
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
	recallFileMu.Lock()
	defer recallFileMu.Unlock()
	file, err := corpus.ReadReviewFile(path)
	if err != nil {
		writeText(w, http.StatusInternalServerError, "could not read recall review file")
		return
	}
	if err := corpus.ApplyChoices(&file, req.SessionID, choices); err != nil {
		writeText(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := corpus.ReplaceReview(path, file); err != nil {
		writeText(w, http.StatusInternalServerError, "could not write recall review file")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	h.writeJSON(w, r, func(buf io.Writer) error {
		return summary.EncodeJSON(buf, map[string]any{"ok": true, "session_id": req.SessionID})
	})
}

// allowSameOriginJSON enforces CSRF defenses on mutating JSON routes:
// Content-Type must be application/json, Sec-Fetch-Site (when sent) must be
// same-origin or none, and Origin (when sent) must match this UI's origin.
func (h *handler) allowSameOriginJSON(r *http.Request) (int, string) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		return http.StatusUnsupportedMediaType, "content-type must be application/json"
	}
	if site := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); site != "" {
		switch strings.ToLower(site) {
		case "same-origin", "none":
		default:
			return http.StatusForbidden, "cross-site request forbidden"
		}
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if !h.originAllowed(origin, r) {
			return http.StatusForbidden, "origin forbidden"
		}
	}
	return 0, ""
}

func (h *handler) originAllowed(origin string, r *http.Request) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	wantScheme := "http"
	if r.TLS != nil {
		wantScheme = "https"
	}
	if !strings.EqualFold(u.Scheme, wantScheme) {
		return false
	}
	if !httphost.Allowed(u.Host, h.port, h.hosts...) {
		return false
	}
	return sameOriginHost(u.Host, r.Host)
}

func sameOriginHost(originHost, reqHost string) bool {
	oh, op := splitHostPortLoose(originHost)
	rh, rp := splitHostPortLoose(reqHost)
	if oh == "" || rh == "" || !strings.EqualFold(oh, rh) {
		return false
	}
	return op == rp
}

func splitHostPortLoose(raw string) (string, string) {
	raw = strings.TrimSpace(raw)
	if h, p, err := net.SplitHostPort(raw); err == nil {
		return strings.Trim(h, "[]"), p
	}
	return strings.Trim(raw, "[]"), ""
}

// sessionPageIDs returns the ordered session ids on the snapshot page
// selected by q.
func (h *handler) sessionPageIDs(q sessionQuery) ([]string, error) {
	report, _, err := h.load()
	if err != nil {
		return nil, err
	}
	snap := BuildSnapshot(report, SnapshotMeta{})
	selected := selectSessions(snap.Sessions, q)
	page := slicePage(selected, q.limit, q.offset)
	ids := make([]string, 0, len(page))
	for _, view := range page {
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

func pageReview(file corpus.File, pageIDs []string, limit, offset int) reviewPage {
	byID := make(map[string]corpus.Session, len(file.Sessions))
	for _, sess := range file.Sessions {
		byID[sess.SessionID] = sess
	}
	sessions := make([]corpus.Session, 0, len(pageIDs))
	seen := make(map[string]bool, len(pageIDs))
	for _, id := range pageIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		if sess, ok := byID[id]; ok {
			sessions = append(sessions, sess)
		}
	}
	return reviewPage{
		Total:    len(file.Sessions),
		Limit:    limit,
		Offset:   offset,
		Choices:  []string{"accept", "override", "reject"},
		Sessions: sessions,
	}
}

// reviewSave is the POST body. Items name labels on one session.
type reviewSave struct {
	SessionID string           `json:"session_id"`
	Items     []reviewSaveItem `json:"items"`
}

type reviewSaveItem struct {
	Index    *int            `json:"index"`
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
