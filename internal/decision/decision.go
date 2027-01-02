// Package decision is an append-only local record of decisions.
//
// A decision is written by a caller. It is never inferred from telemetry.
// Recording one changes nothing about collection or summarization. An edge
// may name a session id or a commit SHA. A session is accepted only when the
// store already has it. A commit is accepted when the store has telemetry for
// it, or when EdgeInput.Exists names a full commit id the caller confirmed
// in the checkout. The reference is not a copy of the telemetry. Auto-link
// still accepts a commit from telemetry, and records Edge.Exists from a
// separate git check of the event's checkout. Exists means the object is a
// commit there. It does not mean the commit is authentic.
package decision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/paulpham157/sdf/internal/store"
)

// StatusHypothesis is an assumption. It is not a settled fact.
const StatusHypothesis = "hypothesis"

// StatusDecision is a settled choice.
const StatusDecision = "decision"

// DecidedByUser and DecidedByAgent are legacy values stored before
// decided_by became a GitHub login. New writes may still use them. They
// display with a legacy marker. They are not a check of who typed them.
const (
	DecidedByUser  = "user"
	DecidedByAgent = "agent"
)

// DecidedBySource values name where a stored decided_by came from.
// Empty is SQL NULL: a row written before the column existed, or a write
// that did not record a source. flag is an explicit --decided-by. gh is
// hosts.yml. git is git config github.user. os is the machine account
// from os/user, which is local and self-asserted.
const (
	DecidedBySourceFlag = "flag"
	DecidedBySourceGH   = "gh"
	DecidedBySourceGit  = "git"
	DecidedBySourceOS   = "os"
)

// Category values. Unset is stored as empty (SQL NULL) and displayed as
// CategoryImplementation. CategoryNone is a list filter sentinel, not a
// stored value.
const (
	CategoryArchitecture   = "architecture"
	CategoryPolicy         = "policy"
	CategoryProduct        = "product"
	CategoryImplementation = "implementation"
	CategoryOperations     = "operations"
	CategoryNone           = "none"
)

const (
	KindDecision = "decision"
	KindSession  = "session"
	KindCommit   = "commit"
)

const (
	RelConstrains  = "constrains"
	RelImplements  = "implements"
	RelSupersedes  = "supersedes"
	RelValidates   = "validates"
	RelContradicts = "contradicts"
	// RelBlocks reads "from blocks to": the to decision cannot be settled or
	// acted on until the from decision is settled. Decision to decision.
	RelBlocks = "blocks"
	// RelConflictsWith says the two decisions cannot both hold. It is
	// symmetric and stored with the endpoints in canonical order.
	RelConflictsWith = "conflicts_with"
	// RelRefines reads "from refines to": the from decision elaborates,
	// narrows, or partly amends the to decision, which still holds.
	RelRefines = "refines"
)

const (
	// ExistsSourceManual is an implements edge sdf decision link stored
	// after git confirmed the commit in a checkout.
	ExistsSourceManual = "manual"
	// ExistsSourceAuto is an implements edge auto-link stored from an
	// sdf.git.commit event. Strict pre-push does not treat it as coverage
	// unless that event's session is real.
	ExistsSourceAuto = "auto"
)

// Relation aliases accepted on input. Each is stored as RelBlocks with the
// endpoints swapped: "b blocked_by a" and "b depends_on a" both store
// "a blocks b".
const (
	AliasBlockedBy = "blocked_by"
	AliasDependsOn = "depends_on"
)

// relationList is the message for an unknown relation.
const relationList = "relation must be constrains, implements, supersedes, validates, contradicts, blocks, conflicts_with, or refines (aliases: blocked_by, depends_on)"

// ErrUnknownRef is returned when an edge names a session the store has no
// telemetry for, a commit neither telemetry nor EdgeInput.Exists names, or
// a decision id that is not stored.
var ErrUnknownRef = errors.New("unknown reference")

