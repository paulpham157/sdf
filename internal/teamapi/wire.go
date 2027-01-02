// Package teamapi is the /v1 decision and summary API of sdf-server and
// the request shapes the sdf client sends to it.
package teamapi

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/paulpham157/sdf/internal/decision"
)

// Routes on the OTLP/HTTP listener.
const (
	PathBrief       = "/v1/brief"
	PathSummary     = "/v1/summary"
	PathDecisions   = "/v1/decisions"
	PathEdges       = "/v1/decisions/edges"
	PathRetractions = "/v1/decisions/retractions"
)

// DecisionRequest is the body of POST /v1/decisions. The actor comes from
// the token. DedupKey makes a repeat a no-op; RecordedAt is kept only
// with a DedupKey.
type DecisionRequest struct {
	ID              string   `json:"id"`
	Statement       string   `json:"statement"`
	Status          string   `json:"status"`
	Source          string   `json:"source,omitempty"`
	DecidedBy       string   `json:"decided_by,omitempty"`
	DecidedBySource string   `json:"decided_by_source,omitempty"`
	Alternatives    string   `json:"alternatives,omitempty"`
	Reason          string   `json:"reason,omitempty"`
	Category        string   `json:"category,omitempty"`
	Paths           []string `json:"paths,omitempty"`
	RecordedAt      string   `json:"recorded_at,omitempty"`
	DedupKey        string   `json:"dedup_key,omitempty"`
}

// EdgeRequest is the body of POST /v1/decisions/edges.
type EdgeRequest struct {
	Relation   string            `json:"relation"`
	From       decision.Endpoint `json:"from"`
	To         decision.Endpoint `json:"to"`
	RecordedAt string            `json:"recorded_at,omitempty"`
	DedupKey   string            `json:"dedup_key,omitempty"`
}

// RetractRequest is the body of POST /v1/decisions/retractions.
type RetractRequest struct {
	ID          string `json:"id"`
	Reason      string `json:"reason,omitempty"`
	RetractedBy string `json:"retracted_by,omitempty"`
}

// WriteResponse answers a POST.
type WriteResponse struct {
	ID        string   `json:"id,omitempty"`
	ActorID   string   `json:"actor_id"`
	Duplicate bool     `json:"duplicate,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
}

// DedupKey derives a stable key from the parts that identify one item.
func DedupKey(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return "sync:" + hex.EncodeToString(sum[:])
}
