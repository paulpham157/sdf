package decision

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

// AttrGitDecision is the sdf.git.commit log attribute the post-commit hook
// uses to send SDF-Decision trailer values. AutoLinkGitCommits reads it and
// appends commit-implements-decision edges. The attribute itself is not
// stored; see WithoutGitDecisionAttributes.
const AttrGitDecision = "sdf.git.decision"

const gitHookCommitEvent = "sdf.git.commit"

// WithoutGitDecisionAttributes returns a copy of records with
// AttrGitDecision removed from every record, so a hook event or any other
// payload cannot persist a trailer value in the store. The input slice and
// its attribute maps are not modified.
func WithoutGitDecisionAttributes(records []record.Record) []record.Record {
	if records == nil {
		return nil
	}
	out := make([]record.Record, len(records))
	copy(out, records)
	for i, rec := range out {
		if rec.Attributes == nil {
			continue
		}
		if _, ok := rec.Attributes[AttrGitDecision]; !ok {
			continue
		}
		attrs := make(map[string]any, len(rec.Attributes)-1)
		for k, v := range rec.Attributes {
			if k == AttrGitDecision {
				continue
			}
			attrs[k] = v
		}
		out[i].Attributes = attrs
	}
	return out
}

// AutoLinkGitCommits appends implements edges for each sdf.git.commit
// record, after those events have been inserted so KnownCommit succeeds.
//
// When the record carries one or more AttrGitDecision values (Option B,
// from SDF-Decision trailers), each valid id is linked. Unknown, retracted,
// or duplicate ids are rejected and logged; invalid ids are dropped and
// logged. No ghost edge is created.
//
// When no decision ids were sent (Option A), and the commit's session
// already implements exactly one active decision, that decision is linked.
// Zero targets are a no-op. More than one is logged and skipped, so the
// graph is not guessed. A validates or contradicts session edge is not an
// implements target. Option B, when any id was sent, does not also apply
// Option A.
//
// log receives rejection lines that name only the commit SHA and, when the
// id is a valid decision id, that id or a session id. An id that fails
// idPattern is logged as "invalid id" with the SHA only; the raw value is
// never written. A nil log is discarded.
//
// Each stored edge records exists. The git check runs only after the
// target decision is known to exist and is not retracted, and only when
// an edge will be written or a stored false can be upgraded. True means
// CommitExists confirmed the full id in the event's sdf.git.repo checkout,
// a directory on this machine. False (unverified) is a missing checkout, a
// short id, or an object that is not a commit in that checkout. A pair
// this call does not ask git about, because it is past the per-request cap
// or the batch's git budget, is stored as not-checked. Readers still
// report that as unverified. It is not a git miss and it is not NULL.
// The check's error is not returned and is not logged. One call caches
// each (checkout, sha) pair and spends at most commitExistsBudget in git.
// That clock starts at the first git lookup. A later event that confirms
// the object upgrades a stored false or a not-checked row to true. A
// stored true is left true. NULL is left NULL.
func AutoLinkGitCommits(s *store.Store, records []record.Record, log io.Writer) error {
	return autoLink(s, records, log)
}

// AutoLinkGitCommitsTx is AutoLinkGitCommits on an open ingest transaction.
// The commit events are already in that transaction, so KnownCommit sees
// them before the transaction commits. A replay whose rows were ignored by
// ON CONFLICT still runs this, and a duplicate edge is not written again.
func AutoLinkGitCommitsTx(tx *store.Tx, records []record.Record, log io.Writer) error {
	return autoLink(tx, records, log)
}

func autoLink(s graphStore, records []record.Record, log io.Writer) error {
	if log == nil {
		log = io.Discard
	}
	cache := &commitExistsCache{}
	defer cache.stop()
	for _, rec := range records {
		if !isGitHookCommit(rec) {
			continue
		}
		sha := hookCommitSHA(rec)
		if sha == "" {
			continue
		}
		if err := autoLinkOne(s, rec, sha, decisionIDsFrom(rec), cache, log); err != nil {
			return err
		}
	}
	return nil
}

// maxCommitExistsChecks is how many distinct (checkout, sha) pairs one
// AutoLinkGitCommits call will ask git about. A batch of events that name
// no decision, or only an unknown or retracted one, never asks. Pairs past
// the cap are stored not-checked and do not start git.
var maxCommitExistsChecks = 32

// commitExistsBudget is the total time one AutoLinkGitCommits call may
// spend inside git. The clock starts at the first lookup, after the
// decision id has been accepted. Each command still has its own shorter
// deadline, and that deadline leaves room for WaitDelay inside the time
// still left on this clock.
const commitExistsBudget = 5 * time.Second

// runCommitExists is CommitExists bound to the batch context. Tests replace
// it. A canceled context must return before git runs.
var runCommitExists = commitExistsContext