var (
	idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	// shaPattern is the auto-link commit id: 40 hex characters, as on main.
	// fullIDPattern is the manual link path only. A sha256 repository's
	// full id is 64 hex characters. Auto-link does not use it.
	shaPattern    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	fullIDPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

// EffectiveActive, EffectiveSuperseded, and EffectiveRetracted are the values of
// Record.EffectiveStatus. They are computed when the graph is read and are
// never stored.
const (
	EffectiveActive     = "active"
	EffectiveSuperseded = "superseded"
	EffectiveRetracted  = "retracted"
)

// Record is one decision. Status is StatusHypothesis or StatusDecision.
// The decisions row keeps the status it was stored with. Load reports
// StatusDecision when decision_confirmations has a row for that hypothesis.
// Source, DecidedBy, Alternatives, Reason, and Category are empty
// when the record named none. DecidedBy is a GitHub login, or the legacy
// words DecidedByUser or DecidedByAgent. Category is one of the five
// category tokens; empty is stored as SQL NULL and displayed as
// CategoryImplementation. RecordedAt is UTC RFC3339 with a numeric zone,
// the same form the store uses for received_at.
//
// EffectiveStatus and SupersededBy are not stored. Load computes them from
// the edges: a record is EffectiveSuperseded when at least one supersedes
// edge runs from another decision to it, and SupersededBy lists those
// decisions' ids once each, in edge order. Otherwise it is EffectiveActive
// and SupersededBy is empty.
//
// Retraction is set when the decision was retracted, and then
// EffectiveStatus is EffectiveRetracted whatever the edges say: retracted
// takes precedence over superseded. SupersededBy is still filled, so a
// reader sees both facts.
type Record struct {
	ID              string `json:"id"`
	Statement       string `json:"statement"`
	Status          string `json:"status"`
	RecordedAt      string `json:"recorded_at"`
	Source          string `json:"source,omitempty"`
	DecidedBy       string `json:"decided_by,omitempty"`
	DecidedBySource string `json:"decided_by_source,omitempty"`
	DecidedByLegacy bool   `json:"decided_by_legacy,omitempty"`
	// ActorID is the token holder that wrote the decision through
	// sdf-server. Only LoadWithActors fills it.
	ActorID         string      `json:"actor_id,omitempty"`
	Alternatives    string      `json:"alternatives,omitempty"`
	Reason          string      `json:"reason,omitempty"`
	Category        string      `json:"category,omitempty"`
	EffectiveStatus string      `json:"effective_status"`
	SupersededBy    []string    `json:"superseded_by,omitempty"`
	Retraction      *Retraction `json:"retraction,omitempty"`
	// Paths are the decision's path globs, in the order they were recorded.
	// They live in decision_paths, not on the decision row. Empty is omitted.
	Paths []string `json:"paths,omitempty"`

	// The fields below are derived when the graph is read and never stored.
	// They are omitted from JSON when empty or false. See resolve.
	BlockedBy     []string `json:"blocked_by,omitempty"`
	OpenBlockers  []string `json:"open_blockers,omitempty"`
	Blocked       bool     `json:"blocked,omitempty"`
	ConflictsWith []string `json:"conflicts_with,omitempty"`
	Conflicted    bool     `json:"conflicted,omitempty"`
	RefinedBy     []string `json:"refined_by,omitempty"`
	Challenged    bool     `json:"challenged,omitempty"`
}

// Retraction is the append-only record that a decision was withdrawn. It is
// stored in its own table, never on the decision row. Reason and RetractedBy
// are empty when the caller named none; RetractedBy is DecidedByUser or
// DecidedByAgent when set.
type Retraction struct {
	RetractedAt string `json:"retracted_at"`
	Reason      string `json:"reason,omitempty"`
	RetractedBy string `json:"retracted_by,omitempty"`
}

// RetractInput is what a caller supplies to Retract.
type RetractInput struct {
	ID          string
	Reason      string
	RetractedBy string
}

// Endpoint is one end of an edge. Kind is KindDecision, KindSession, or
// KindCommit. Ref is a decision id, a session id, or a full commit SHA.
type Endpoint struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// Edge connects two endpoints. Relation is one of constrains, implements,
// supersedes, validates, contradicts, blocks, conflicts_with, refines. An
// alias is never stored.
//
// Exists is set on an implements edge auto-link recorded. True means git
// reported that the commit id is a commit object in the checkout the event
// named. False means that check failed closed (missing checkout, abbreviated
// id, or object only in another repository) or that this batch did not ask
// git. Nil means the edge did not record a check: a link that did not
// confirm the commit, or a row written before the column. A link
// sdf decision link stored after git confirmed the commit has Exists
// true and ExistsSource manual. False is what audit and recall call
// unverified.
// ExistsUnchecked is true only when False is the not-asked value (the batch
// cap or the git budget), not a git miss and not NULL. True does not mean
// the commit is authentic.
type Edge struct {
	Relation        string   `json:"relation"`
	From            Endpoint `json:"from"`
	To              Endpoint `json:"to"`
	RecordedAt      string   `json:"recorded_at"`
	Exists          *bool    `json:"exists,omitempty"`
	ExistsUnchecked bool     `json:"-"`
	// ExistsSource is ExistsSourceManual, ExistsSourceAuto, or empty.
	// Empty is a row that did not record who checked the commit.
	ExistsSource string `json:"-"`
}

// Graph is every decision and edge, in insertion order.
type Graph struct {
	Decisions []Record `json:"decisions"`
	Edges     []Edge   `json:"edges"`
}

// RecordInput is what a caller supplies. RecordedAt is filled here.
type RecordInput struct {
	ID              string
	Statement       string
	Status          string
	Source          string
	DecidedBy       string
	DecidedBySource string
	Alternatives    string
	Reason          string
	Category        string
	// Paths are path globs recorded with the decision. Empty records none.
	Paths []string
	// ActorID, DedupKey, and RecordedAt are set by sdf-server. An empty
	// RecordedAt is now.
	ActorID    string
	DedupKey   string
	RecordedAt string
}

// EdgeInput is what a caller supplies for one edge.
type EdgeInput struct {
	Relation string
	From     Endpoint
	To       Endpoint
	// Exists lists full commit ids the caller confirmed in a checkout.
	// git cat-file -t reported commit, and the id was the full object
	// name. known accepts those commits without telemetry. Empty leaves
	// the telemetry check, which is what auto-link uses. Exists means the
	// object is a commit in the checkout the caller named. It does not
	// mean the commit is authentic.
	Exists []string
	// CommitExists, when set, is stored on the edge as exists. Auto-link
	// sets it from the checkout check and sets ExistsSource auto.
	// sdf decision link sets true and ExistsSource manual when it
	// confirmed the commit. Nil leaves the column NULL. False is
	// unverified. The name of the stored flag is exists.
	CommitExists *bool
	// ExistsUnchecked stores the not-asked value. Readers still report
	// exists false. It is not NULL, and a later confirmation can promote
	// it. CommitExists should be false when this is set.
	ExistsUnchecked bool
	// ExistsSource is ExistsSourceManual or ExistsSourceAuto. Empty
	// leaves the column NULL.
	ExistsSource string
	// ActorID, DedupKey, and RecordedAt are set by sdf-server.
	ActorID    string
	DedupKey   string
	RecordedAt string
	// KnownLocal accepts session and commit endpoints the store has no telemetry
	// for. Sync uses it for edges already valid in the client's store.
	KnownLocal bool
}

// ValidateRecord checks in the way Add does, without opening the store.
// The CLI calls it before resolving an omitted --decided-by, so a rejected
// record does not run gh or git.
func ValidateRecord(in RecordInput) error {
	if _, err := newRecord(in, "1970-01-01T00:00:00.000000+00:00"); err != nil {
		return err
	}
	return ValidatePaths(in.Paths)
}

// Add stores one decision. The id must be new. The statement is one line.
func Add(s *store.Store, in RecordInput) (Record, error) {
	at := now()
	if in.RecordedAt != "" {
		at = in.RecordedAt
	}
	rec, err := newRecord(in, at)
	if err != nil {
		return Record{}, err
	}
	if err := ValidatePaths(in.Paths); err != nil {
		return Record{}, err
	}
	if err := s.InsertDecisionWithPaths(store.Decision{
		ID:              rec.ID,
		Statement:       rec.Statement,
		Status:          rec.Status,
		RecordedAt:      rec.RecordedAt,
		Source:          rec.Source,
		DecidedBy:       rec.DecidedBy,
		DecidedBySource: rec.DecidedBySource,
		Alternatives:    rec.Alternatives,
		Reason:          rec.Reason,
		Category:        rec.Category,
		ActorID:         in.ActorID,
		DedupKey:        in.DedupKey,
	}, in.Paths, pathQuota(rec.ID, in.Paths)); err != nil {
		return Record{}, err
	}
	if len(in.Paths) > 0 {
		rec.Paths = append([]string(nil), in.Paths...)
	}
	return rec, nil
}

// AddPaths appends globs to a decision that is already stored. It does not
// update or remove a glob. The decision may be retracted, superseded, or a
// hypothesis: matching ignores those, and the rows stay.
func AddPaths(s *store.Store, id string, globs []string) error {
	id = strings.TrimSpace(id)
	if !idPattern.MatchString(id) {
		return fmt.Errorf("decision id must be 1-128 letters, digits, dot, underscore, or dash")
	}
	if len(globs) == 0 {
		return fmt.Errorf("at least one path")
	}
	if err := ValidatePaths(globs); err != nil {
		return err
	}
	if err := known(s, Endpoint{Kind: KindDecision, Ref: id}, nil); err != nil {
		return err
	}
	return appendPaths(s, id, now(), globs)
}

func appendPaths(s *store.Store, id, recordedAt string, globs []string) error {
	return s.AppendDecisionPaths(id, recordedAt, globs, pathQuota(id, globs))
}

func pathQuota(id string, globs []string) func([]store.DecisionPath) error {
	return func(existing []store.DecisionPath) error {
		n := 0
		have := map[string]bool{}
		for _, p := range existing {
			if p.DecisionID != id {
				continue
			}
			n++
			have[p.Glob] = true
		}
		if n+len(globs) > maxGlobsPerDecision {
			return fmt.Errorf("a decision can have at most %d paths", maxGlobsPerDecision)
		}
		for _, g := range globs {
			if have[g] {
				return fmt.Errorf("path already recorded for this decision: %s", strconv.Quote(g))
			}
		}
		return nil
	}
}

// ErrSelfLink, ErrSupersedesKind, ErrSupersedesCycle, and ErrDuplicateEdge
// are the link rules. Link wraps them with the endpoints involved, so
// errors.Is matches and the message names the edge.
var (
	ErrSelfLink        = errors.New("an edge cannot link an endpoint to itself")
	ErrSupersedesKind  = errors.New("supersedes links a decision to a decision")
	ErrSupersedesCycle = errors.New("supersedes cycle")
	ErrDuplicateEdge   = errors.New("edge already recorded")
	// ErrEndpointKind rejects an endpoint kind the relation does not take.
	// A supersedes kind error matches both it and ErrSupersedesKind.
	ErrEndpointKind = errors.New("endpoint kind not allowed for relation")
	// ErrBlocksCycle and ErrRefinesCycle reject an edge that would close a
	// cycle through edges of the same relation.
	ErrBlocksCycle  = errors.New("blocks cycle")
	ErrRefinesCycle = errors.New("refines cycle")
	// ErrAlreadySuperseded rejects conflicts_with or refines between two
	// decisions when one already supersedes the other.
	ErrAlreadySuperseded = errors.New("pair already linked by supersedes")
	// ErrRetracted rejects a new edge with a retracted decision at either end.
	ErrRetracted = errors.New("decision retracted")
	// ErrAlreadyRetracted rejects retracting a decision a second time, as
	// ErrDuplicateEdge rejects the same edge twice.
	ErrAlreadyRetracted = errors.New("decision already retracted")
	// ErrAlreadyConfirmed rejects confirming a decision a second time.
	ErrAlreadyConfirmed = errors.New("decision already confirmed")
)

// Link stores one edge, after LinkWithWarnings' checks. It drops the
// warnings; a caller that reports them uses LinkWithWarnings.
func Link(s *store.Store, in EdgeInput) (Edge, error) {
	edge, _, err := LinkWithWarnings(s, in)
	return edge, err
}

// LinkWithWarnings stores one edge and returns any warnings about it. In
// order, it rejects:
//
//   - a bad relation, kind, or ref;
//   - ErrSelfLink: from and to are the same endpoint, for any relation;
//   - ErrEndpointKind (and ErrSupersedesKind for supersedes): an endpoint
//     kind the relation does not take, see checkKinds;
//   - ErrUnknownRef: a session the store has no telemetry for, a commit
//     neither telemetry nor EdgeInput.Exists names, or a decision id not
//     stored;
//   - ErrRetracted: either end is a retracted decision;
//   - ErrDuplicateEdge: the same relation, from, and to already stored
//     (for conflicts_with, in either order);
//   - ErrSupersedesCycle, ErrBlocksCycle, ErrRefinesCycle: the edge would
//     close a cycle through decision-to-decision edges of its relation;
//   - ErrAlreadySuperseded: conflicts_with or refines between two decisions
//     one of which already supersedes the other.
//
// It warns, and still stores the edge, when the same two endpoints, in
// either direction, now have both a validates and a contradicts edge, and
// when a blocks edge joins two decisions that already have a supersedes or
// conflicts_with edge.
//
// The retracted, duplicate, cycle, and warning checks read the stored
// decision ids, edges, and retractions in the same transaction as the insert
// (store.AppendDecisionEdge), so concurrent writers cannot slip a change
// between the check and the insert: two links cannot both pass, and a
// decision added meanwhile (for example one that turns a dangling edge into
// a real supersedes step) is seen by the cycle check. Nothing is updated or
// deleted. Edges an older sdf stored without these checks stay as they are;
// they are read back unchanged and count as existing edges here.
//
// An alias (blocked_by, depends_on) is checked as the caller typed it, so a
// ref or kind error names the caller's own from or to. Only then are the
// ends swapped into the stored blocks edge; the later checks and the returned
// Edge use that canonical form.
func LinkWithWarnings(s *store.Store, in EdgeInput) (Edge, []string, error) {
	return linkOn(s, in)
}

func linkOn(s graphStore, in EdgeInput) (Edge, []string, error) {
	at := now()
	if in.RecordedAt != "" {
		at = in.RecordedAt
	}
	edge, err := newEdge(in, at)
	if err != nil {
		return Edge{}, nil, err
	}
	if edge.From == edge.To {
		return Edge{}, nil, fmt.Errorf("%w: %s", ErrSelfLink, endpointText(edge.From))
	}
	if err := checkKinds(edge); err != nil {
		return Edge{}, nil, err
	}
	edge = canonical(edge)
	for _, end := range []Endpoint{edge.From, edge.To} {
		if in.KnownLocal && end.Kind != KindDecision {
			continue
		}
		if err := known(s, end, in.Exists); err != nil {
			return Edge{}, nil, err
		}
	}
	if beforeAppendEdge != nil {
		beforeAppendEdge()
	}
	var warnings []string
	err = s.AppendDecisionEdge(store.DecisionEdge{
		Relation:        edge.Relation,
		FromKind:        edge.From.Kind,
		FromRef:         edge.From.Ref,
		ToKind:          edge.To.Kind,
		ToRef:           edge.To.Ref,
		RecordedAt:      edge.RecordedAt,
		Exists:          in.CommitExists,
		ExistsUnchecked: in.ExistsUnchecked,
		ExistsSource:    in.ExistsSource,
		ActorID:         in.ActorID,
		DedupKey:        in.DedupKey,
	}, func(g store.DecisionGraph) error {
		for _, r := range g.Retractions {
			for _, end := range []Endpoint{edge.From, edge.To} {
				if end.Kind == KindDecision && end.Ref == r.DecisionID {
					return fmt.Errorf("%w: %s takes no new edges", ErrRetracted, endpointText(end))
				}
			}
		}
		existing := make([]Edge, 0, len(g.Edges))
		for _, r := range g.Edges {
			existing = append(existing, Edge{
				Relation: r.Relation,
				From:     Endpoint{Kind: r.FromKind, Ref: r.FromRef},
				To:       Endpoint{Kind: r.ToKind, Ref: r.ToRef},
			})
		}
		var err error
		warnings, err = checkAgainst(edge, existing, g.DecisionIDs)
		return err
	})
	if err != nil {
		return Edge{}, nil, err
	}
	return edge, warnings, nil
}

// beforeAppendEdge, when set by a test, runs after LinkWithWarnings' checks
// that need no transaction and before store.AppendDecisionEdge. It is nil
// in production.
var beforeAppendEdge func()

// checkAgainst applies the rules that depend on the stored edges.
func checkAgainst(edge Edge, existing []Edge, stored map[string]bool) ([]string, error) {
	for _, e := range existing {
		if e.Relation != edge.Relation {
			continue
		}
		same := e.From == edge.From && e.To == edge.To
		if edge.Relation == RelConflictsWith && e.From == edge.To && e.To == edge.From {
			same = true
		}
		if same {
			return nil, fmt.Errorf("%w: %s %s %s", ErrDuplicateEdge, endpointText(edge.From), edge.Relation, endpointText(edge.To))
		}
	}
	cycles := map[string]struct {
		err  error
		verb string
	}{
		RelSupersedes: {ErrSupersedesCycle, "supersede"},
		RelBlocks:     {ErrBlocksCycle, "block"},
		RelRefines:    {ErrRefinesCycle, "refine"},
	}
	if c, ok := cycles[edge.Relation]; ok {
		if path := relationPath(existing, stored, edge.Relation, edge.To.Ref, edge.From.Ref); path != nil {
			return nil, fmt.Errorf("%w: %s already reaches %s through %s (%s), so %s cannot %s %s",
				c.err, endpointText(edge.To), endpointText(edge.From), edge.Relation, strings.Join(path, " -> "),
				endpointText(edge.From), c.verb, endpointText(edge.To))
		}
	}
	pairHas := func(rel string) bool {
		for _, e := range existing {
			if countsAs(e, stored, rel) && (e.From == edge.From && e.To == edge.To || e.From == edge.To && e.To == edge.From) {
				return true
			}
		}
		return false
	}
	if edge.Relation == RelConflictsWith || edge.Relation == RelRefines {
		if pairHas(RelSupersedes) {
			return nil, fmt.Errorf("%w: %s and %s; one already replaces the other, so %s is not recorded",
				ErrAlreadySuperseded, endpointText(edge.From), endpointText(edge.To), edge.Relation)
		}
	}
	var warnings []string
	if edge.Relation == RelBlocks {
		for _, rel := range []string{RelSupersedes, RelConflictsWith} {
			if pairHas(rel) {
				warnings = append(warnings, fmt.Sprintf("%s and %s also have a %s edge", endpointText(edge.From), endpointText(edge.To), rel))
			}
		}
	}
	if edge.Relation == RelValidates || edge.Relation == RelContradicts {
		other := RelContradicts
		if edge.Relation == RelContradicts {
			other = RelValidates
		}
		for _, e := range existing {
			if e.Relation == other && (e.From == edge.From && e.To == edge.To || e.From == edge.To && e.To == edge.From) {
				warnings = append(warnings, fmt.Sprintf("%s and %s have both validates and contradicts edges", endpointText(edge.From), endpointText(edge.To)))
				break
			}
		}
	}
	return warnings, nil
}

// countsAsSupersedes is the one rule, shared by read time (resolve) and the
// cycle check, for whether a stored edge replaces a decision: relation
// supersedes, two different decision endpoints, and both ids among the
// stored decisions. An older database may hold an edge that fails it (a
// self-edge, a session or commit end, or an id never stored); such an edge
// is still listed but replaces nothing.
func countsAsSupersedes(e Edge, stored map[string]bool) bool {
	return countsAs(e, stored, RelSupersedes)
}

// countsAs is the same rule for any decision-to-decision relation
// (supersedes, blocks, conflicts_with, refines): the relation matches, both
// ends are different decisions, and both ids are stored. Read time and the
// cycle checks use it, so an edge that fails it is listed but drives nothing.
func countsAs(e Edge, stored map[string]bool, rel string) bool {
	return e.Relation == rel &&
		e.From.Kind == KindDecision && e.To.Kind == KindDecision &&
		e.From.Ref != e.To.Ref &&
		stored[e.From.Ref] && stored[e.To.Ref]
}

// checkKinds applies each relation's endpoint kinds. It needs no store, so
// it runs before the refs are looked up.
//
// An alias is checked under its own name and with the ends as the caller
// gave them, before canonical swaps them.
//
//   - supersedes, blocks, conflicts_with, refines, and the aliases
//     blocked_by and depends_on: decision to decision;
//   - implements: session or commit to decision;
//   - validates, contradicts: any kind to a decision;
//   - constrains: from a decision to any kind.
func checkKinds(e Edge) error {
	fail := func(rule, end string, ep Endpoint) error {
		msg := fmt.Sprintf("%s %s: %s is %s", e.Relation, rule, end, endpointText(ep))
		if e.Relation == RelSupersedes {
			return kindError{msg: msg, also: ErrSupersedesKind}
		}
		return kindError{msg: msg}
	}
	switch e.Relation {
	case RelSupersedes, RelBlocks, RelConflictsWith, RelRefines, AliasBlockedBy, AliasDependsOn:
		if e.From.Kind != KindDecision {
			return fail("links a decision to a decision", "from", e.From)
		}
		if e.To.Kind != KindDecision {
			return fail("links a decision to a decision", "to", e.To)
		}
	case RelImplements:
		if e.From.Kind != KindSession && e.From.Kind != KindCommit {
			return fail("links a session or commit to a decision", "from", e.From)
		}
		if e.To.Kind != KindDecision {
			return fail("links a session or commit to a decision", "to", e.To)
		}
	case RelValidates, RelContradicts:
		if e.To.Kind != KindDecision {
			return fail("points to a decision", "to", e.To)
		}
	case RelConstrains:
		if e.From.Kind != KindDecision {
			return fail("starts from a decision", "from", e.From)
		}
	}
	return nil
}

// kindError is an endpoint kind error. Its message is the rule alone, for
// example "blocks links a decision to a decision: from is session:s1", and
// errors.Is matches ErrEndpointKind (and also, when set).
type kindError struct {
	msg  string
	also error
}

func (k kindError) Error() string { return k.msg }

func (k kindError) Is(target error) bool {
	return target == ErrEndpointKind || (k.also != nil && target == k.also)
}

// relationPath returns the decision ids from start to goal along edges
// that countsAs rel (from -> to), or nil when goal is not reachable.
// The search is breadth-first, so the path is a shortest one.
func relationPath(edges []Edge, stored map[string]bool, rel, start, goal string) []string {
	next := map[string][]string{}
	for _, e := range edges {
		if countsAs(e, stored, rel) {
			next[e.From.Ref] = append(next[e.From.Ref], e.To.Ref)
		}
	}
	prev := map[string]string{start: ""}
	queue := []string{start}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == goal {
			var path []string
			for n := goal; n != ""; n = prev[n] {
				path = append([]string{n}, path...)
				if n == start {
					break
				}
			}
			return path
		}
		for _, n := range next[cur] {
			if _, seen := prev[n]; !seen {
				prev[n] = cur
				queue = append(queue, n)
			}
		}
	}
	return nil
}

