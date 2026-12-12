package decision

import (
	"fmt"
	"io"
	"strings"

	"github.com/paulpham157/sdf/internal/store"
)

// PushCommit is one commit a git push would send: its SHA (lowercase hex)
// and the values of its SDF-Decision trailers, read by the caller with
// git log --format=%(trailers:key=SDF-Decision,valueonly). Nothing else
// from the commit message is read. Changed file names, never content, are
// a separate list (PushPath) for the path-scope warning.
type PushCommit struct {
	SHA      string
	Trailers []string
}

// PushReport is what CheckPush found for the pushed commits.
//
//   - Pushed: commits checked (merge commits are left out by the caller).
//   - Recorded: of those, the commits the check judged. Outside strict
//     block, that is a stored event naming the SHA (store.LoadCommitEvents)
//     or an SDF-Decision trailer. A commit SDF never saw and with no
//     trailer is not judged. Strict block judges every pushed commit.
//   - Covered: judged commits that pass (see CheckPush and ClassifyPushStrict).
//   - Missing: judged commits that do not pass, in push order.
//   - Strict: true when ClassifyPushStrict produced the report. WritePushText
//     uses it for the block-mode wording.
type PushReport struct {
	Pushed   int
	Recorded int
	Covered  int
	Missing  []PushMissing
	Strict   bool
}

// PushMissing is a judged commit that did not pass. Sessions are the
// session ids stored events name for the commit. SessionDecisions are the
// active decisions some edge joins to one of those sessions, offered as the
// likely link target. Retracted names decisions the commit points at
// (implements edge or trailer) that are retracted. UnknownTrailers are
// SDF-Decision values that name no stored decision. UntrustedTrailers are
// values that name a stored decision which is not retracted; strict block
// still does not treat that claim as coverage.
type PushMissing struct {
	SHA               string
	Sessions          []string
	SessionDecisions  []string
	Retracted         []string
	UnknownTrailers   []string
	UntrustedTrailers []string
}

// CheckPush reads the decision graph (Load) and the stored commit events
// (store.LoadCommitEvents, the same rows sdf decision audit reads) and
// classifies each pushed commit with the warn-mode rules. It only reads.
//
// A recorded commit has a decision when an implements edge runs from
// commit:SHA to a stored decision that is not retracted, or when one of its
// SDF-Decision trailers names such a decision. A superseded decision still
// counts: the commit implemented what was decided at the time. Session
// links alone do not count, because the gate asks whether this commit is
// tied to a decision, not whether its session made one. The exists flag is
// not read. Strict block is ClassifyPushStrict.
func CheckPush(s *store.Store, commits []PushCommit) (PushReport, error) {
	g, err := Load(s)
	if err != nil {
		return PushReport{}, err
	}
	events, err := s.LoadCommitEvents()
	if err != nil {
		return PushReport{}, err
	}
	return ClassifyPush(g, events, commits), nil
}

// ClassifyPush is CheckPush given a graph and commit events the caller
// already loaded, so a pre-push run can classify links and path touches
// from one read of the store. It is the warn-mode rules, and the rules
// --trust-trailers keeps for --mode block.
func ClassifyPush(g Graph, events []store.CommitEvent, commits []PushCommit) PushReport {
	return checkPush(g, events, commits, pushOpts{})
}

// ClassifyPushStrict is the --mode block rules. realSessions are session
// ids LoadRealSessionIDs returned: a row that is not an sdf.git.commit.
// A nil map means no real session.
//
// Every pushed commit is judged. One is covered when an sdf.git.commit
// event for that SHA names a session id in realSessions, or when an
// implements edge to a stored decision that is not retracted has exists
// true and either source manual (sdf decision link confirmed the commit)
// or that same real session. An auto-link exists flag, including one the
// hook stored from an SDF-Decision trailer, does not cover without a real
// session. A bare trailer does not cover. An edge with exists false, unset,
// or with no recorded source does not cover on its own. A commit the hook
// never saw is not skipped: it is missing.
func ClassifyPushStrict(g Graph, events []store.CommitEvent, commits []PushCommit, realSessions map[string]bool) PushReport {
	return checkPush(g, events, commits, pushOpts{strict: true, real: realSessions})
}

// implLink is one implements edge from a commit to a stored decision.
// exists is the edge's stored flag: true, false, or nil when the edge did
// not record a check.
type implLink struct {
	id     string
	exists *bool
	source string
}