// beforePrepareImplements runs at the start of the decision-id check.
// Tests spend time here to show the git budget has not started yet.
var beforePrepareImplements func()

// onExistsBudgetStart runs once, when the git budget clock starts.
var onExistsBudgetStart func()

type existsOutcome int

const (
	existsSkip existsOutcome = iota // git was not asked
	existsNo                        // git, or a check that does not need git, said no
	existsYes
)

// commitExistsCache remembers CommitExists results for one ingest.
type commitExistsCache struct {
	ctx     context.Context
	cancel  context.CancelFunc
	done    map[string]bool
	skipped map[string]bool
	n       int
}

func (c *commitExistsCache) stop() {
	if c.cancel != nil {
		c.cancel()
	}
}

func (c *commitExistsCache) ensureBudget() bool {
	if c.ctx == nil {
		c.ctx, c.cancel = context.WithTimeout(context.Background(), commitExistsBudget)
		if onExistsBudgetStart != nil {
			onExistsBudgetStart()
		}
	}
	return c.ctx.Err() == nil
}

func (c *commitExistsCache) lookup(rec record.Record, sha string) existsOutcome {
	if _, ok := FullCommitSHA(sha); !ok {
		return existsNo
	}
	checkout := eventCheckout(rec)
	if checkout == "" {
		return existsNo
	}
	if c.done == nil {
		c.done = map[string]bool{}
	}
	key := checkout + "\x00" + sha
	if v, ok := c.done[key]; ok {
		if v {
			return existsYes
		}
		return existsNo
	}
	if c.skipped[key] {
		return existsSkip
	}
	if c.n >= maxCommitExistsChecks {
		return existsSkip
	}
	if !c.ensureBudget() {
		return existsSkip
	}
	c.n++
	err := runCommitExists(c.ctx, checkout, sha)
	if err == nil {
		c.done[key] = true
		return existsYes
	}
	if errors.Is(err, errExistsNotRun) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		if c.skipped == nil {
			c.skipped = map[string]bool{}
		}
		c.skipped[key] = true
		return existsSkip
	}
	c.done[key] = false
	return existsNo
}

func autoLinkOne(s graphStore, rec record.Record, sha string, ids []string, cache *commitExistsCache, log io.Writer) error {
	if len(ids) > 0 {
		for _, id := range ids {
			if !idPattern.MatchString(id) {
				// Do not log the raw value: it may contain a newline, a
				// commit message, or a secret.
				fmt.Fprintf(log, "sdf: git.commit: rejected auto-link of commit:%s: invalid id\n", sha)
				continue
			}
			if err := linkCommit(s, rec, sha, id, cache, log); err != nil {
				return err
			}
		}
		return nil
	}
	var session string
	if rec.SessionID != nil {
		session = *rec.SessionID
	}
	if session == "" {
		return nil
	}
	targets, err := sessionImplementTargets(s, session)
	if err != nil {
		return err
	}
	switch len(targets) {
	case 0:
		return nil
	case 1:
		return linkCommit(s, rec, sha, targets[0], cache, log)
	default:
		fmt.Fprintf(log, "sdf: git.commit: skipped auto-link of commit:%s: session %s implements more than one decision (%s)\n", sha, session, strings.Join(targets, ", "))
		return nil
	}
}

func linkCommit(s graphStore, rec record.Record, sha, id string, cache *commitExistsCache, log io.Writer) error {
	flag, present, err := prepareImplements(s, sha, id)
	if err != nil {
		if errors.Is(err, ErrUnknownRef) || errors.Is(err, ErrRetracted) {
			fmt.Fprintf(log, "sdf: git.commit: rejected auto-link of commit:%s to decision:%s: %v\n", sha, id, err)
			return nil
		}
		return err
	}
	// A stored true stays true. NULL was not a git check (a manual link)
	// and is not upgraded. Neither case starts git.
	if present && (flag == nil || *flag) {
		fmt.Fprintf(log, "sdf: git.commit: rejected auto-link of commit:%s to decision:%s: %v\n", sha, id, duplicateImplements(sha, id))
		return nil
	}
	outcome := cache.lookup(rec, sha)
	if present {
		switch outcome {
		case existsYes:
			updated, upErr := s.PromoteDecisionEdgeExists(RelImplements, KindCommit, sha, KindDecision, id)
			if upErr != nil {
				return upErr
			}
			if updated {
				return nil
			}
		case existsNo:
			if _, upErr := s.RecordDecisionEdgeCheckedMiss(RelImplements, KindCommit, sha, KindDecision, id); upErr != nil {
				return upErr
			}
		}
		fmt.Fprintf(log, "sdf: git.commit: rejected auto-link of commit:%s to decision:%s: %v\n", sha, id, duplicateImplements(sha, id))
		return nil
	}
	exists := outcome == existsYes
	_, _, err = linkOn(s, EdgeInput{
		Relation:        RelImplements,
		From:            Endpoint{Kind: KindCommit, Ref: sha},
		To:              Endpoint{Kind: KindDecision, Ref: id},
		CommitExists:    &exists,
		ExistsUnchecked: outcome == existsSkip,
	})
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrDuplicateEdge) {
		switch outcome {
		case existsYes:
			updated, upErr := s.PromoteDecisionEdgeExists(RelImplements, KindCommit, sha, KindDecision, id)
			if upErr != nil {
				return upErr
			}
			if updated {
				return nil
			}
		case existsNo:
			if _, upErr := s.RecordDecisionEdgeCheckedMiss(RelImplements, KindCommit, sha, KindDecision, id); upErr != nil {
				return upErr
			}
		}
	}
	if errors.Is(err, ErrUnknownRef) || errors.Is(err, ErrRetracted) || errors.Is(err, ErrDuplicateEdge) {
		fmt.Fprintf(log, "sdf: git.commit: rejected auto-link of commit:%s to decision:%s: %v\n", sha, id, err)
		return nil
	}
	return err
}