func endpointText(e Endpoint) string { return e.Kind + ":" + e.Ref }

// Active returns every in-force settled decision in g, in insertion order.
// A record qualifies when EffectiveStatus is active and Status is decision.
// Decisions the user made and decisions an agent made both qualify, including
// ones Load marked blocked or conflicted. Hypotheses, retracted records, and
// superseded records do not. Edges are not consulted. The result is never
// nil. Active does not read the store.
func Active(g Graph) []Record {
	out := make([]Record, 0)
	for _, d := range g.Decisions {
		if d.EffectiveStatus == EffectiveActive && d.Status == StatusDecision {
			out = append(out, d)
		}
	}
	return out
}

// Load reads the graph back. An empty store returns empty lists, not nil.
func Load(s *store.Store) (Graph, error) {
	return LoadContext(context.Background(), s)
}

// LoadWithActors is Load with each decision's ActorID. The store must
// have the auth schema.
func LoadWithActors(s *store.Store) (Graph, error) {
	g, err := Load(s)
	if err != nil {
		return g, err
	}
	actors, err := s.DecisionActors()
	if err != nil {
		return Graph{}, err
	}
	for i := range g.Decisions {
		g.Decisions[i].ActorID = actors[g.Decisions[i].ID]
	}
	return g, nil
}