type pushOpts struct {
	strict bool
	real   map[string]bool
}

func checkPush(g Graph, events []store.CommitEvent, commits []PushCommit, opt pushOpts) PushReport {
	byID := make(map[string]Record, len(g.Decisions))
	for _, d := range g.Decisions {
		byID[d.ID] = d
	}
	implements := map[string][]implLink{}
	sessionDecisions := map[string][]string{}
	for _, e := range g.Edges {
		if e.Relation == RelImplements && e.From.Kind == KindCommit && e.To.Kind == KindDecision {
			if _, ok := byID[e.To.Ref]; ok {
				implements[e.From.Ref] = rememberImpl(implements[e.From.Ref], e.To.Ref, e.Exists, e.ExistsSource)
			}
		}
		for _, pair := range [][2]Endpoint{{e.From, e.To}, {e.To, e.From}} {
			sess, dec := pair[0], pair[1]
			if sess.Kind != KindSession || dec.Kind != KindDecision {
				continue
			}
			if d, ok := byID[dec.Ref]; ok && d.EffectiveStatus == EffectiveActive {
				sessionDecisions[sess.Ref] = appendOnce(sessionDecisions[sess.Ref], dec.Ref)
			}
		}
	}
	known := map[string]bool{}
	sessions := map[string][]string{}
	realSeen := map[string]bool{}
	for _, ev := range events {
		known[ev.SHA] = true
		if ev.SessionID != "" {
			sessions[ev.SHA] = appendOnce(sessions[ev.SHA], ev.SessionID)
		}
		if ev.Name == gitHookCommitEvent && ev.SessionID != "" && opt.real[ev.SessionID] {
			realSeen[ev.SHA] = true
		}
	}
	var out PushReport
	out.Strict = opt.strict
	for _, c := range commits {
		sha := strings.ToLower(c.SHA)
		out.Pushed++
		var trailers []string
		for _, v := range c.Trailers {
			if v = strings.TrimSpace(v); v != "" {
				trailers = appendOnce(trailers, v)
			}
		}
		if !opt.strict && !known[sha] && len(trailers) == 0 {
			continue
		}
		out.Recorded++
		miss := PushMissing{SHA: sha, Sessions: sessions[sha]}
		covered := false
		consider := func(id string) {
			if byID[id].EffectiveStatus == EffectiveRetracted {
				miss.Retracted = appendOnce(miss.Retracted, id)
				return
			}
			covered = true
		}
		for _, link := range implements[sha] {
			if opt.strict && !strictEdgeCovers(link, realSeen[sha]) {
				if byID[link.id].EffectiveStatus == EffectiveRetracted {
					miss.Retracted = appendOnce(miss.Retracted, link.id)
				}
				continue
			}
			consider(link.id)
		}
		for _, id := range trailers {
			if _, ok := byID[id]; !ok {
				miss.UnknownTrailers = appendOnce(miss.UnknownTrailers, id)
				continue
			}
			if opt.strict {
				if byID[id].EffectiveStatus == EffectiveRetracted {
					miss.Retracted = appendOnce(miss.Retracted, id)
				} else {
					miss.UntrustedTrailers = appendOnce(miss.UntrustedTrailers, id)
				}
				continue
			}
			consider(id)
		}
		if opt.strict && realSeen[sha] {
			covered = true
		}
		if covered {
			out.Covered++
			continue
		}
		for _, sid := range miss.Sessions {
			for _, id := range sessionDecisions[sid] {
				miss.SessionDecisions = appendOnce(miss.SessionDecisions, id)
			}
		}
		out.Missing = append(out.Missing, miss)
	}
	return out
}

func rememberImpl(list []implLink, id string, exists *bool, source string) []implLink {
	for i, have := range list {
		if have.id != id {
			continue
		}
		if exists != nil && *exists {
			list[i].exists = exists
		}
		list[i].source = preferExistsSource(have.source, source)
		return list
	}
	return append(list, implLink{id: id, exists: exists, source: source})
}

// strictEdgeCovers is an implements edge strict block mode trusts.
// exists must be a true confirmation. A manual link covers on its own.
// An auto-link, or a row that did not record a source, covers only when
// a real session recorded this commit.
func strictEdgeCovers(link implLink, realSeen bool) bool {
	if link.exists == nil || !*link.exists {
		return false
	}
	if link.source == ExistsSourceManual {
		return true
	}
	return realSeen
}