func duplicateImplements(sha, id string) error {
	return fmt.Errorf("%w: %s %s %s", ErrDuplicateEdge,
		endpointText(Endpoint{Kind: KindCommit, Ref: sha}),
		RelImplements,
		endpointText(Endpoint{Kind: KindDecision, Ref: id}))
}

// prepareImplements reports whether an implements edge from sha to id may
// be written. An unknown or retracted decision is an error and does not
// start git. present is true when that edge is already stored; flag is its
// exists value, nil when the edge did not record a check. s may be the
// open ingest transaction, so the read sees rows that transaction inserted.
func prepareImplements(s graphStore, sha, id string) (flag *bool, present bool, err error) {
	if beforePrepareImplements != nil {
		beforePrepareImplements()
	}
	g, err := loadGraph(context.Background(), s)
	if err != nil {
		return nil, false, err
	}
	found := false
	for _, d := range g.Decisions {
		if d.ID != id {
			continue
		}
		found = true
		if d.Retraction != nil || d.EffectiveStatus == EffectiveRetracted {
			return nil, false, fmt.Errorf("%w: %s takes no new edges", ErrRetracted, endpointText(Endpoint{Kind: KindDecision, Ref: id}))
		}
		break
	}
	if !found {
		return nil, false, fmt.Errorf("%w: decision %s", ErrUnknownRef, id)
	}
	for _, e := range g.Edges {
		if e.Relation != RelImplements || e.From.Kind != KindCommit || e.From.Ref != sha || e.To.Kind != KindDecision || e.To.Ref != id {
			continue
		}
		return e.Exists, true, nil
	}
	return nil, false, nil
}

func sessionImplementTargets(s graphStore, session string) ([]string, error) {
	g, err := loadGraph(context.Background(), s)
	if err != nil {
		return nil, err
	}
	var targets []string
	seen := map[string]bool{}
	for _, e := range g.Edges {
		if e.Relation != RelImplements || e.From.Kind != KindSession || e.From.Ref != session || e.To.Kind != KindDecision {
			continue
		}
		if seen[e.To.Ref] {
			continue
		}
		for _, d := range g.Decisions {
			if d.ID == e.To.Ref && d.EffectiveStatus == EffectiveActive {
				seen[e.To.Ref] = true
				targets = append(targets, e.To.Ref)
				break
			}
		}
	}
	return targets, nil
}

func isGitHookCommit(rec record.Record) bool {
	if rec.Signal != "logs" || rec.Name == nil || *rec.Name != gitHookCommitEvent {
		return false
	}
	return true
}

func eventCheckout(rec record.Record) string {
	if rec.Attributes == nil {
		return ""
	}
	checkout, ok := rec.Attributes["sdf.git.repo"].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(checkout)
}

func hookCommitSHA(rec record.Record) string {
	sha, ok := rec.Attributes["vcs.ref.head.revision"].(string)
	if !ok {
		return ""
	}
	sha = strings.ToLower(strings.TrimSpace(sha))
	if !shaPattern.MatchString(sha) {
		return ""
	}
	return sha
}

func decisionIDsFrom(rec record.Record) []string {
	if rec.Attributes == nil {
		return nil
	}
	return uniqueDecisionIDs(rec.Attributes[AttrGitDecision])
}

func uniqueDecisionIDs(v any) []string {
	var raw []string
	switch t := v.(type) {
	case string:
		if s := strings.TrimSpace(t); s != "" {
			raw = append(raw, s)
		}
	case []any:
		for _, item := range t {
			s, ok := item.(string)
			if !ok {
				continue
			}
			if s = strings.TrimSpace(s); s != "" {
				raw = append(raw, s)
			}
		}
	case []string:
		for _, s := range t {
			if s = strings.TrimSpace(s); s != "" {
				raw = append(raw, s)
			}
		}
	default:
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, id := range raw {
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}