// LoadContext is Load bound to ctx. A cancelled ctx stops the read and
// returns ctx.Err(). An empty store returns empty lists, not nil.
func LoadContext(ctx context.Context, s *store.Store) (Graph, error) {
	return loadGraph(ctx, s)
}

// graphStore is the store surface Load, Link, and auto-link use. *store.Store
// and *store.Tx both implement it, so a link that runs inside an ingest
// transaction does not take the store mutex again.
type graphStore interface {
	LoadDecisions() ([]store.Decision, error)
	LoadDecisionsContext(context.Context) ([]store.Decision, error)
	LoadDecisionEdgesContext(context.Context) ([]store.DecisionEdge, error)
	LoadDecisionRetractionsContext(context.Context) ([]store.DecisionRetraction, error)
	LoadDecisionPathsContext(context.Context) ([]store.DecisionPath, error)
	LoadDecisionConfirmationsContext(context.Context) ([]store.DecisionConfirmation, error)
	KnownSession(string) (bool, error)
	KnownCommit(string) (bool, error)
	AppendDecisionEdge(store.DecisionEdge, func(store.DecisionGraph) error) error
	PromoteDecisionEdgeExists(relation, fromKind, fromRef, toKind, toRef string) (bool, error)
	RecordDecisionEdgeCheckedMiss(relation, fromKind, fromRef, toKind, toRef string) (bool, error)
}