func preferExistsSource(have, next string) string {
	if have == ExistsSourceManual || next == "" {
		return have
	}
	if next == ExistsSourceManual || have == "" {
		return next
	}
	return have
}

func appendOnce(list []string, v string) []string {
	for _, have := range list {
		if have == v {
			return list
		}
	}
	return append(list, v)
}

// WritePushText writes the pre-push hook's report. It writes nothing when
// no pushed commit is judged, one line when every judged commit passed,
// and otherwise one block per commit. dbFlag is " --db PATH" (already
// shell-quoted) or empty. Values from the store and from trailers are
// quoted by the same rule as WriteText.
//
// Outside strict block, a passing commit has an implements edge or an
// SDF-Decision trailer naming a decision that is not retracted. Strict
// block (r.Strict) says a commit is covered by a manual implements edge
// with exists=true, or by a hook event on a real session (an auto-link
// exists flag counts only together with that session), and it names
// every SHA that is not.
func WritePushText(w io.Writer, r PushReport, dbFlag string, block bool) error {
	if r.Recorded == 0 {
		return nil
	}
	var b strings.Builder
	if len(r.Missing) == 0 {
		if r.Strict {
			fmt.Fprintf(&b, "sdf: pre-push: %d of %d pushed commits are covered by a manual implements edge with exists=true or by a hook event on a real session.\n", r.Recorded, r.Pushed)
		} else {
			fmt.Fprintf(&b, "sdf: pre-push: %d of %d pushed commits are recorded in SDF, and each has a stored decision link or an SDF-Decision trailer claim.\n", r.Recorded, r.Pushed)
		}
		_, err := io.WriteString(w, b.String())
		return err
	}
	if r.Strict {
		fmt.Fprintf(&b, "sdf: pre-push: %d of %d pushed commits are not covered in block mode:\n", len(r.Missing), r.Recorded)
	} else {
		fmt.Fprintf(&b, "sdf: pre-push: %d of %d pushed commits recorded in SDF implement no decision:\n", len(r.Missing), r.Recorded)
	}
	for _, m := range r.Missing {
		fmt.Fprintf(&b, "  commit:%s\n", m.SHA)
		if len(m.Sessions) > 0 {
			fmt.Fprintf(&b, "    session: %s\n", cellList(m.Sessions))
		}
		for _, id := range m.UnknownTrailers {
			fmt.Fprintf(&b, "    SDF-Decision trailer names %s, which is not a recorded decision\n", cell(id))
		}
		for _, id := range m.UntrustedTrailers {
			fmt.Fprintf(&b, "    SDF-Decision trailer names %s, which is a claim and is not verified evidence\n", cell(id))
		}
		for _, id := range m.Retracted {
			fmt.Fprintf(&b, "    decision:%s is retracted\n", cell(id))
		}
		if r.Strict {
			fmt.Fprintf(&b, "    no manual implements edge with exists=true, and the hook did not record it on a real session\n")
			fmt.Fprintf(&b, "    an auto-link the hook stored from an SDF-Decision trailer is not covered without a real session\n")
		}
		target := "ID"
		if len(m.SessionDecisions) > 0 {
			fmt.Fprintf(&b, "    its session is linked to: %s\n", cellList(prefixAll("decision:", m.SessionDecisions)))
			if len(m.SessionDecisions) == 1 {
				target = cell(m.SessionDecisions[0])
			}
		}
		fmt.Fprintf(&b, "    link it: sdf decision link%s --relation implements --from commit:%s --to decision:%s\n", dbFlag, m.SHA, target)
	}
	if !r.Strict {
		b.WriteString("No decision yet? Record one first: sdf decision add --id ID --statement TEXT --status decision\n")
		b.WriteString("A commit can also name its decision with an \"SDF-Decision: ID\" trailer.\n")
	}
	if block {
		b.WriteString("Push blocked (sdf pre-push mode is block). Bypass once with git push --no-verify, or SDF_PRE_PUSH=warn.\n")
	} else {
		b.WriteString("The push continues (warn mode). Skip the check with git push --no-verify or SDF_PRE_PUSH=off.\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func cellList(list []string) string {
	out := make([]string, len(list))
	for i, v := range list {
		out[i] = cell(v)
	}
	return strings.Join(out, ", ")
}

func prefixAll(prefix string, list []string) []string {
	out := make([]string, len(list))
	for i, v := range list {
		out[i] = prefix + v
	}
	return out
}