func loadGraph(ctx context.Context, s graphStore) (Graph, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	decisions, err := s.LoadDecisionsContext(ctx)
	if err != nil {
		return Graph{}, err
	}
	edges, err := s.LoadDecisionEdgesContext(ctx)
	if err != nil {
		return Graph{}, err
	}
	retractions, err := s.LoadDecisionRetractionsContext(ctx)
	if err != nil {
		return Graph{}, err
	}
	pathRows, err := s.LoadDecisionPathsContext(ctx)
	if err != nil {
		return Graph{}, err
	}
	confirmations, err := s.LoadDecisionConfirmationsContext(ctx)
	if err != nil {
		return Graph{}, err
	}
	out := Graph{Decisions: make([]Record, 0, len(decisions)), Edges: make([]Edge, 0, len(edges))}
	for _, d := range decisions {
		out.Decisions = append(out.Decisions, withLegacy(Record{
			ID:              d.ID,
			Statement:       d.Statement,
			Status:          d.Status,
			RecordedAt:      d.RecordedAt,
			Source:          d.Source,
			DecidedBy:       d.DecidedBy,
			DecidedBySource: d.DecidedBySource,
			Alternatives:    d.Alternatives,
			Reason:          d.Reason,
			Category:        strings.TrimSpace(d.Category),
		}))
	}
	for _, e := range edges {
		out.Edges = append(out.Edges, Edge{
			Relation:        e.Relation,
			From:            Endpoint{Kind: e.FromKind, Ref: e.FromRef},
			To:              Endpoint{Kind: e.ToKind, Ref: e.ToRef},
			RecordedAt:      e.RecordedAt,
			Exists:          e.Exists,
			ExistsUnchecked: e.ExistsUnchecked,
			ExistsSource:    e.ExistsSource,
		})
	}
	byID := make(map[string]*Retraction, len(retractions))
	for _, r := range retractions {
		if _, dup := byID[r.DecisionID]; !dup {
			byID[r.DecisionID] = &Retraction{RetractedAt: r.RecordedAt, Reason: r.Reason, RetractedBy: r.RetractedBy}
		}
	}
	pathsByID := map[string][]string{}
	for _, p := range pathRows {
		pathsByID[p.DecisionID] = append(pathsByID[p.DecisionID], p.Glob)
	}
	confirmed := make(map[string]struct{}, len(confirmations))
	for _, c := range confirmations {
		confirmed[c.DecisionID] = struct{}{}
	}
	for i := range out.Decisions {
		id := out.Decisions[i].ID
		out.Decisions[i].Retraction = byID[id]
		if ps := pathsByID[id]; len(ps) > 0 {
			out.Decisions[i].Paths = ps
		}
		if _, ok := confirmed[id]; ok && out.Decisions[i].Status == StatusHypothesis {
			out.Decisions[i].Status = StatusDecision
		}
	}
	resolve(&out)
	return out, nil
}

// Retract records that a decision is withdrawn. The decision must be
// stored (ErrUnknownRef otherwise) and not already retracted
// (ErrAlreadyRetracted). The reason is one line of up to 500 bytes;
// RetractedBy is empty, DecidedByUser, or DecidedByAgent. It appends one
// row to decision_retractions in a BEGIN IMMEDIATE transaction that first
// reads the existing retractions, so concurrent retractions of one id store
// one row. The decision row and its edges are not changed.
func Retract(s *store.Store, in RetractInput) (Retraction, error) {
	id := strings.TrimSpace(in.ID)
	if !idPattern.MatchString(id) {
		return Retraction{}, fmt.Errorf("decision id must be 1-128 letters, digits, dot, underscore, or dash")
	}
	reason := strings.TrimSpace(in.Reason)
	if strings.ContainsAny(reason, "\r\n") || len(reason) > 500 {
		return Retraction{}, fmt.Errorf("reason must be one line")
	}
	by := strings.TrimSpace(in.RetractedBy)
	switch by {
	case "", DecidedByUser, DecidedByAgent:
	default:
		return Retraction{}, fmt.Errorf("retracted-by must be %q or %q", DecidedByUser, DecidedByAgent)
	}
	if err := known(s, Endpoint{Kind: KindDecision, Ref: id}, nil); err != nil {
		return Retraction{}, err
	}
	out := Retraction{RetractedAt: now(), Reason: reason, RetractedBy: by}
	err := s.AppendDecisionRetraction(store.DecisionRetraction{
		DecisionID:  id,
		Reason:      reason,
		RetractedBy: by,
		RecordedAt:  out.RetractedAt,
	}, func(existing []store.DecisionRetraction) error {
		for _, r := range existing {
			if r.DecisionID == id {
				return fmt.Errorf("%w: %s at %s", ErrAlreadyRetracted, id, r.RecordedAt)
			}
		}
		return nil
	})
	if err != nil {
		return Retraction{}, err
	}
	return out, nil
}

// Confirm appends one confirmation for a stored decision. The id must be
// stored (ErrUnknownRef otherwise) and not already confirmed
// (ErrAlreadyConfirmed). It does not update the decisions row, mint an id,
// or change a retraction or a supersedes edge. Load then reports a stored
// hypothesis as StatusDecision. Effective status is still computed from
// retractions and supersedes edges.
func Confirm(s *store.Store, id string) error {
	id = strings.TrimSpace(id)
	if !idPattern.MatchString(id) {
		return fmt.Errorf("decision id must be 1-128 letters, digits, dot, underscore, or dash")
	}
	if err := known(s, Endpoint{Kind: KindDecision, Ref: id}, nil); err != nil {
		return err
	}
	at := now()
	return s.AppendDecisionConfirmation(store.DecisionConfirmation{
		DecisionID: id,
		RecordedAt: at,
	}, func(existing []store.DecisionConfirmation) error {
		for _, c := range existing {
			if c.DecisionID == id {
				return fmt.Errorf("%w: %s at %s", ErrAlreadyConfirmed, id, c.RecordedAt)
			}
		}
		return nil
	})
}

// resolve fills EffectiveStatus and SupersededBy from the edges. An edge
// "from supersedes to" means from replaces to. Only an edge whose two
// endpoints are both stored decisions, and are different decisions, counts; any
// other supersedes edge is still listed in Edges but changes no status.
// Replacement is direct, not transitive: when b supersedes a and c
// supersedes b, a is superseded by b and b by c. A reader follows the chain
// through SupersededBy. A retracted record is EffectiveRetracted even when
// it is also superseded, and its SupersededBy is still filled. Retracting a
// decision does not change the status of the decisions it supersedes.
// Nothing here writes to the store.
func resolve(g *Graph) {
	stored := make(map[string]bool, len(g.Decisions))
	for _, d := range g.Decisions {
		stored[d.ID] = true
	}
	by := map[string][]string{}
	seen := map[[2]string]bool{}
	for _, e := range g.Edges {
		if !countsAsSupersedes(e, stored) {
			continue
		}
		pair := [2]string{e.To.Ref, e.From.Ref}
		if seen[pair] {
			continue
		}
		seen[pair] = true
		by[e.To.Ref] = append(by[e.To.Ref], e.From.Ref)
	}
	for i := range g.Decisions {
		d := &g.Decisions[i]
		d.SupersededBy = by[d.ID]
		switch {
		case d.Retraction != nil:
			d.EffectiveStatus = EffectiveRetracted
		case len(d.SupersededBy) > 0:
			d.EffectiveStatus = EffectiveSuperseded
		default:
			d.EffectiveStatus = EffectiveActive
		}
	}
	resolveRelations(g, stored, by)
}

// resolveRelations fills the fields blocks, conflicts_with, refines,
// validates, and contradicts drive. Only an edge that countsAs its relation
// (two different stored decisions) counts for blocks, conflicts_with, and
// refines; validates and contradicts count only when they point to a stored
// decision from another endpoint. Any other stored edge, such as one an
// older sdf wrote before the endpoint kinds were enforced, is listed in
// Edges and drives nothing. Ids are listed once each, in edge order.
//
//   - BlockedBy: every decision with a blocks edge to this one.
//     OpenBlockers: those still unsettled. A blocker is unsettled when any
//     of its current heads is a hypothesis. A head is found by following
//     SupersededBy from the blocker until an active decision is reached; a
//     retracted decision on the way contributes no head, because a withdrawn
//     blocker blocks nothing. So a blocking hypothesis clears once its
//     read-time status is decision (an owner confirm appends that event
//     for the same id, or a decision record supersedes it), or once it is
//     retracted. A blocker that reaches no head is open when any path from
//     it runs into a supersedes cycle (an older sdf could store one), even
//     if its other paths end in a retraction: no decision record settled
//     it. It is settled when every path ends in a retraction. See
//     headResolver. Blocked: the record is active and OpenBlockers is not
//     empty.
//   - ConflictsWith: the other side of every conflicts_with edge.
//     Conflicted: the record is active and at least one of those is active.
//   - RefinedBy: every decision with a refines edge to this one. The record
//     keeps its own EffectiveStatus.
//   - Challenged: the record is active and the latest validates or
//     contradicts edge to it, in edge order, is contradicts. A validates or
//     contradicts edge from a decision that is not active (retracted or
//     superseded) counts for nothing, as a withdrawn blocker blocks nothing:
//     it neither challenges nor clears a challenge. A session or commit
//     source always counts.
func resolveRelations(g *Graph, stored map[string]bool, supersededBy map[string][]string) {
	index := make(map[string]int, len(g.Decisions))
	for i, d := range g.Decisions {
		if _, dup := index[d.ID]; !dup {
			index[d.ID] = i
		}
	}
	add := func(m map[string][]string, seen map[[2]string]bool, key, val string) {
		if seen[[2]string{key, val}] {
			return
		}
		seen[[2]string{key, val}] = true
		m[key] = append(m[key], val)
	}
	blockedBy, conflicts, refinedBy := map[string][]string{}, map[string][]string{}, map[string][]string{}
	seenB, seenC, seenR := map[[2]string]bool{}, map[[2]string]bool{}, map[[2]string]bool{}
	active := func(id string) bool {
		i, ok := index[id]
		return ok && g.Decisions[i].EffectiveStatus == EffectiveActive
	}
	challenged := map[string]bool{}
	for _, e := range g.Edges {
		switch {
		case countsAs(e, stored, RelBlocks):
			add(blockedBy, seenB, e.To.Ref, e.From.Ref)
		case countsAs(e, stored, RelConflictsWith):
			add(conflicts, seenC, e.To.Ref, e.From.Ref)
			add(conflicts, seenC, e.From.Ref, e.To.Ref)
		case countsAs(e, stored, RelRefines):
			add(refinedBy, seenR, e.To.Ref, e.From.Ref)
		case countsAsEvidence(e, stored, active):
			challenged[e.To.Ref] = e.Relation == RelContradicts
		}
	}
	alive := func(id string) bool {
		i, ok := index[id]
		return ok && g.Decisions[i].Retraction == nil
	}
	resolver := newHeadResolver(func(id string) []string { return supersededBy[id] }, alive)
	unsettled := func(blocker string) bool {
		info := resolver.resolve(blocker)
		if len(info.heads) == 0 {
			return info.cyclic
		}
		for _, h := range info.heads {
			if g.Decisions[index[h]].Status == StatusHypothesis {
				return true
			}
		}
		return false
	}
	for i := range g.Decisions {
		d := &g.Decisions[i]
		d.BlockedBy = blockedBy[d.ID]
		d.OpenBlockers = nil
		for _, b := range d.BlockedBy {
			if unsettled(b) {
				d.OpenBlockers = append(d.OpenBlockers, b)
			}
		}
		isActive := d.EffectiveStatus == EffectiveActive
		d.Blocked = isActive && len(d.OpenBlockers) > 0
		d.ConflictsWith = conflicts[d.ID]
		d.Conflicted = false
		if isActive {
			for _, c := range d.ConflictsWith {
				if active(c) {
					d.Conflicted = true
					break
				}
			}
		}
		d.RefinedBy = refinedBy[d.ID]
		d.Challenged = isActive && challenged[d.ID]
	}
}

// countsAsEvidence is the one rule, shared by resolveRelations and
// LatestEvidence, for whether a stored validates or contradicts edge counts
// toward Challenged: it points to a stored decision from another endpoint,
// and a decision source is active. A session or commit source always counts.
func countsAsEvidence(e Edge, stored map[string]bool, active func(string) bool) bool {
	return (e.Relation == RelValidates || e.Relation == RelContradicts) &&
		e.To.Kind == KindDecision && stored[e.To.Ref] && e.From != e.To &&
		(e.From.Kind != KindDecision || active(e.From.Ref))
}

// LatestEvidence returns the last validates or contradicts edge to the
// decision id, in edge order, that counts toward Challenged, and false when
// none does. g must come from Load, so EffectiveStatus is resolved. A
// record's Challenged is true exactly when it is active and this edge is
// contradicts. To ask for many decisions, use LatestEvidenceByDecision,
// which reads the edges once.
func LatestEvidence(g Graph, id string) (Edge, bool) {
	e, ok := latestEvidence(g, func(ref string) bool { return ref == id })[id]
	return e, ok
}

// LatestEvidenceByDecision is LatestEvidence for every decision at once: a
// map from decision id to its latest counted validates or contradicts
// edge, built in one pass over g.Edges. A decision with none is absent.
func LatestEvidenceByDecision(g Graph) map[string]Edge {
	return latestEvidence(g, func(string) bool { return true })
}

func latestEvidence(g Graph, want func(id string) bool) map[string]Edge {
	stored := make(map[string]bool, len(g.Decisions))
	isActive := make(map[string]bool, len(g.Decisions))
	for _, d := range g.Decisions {
		if !stored[d.ID] {
			stored[d.ID] = true
			isActive[d.ID] = d.EffectiveStatus == EffectiveActive
		}
	}
	active := func(ref string) bool { return isActive[ref] }
	out := map[string]Edge{}
	for _, e := range g.Edges {
		if e.To.Kind == KindDecision && want(e.To.Ref) && countsAsEvidence(e, stored, active) {
			out[e.To.Ref] = e
		}
	}
	return out
}

// headInfo is what following supersedes from one decision resolves to.
// heads are the current heads reached, once each, in the order first
// reached. cyclic is true when some path from the decision runs into a
// supersedes cycle. Both depend only on the decision, not on the path
// that reached it, so they can be shared.
type headInfo struct {
	heads  []string
	cyclic bool
}

// headResolver resolves headInfo for decisions, memoized per id, in time
// linear in the decisions and supersedes edges reached. A walk that tried
// every path would double with each diamond (b and c both supersede a, d
// supersedes both) in a chain of them.
//
// next(id) lists the decisions that supersede id; alive(id) is false for
// a retracted or unknown decision, which ends a path with no head. A
// live decision nothing supersedes is a head.
//
// A cyclic flag found on one path cannot be cached for a node as is: in
// a depth-first walk, whether a node "sees" a cycle depends on what is on
// the current path. So the resolver groups decisions into strongly
// connected components (Tarjan) first. A decision is cyclic when its
// component has more than one decision (countsAs leaves no supersedes
// self-edge) or when any component it reaches is cyclic. Components
// complete in reverse topological order, so a component's successors
// are always resolved before it, and every member of a cycle gets the
// same answer whichever member the walk entered by.
type headResolver struct {
	next  func(id string) []string
	alive func(id string) bool
	memo  map[string]*headInfo

	order   map[string]int // Tarjan discovery index
	low     map[string]int
	onStack map[string]bool
	stack   []string
	counter int
}

func newHeadResolver(next func(string) []string, alive func(string) bool) *headResolver {
	return &headResolver{
		next: next, alive: alive,
		memo:  map[string]*headInfo{},
		order: map[string]int{}, low: map[string]int{}, onStack: map[string]bool{},
	}
}

func (r *headResolver) resolve(id string) *headInfo {
	if _, seen := r.order[id]; !seen {
		r.visit(id)
	}
	return r.memo[id]
}

func (r *headResolver) visit(v string) {
	r.order[v], r.low[v] = r.counter, r.counter
	r.counter++
	r.stack = append(r.stack, v)
	r.onStack[v] = true
	if r.alive(v) {
		for _, w := range r.next(v) {
			if _, seen := r.order[w]; !seen {
				r.visit(w)
				r.low[v] = min(r.low[v], r.low[w])
			} else if r.onStack[w] {
				r.low[v] = min(r.low[v], r.order[w])
			}
		}
	}
	if r.low[v] != r.order[v] {
		return
	}
	var members []string
	for {
		n := len(r.stack) - 1
		w := r.stack[n]
		r.stack = r.stack[:n]
		r.onStack[w] = false
		members = append(members, w)
		if w == v {
			break
		}
	}
	info := &headInfo{cyclic: len(members) > 1}
	seen := map[string]bool{}
	addHead := func(h string) {
		if !seen[h] {
			seen[h] = true
			info.heads = append(info.heads, h)
		}
	}
	// Members are popped in reverse; walk them in discovery order so heads
	// come out in the order a walk first reaches them.
	for i := len(members) - 1; i >= 0; i-- {
		m := members[i]
		if !r.alive(m) {
			continue
		}
		next := r.next(m)
		if len(next) == 0 {
			addHead(m)
		}
		for _, w := range next {
			sub := r.memo[w] // nil for a member of this component
			if sub == nil {
				continue
			}
			info.cyclic = info.cyclic || sub.cyclic
			for _, h := range sub.heads {
				addHead(h)
			}
		}
	}
	for _, m := range members {
		r.memo[m] = info
	}
}

// WriteJSON writes the graph the way the summary JSON is written.
func WriteJSON(w io.Writer, g Graph) error {
	if g.Decisions == nil {
		g.Decisions = []Record{}
	}
	if g.Edges == nil {
		g.Edges = []Edge{}
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(g)
}

// WriteText writes the graph as two tables, decisions then edges, in the
// order Load returns them. It reads the same Graph that WriteJSON and
// GET /api/decisions write, so the two views cannot disagree. A cell that
// holds a control character or invalid UTF-8 is printed Go-quoted so it
// cannot break the columns or the terminal. An empty source or decided-by
// prints as "-". An empty category prints as "implementation". The legacy
// decided-by words print with a marker, for example "user (legacy)".
// EFFECTIVE is the read-time status Load computed, see
// Record. Alternatives and reason, when set, follow the row on indented
// "alternatives: " and "reason: " lines in the STATEMENT column, and a
// retraction on a "retracted: TIME [by WHO][; reason: TEXT]" line.
func WriteText(w io.Writer, g Graph) error {
	if len(g.Decisions) == 0 && len(g.Edges) == 0 {
		_, err := io.WriteString(w, "No decisions in the store.\n")
		return err
	}
	decisions := [][]string{{"ID", "STATUS", "CATEGORY", "EFFECTIVE", "DECIDED BY", "RECORDED AT", "SOURCE", "STATEMENT"}}
	for _, d := range g.Decisions {
		row := []string{d.ID, d.Status, DisplayCategory(d.Category), effectiveText(d) + flagsText(d), AttributionText(d.DecidedBy, d.DecidedBySource, d.ActorID), d.RecordedAt, orDash(d.Source), d.Statement}
		decisions = append(decisions, row)
		// Alternatives and reason are free text, up to 500 bytes each, so
		// they go on their own lines under STATEMENT instead of widening
		// every row. The leading cells are empty so the columns still line
		// up. The value is quoted by the same rule as any cell; the label
		// stays outside the quotes.
		for _, extra := range [][2]string{{"alternatives", d.Alternatives}, {"reason", d.Reason}} {
			if extra[1] == "" {
				continue
			}
			line := make([]string, len(row))
			line[len(row)-1] = extra[0] + ": " + cell(extra[1])
			decisions = append(decisions, line)
		}
		for _, extra := range relationLines(d) {
			line := make([]string, len(row))
			line[len(row)-1] = extra
			decisions = append(decisions, line)
		}
		for _, glob := range d.Paths {
			line := make([]string, len(row))
			line[len(row)-1] = "path: " + cell(glob)
			decisions = append(decisions, line)
		}
		if r := d.Retraction; r != nil {
			text := "retracted: " + cell(r.RetractedAt)
			if r.RetractedBy != "" {
				text += " by " + cell(r.RetractedBy)
			}
			if r.Reason != "" {
				text += "; reason: " + cell(r.Reason)
			}
			line := make([]string, len(row))
			line[len(row)-1] = text
			decisions = append(decisions, line)
		}
	}
	edges := [][]string{{"RELATION", "FROM", "TO", "RECORDED AT"}}
	for _, e := range g.Edges {
		edges = append(edges, []string{e.Relation, endpointText(e.From), endpointText(e.To), e.RecordedAt})
	}
	if err := writeTable(w, fmt.Sprintf("Decisions: %d", len(g.Decisions)), decisions); err != nil {
		return err
	}
	if _, err := io.WriteString(w, "\n"); err != nil {
		return err
	}
	return writeTable(w, fmt.Sprintf("Edges: %d", len(g.Edges)), edges)
}

// flagsText is appended to the EFFECTIVE cell: ", blocked", ", conflicted",
// and ", challenged", in that order, for each derived flag that is set.
func flagsText(d Record) string {
	var b strings.Builder
	for _, f := range []struct {
		on   bool
		name string
	}{{d.Blocked, "blocked"}, {d.Conflicted, "conflicted"}, {d.Challenged, "challenged"}} {
		if f.on {
			b.WriteString(", " + f.name)
		}
	}
	return b.String()
}

// relationLines are the "blocked by: ", "conflicts with: ", and
// "refined by: " lines printed under STATEMENT. A blocked-by line ends with
// "(open: IDS)" when some blockers are still unsettled, or "(settled)".
func relationLines(d Record) []string {
	var out []string
	if len(d.BlockedBy) > 0 {
		text := "blocked by: " + cell(strings.Join(d.BlockedBy, ", "))
		if len(d.OpenBlockers) > 0 {
			text += " (open: " + cell(strings.Join(d.OpenBlockers, ", ")) + ")"
		} else {
			text += " (settled)"
		}
		out = append(out, text)
	}
	if len(d.ConflictsWith) > 0 {
		out = append(out, "conflicts with: "+cell(strings.Join(d.ConflictsWith, ", ")))
	}
	if len(d.RefinedBy) > 0 {
		out = append(out, "refined by: "+cell(strings.Join(d.RefinedBy, ", ")))
	}
	return out
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// effectiveText is the EFFECTIVE cell: "active", or "superseded by" and the
// replacing ids. A record built by hand with no effective status prints "-".
func effectiveText(d Record) string {
	switch {
	case d.EffectiveStatus == EffectiveRetracted && len(d.SupersededBy) > 0:
		return "retracted, superseded by " + strings.Join(d.SupersededBy, ", ")
	case d.EffectiveStatus == EffectiveSuperseded && len(d.SupersededBy) > 0:
		return "superseded by " + strings.Join(d.SupersededBy, ", ")
	case d.EffectiveStatus == "":
		return "-"
	default:
		return d.EffectiveStatus
	}
}

// writeTable prints a title line, then the header and rows aligned by
// column. A table with no rows prints the title only.
func writeTable(w io.Writer, title string, rows [][]string) error {
	if _, err := io.WriteString(w, title+"\n"); err != nil {
		return err
	}
	if len(rows) < 2 {
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, row := range rows {
		cells := make([]string, len(row))
		for i, c := range row {
			cells[i] = cell(c)
		}
		if _, err := io.WriteString(tw, strings.Join(cells, "\t")+"\n"); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func cell(s string) string {
	if utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0 {
		return s
	}
	return strconv.QuoteToASCII(s)
}

func newRecord(in RecordInput, recordedAt string) (Record, error) {
	id := strings.TrimSpace(in.ID)
	if !idPattern.MatchString(id) {
		return Record{}, fmt.Errorf("decision id must be 1-128 letters, digits, dot, underscore, or dash")
	}
	statement := strings.TrimSpace(in.Statement)
	if statement == "" || strings.ContainsAny(statement, "\r\n") || len(statement) > 500 {
		return Record{}, fmt.Errorf("statement must be one non-empty line")
	}
	switch in.Status {
	case StatusHypothesis, StatusDecision:
	default:
		return Record{}, fmt.Errorf("status must be %q or %q", StatusHypothesis, StatusDecision)
	}
	source := strings.TrimSpace(in.Source)
	if strings.ContainsAny(source, "\r\n") || len(source) > 500 {
		return Record{}, fmt.Errorf("source must be one line")
	}
	decidedBy := strings.TrimSpace(in.DecidedBy)
	if decidedBy != "" && !ValidDecidedBy(decidedBy) {
		return Record{}, fmt.Errorf("decided-by must be a GitHub login (letters, digits, and single hyphens, at most 39 characters)")
	}
	if legacyCaseVariant(decidedBy) {
		return Record{}, fmt.Errorf("decided-by %q must be the exact legacy word %q or %q", decidedBy, DecidedByUser, DecidedByAgent)
	}
	decidedBySource := strings.TrimSpace(in.DecidedBySource)
	switch decidedBySource {
	case "", DecidedBySourceFlag, DecidedBySourceGH, DecidedBySourceGit, DecidedBySourceOS:
	default:
		return Record{}, fmt.Errorf("decided-by source must be %q, %q, %q, or %q", DecidedBySourceFlag, DecidedBySourceGH, DecidedBySourceGit, DecidedBySourceOS)
	}
	if decidedBy == "" {
		decidedBySource = ""
	}
	alternatives := strings.TrimSpace(in.Alternatives)
	if strings.ContainsAny(alternatives, "\r\n") || len(alternatives) > 500 {
		return Record{}, fmt.Errorf("alternatives must be one line")
	}
	reason := strings.TrimSpace(in.Reason)
	if strings.ContainsAny(reason, "\r\n") || len(reason) > 500 {
		return Record{}, fmt.Errorf("reason must be one line")
	}
	category := strings.TrimSpace(in.Category)
	if category != "" && !ValidCategory(category) {
		return Record{}, fmt.Errorf("category must be %s", categoryList)
	}
	if category == CategoryPolicy && in.Status != StatusDecision {
		return Record{}, fmt.Errorf("category %q requires status %q", CategoryPolicy, StatusDecision)
	}
	// A new id has no edges yet, so the record starts active.
	return withLegacy(Record{
		ID:              id,
		Statement:       statement,
		Status:          in.Status,
		RecordedAt:      recordedAt,
		Source:          source,
		DecidedBy:       decidedBy,
		DecidedBySource: decidedBySource,
		Alternatives:    alternatives,
		Reason:          reason,
		Category:        category,
		EffectiveStatus: EffectiveActive,
	}), nil
}

const categoryList = "architecture, policy, product, implementation, or operations"

// ValidCategory reports whether s is one of the five stored category tokens.
func ValidCategory(s string) bool {
	switch s {
	case CategoryArchitecture, CategoryPolicy, CategoryProduct, CategoryImplementation, CategoryOperations:
		return true
	default:
		return false
	}
}

// ValidCategoryFilter reports whether s is a list --category value: one of
// the five tokens, or the sentinel CategoryNone.
func ValidCategoryFilter(s string) bool {
	return s == CategoryNone || ValidCategory(s)
}

// DisplayCategory is the category a reader shows. Whitespace is trimmed
// first. An empty stored value (SQL NULL, or only whitespace) displays as
// implementation, matching the UI. Any other stored string, including one
// outside the five tokens, is shown as the trimmed text.
func DisplayCategory(stored string) string {
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return CategoryImplementation
	}
	return stored
}

// LegacyDecidedBy reports whether s is the stored word user or agent.
func LegacyDecidedBy(s string) bool {
	return s == DecidedByUser || s == DecidedByAgent
}

// legacyCaseVariant reports a case variant of the legacy words, such as
// User or AGENT. The exact words user and agent stay legal. New writes
// reject the variants instead of folding them, so a stored row keeps the
// bytes the caller passed when those bytes are the exact legacy words.
func legacyCaseVariant(s string) bool {
	if s == DecidedByUser || s == DecidedByAgent {
		return false
	}
	return strings.EqualFold(s, DecidedByUser) || strings.EqualFold(s, DecidedByAgent)
}

// DecidedByText is the DECIDED BY cell. Empty prints as "-". The legacy
// words print with a marker. A value sourced from the OS username prints
// with a local marker, for example "ada (local)". Any other login prints
// as itself.
func DecidedByText(s, source string) string {
	if s == "" {
		return "-"
	}
	if LegacyDecidedBy(s) {
		return s + " (legacy)"
	}
	if source == DecidedBySourceOS {
		return s + " (local)"
	}
	return s
}

// AttributionText is DecidedByText followed by the actor that wrote the
// decision, when one is known.
func AttributionText(s, source, actor string) string {
	text := DecidedByText(s, source)
	if actor == "" {
		return text
	}
	return text + " (actor " + actor + ")"
}

func withLegacy(rec Record) Record {
	rec.DecidedByLegacy = LegacyDecidedBy(rec.DecidedBy)
	return rec
}

// newEdge checks the relation and both endpoints as the caller gave them,
// so an alias keeps its name and its ends here; canonical stores it.
func newEdge(in EdgeInput, recordedAt string) (Edge, error) {
	switch in.Relation {
	case RelConstrains, RelImplements, RelSupersedes, RelValidates, RelContradicts,
		RelBlocks, RelConflictsWith, RelRefines, AliasBlockedBy, AliasDependsOn:
	default:
		return Edge{}, fmt.Errorf("%s", relationList)
	}
	from, err := endpoint(in.From)
	if err != nil {
		return Edge{}, fmt.Errorf("from: %w", err)
	}
	to, err := endpoint(in.To)
	if err != nil {
		return Edge{}, fmt.Errorf("to: %w", err)
	}
	return Edge{Relation: in.Relation, From: from, To: to, RecordedAt: recordedAt}, nil
}

// canonical returns the edge in its stored form. It runs after checkKinds,
// so every error before it names the ends as the caller gave them.
//
//   - blocked_by and depends_on become blocks with the ends swapped: "b
//     blocked_by a" and "b depends_on a" both store "a blocks b".
//   - conflicts_with is symmetric: the smaller endpoint goes first, so "a
//     conflicts_with b" and "b conflicts_with a" are the same stored edge.
func canonical(e Edge) Edge {
	switch e.Relation {
	case AliasBlockedBy, AliasDependsOn:
		e.Relation = RelBlocks
		e.From, e.To = e.To, e.From
	case RelConflictsWith:
		if endpointText(e.To) < endpointText(e.From) {
			e.From, e.To = e.To, e.From
		}
	}
	return e
}

func endpoint(e Endpoint) (Endpoint, error) {
	ref := strings.TrimSpace(e.Ref)
	switch e.Kind {
	case KindDecision, KindSession:
		if !idPattern.MatchString(ref) {
			return Endpoint{}, fmt.Errorf("%s ref must be 1-128 letters, digits, dot, underscore, or dash", e.Kind)
		}
	case KindCommit:
		ref = strings.ToLower(ref)
		if !fullIDPattern.MatchString(ref) {
			return Endpoint{}, fmt.Errorf("commit ref must be 40 hex characters, or 64 for sha256")
		}
	default:
		return Endpoint{}, fmt.Errorf("kind must be decision, session, or commit")
	}
	return Endpoint{Kind: e.Kind, Ref: ref}, nil
}

func known(s graphStore, e Endpoint, exists []string) error {
	switch e.Kind {
	case KindDecision:
		rows, err := s.LoadDecisions()
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.ID == e.Ref {
				return nil
			}
		}
		return fmt.Errorf("%w: decision %s", ErrUnknownRef, e.Ref)
	case KindSession:
		ok, err := s.KnownSession(e.Ref)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: session %s", ErrUnknownRef, e.Ref)
		}
		return nil
	case KindCommit:
		for _, sha := range exists {
			if strings.ToLower(strings.TrimSpace(sha)) == e.Ref {
				return nil
			}
		}
		ok, err := s.KnownCommit(e.Ref)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: commit %s", ErrUnknownRef, e.Ref)
		}
		return nil
	default:
		return fmt.Errorf("kind must be decision, session, or commit")
	}
}

func now() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000000-07:00")
}
