package recall

import (
	"io"
	"strings"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/store"
)

// AutoLink is the receiver's commit-link path on the harness fixtures.
// AfterIngest runs Next (nil is SkillOnly) and then decision.AutoLinkGitCommits
// on the fixture's decoded log events. That function links a commit when
// the event carries sdf.git.decision values, or when the commit's session
// already implements exactly one active decision. It does not infer a
// decision, and it does not read Fixture.Labels.
//
// The events passed in are the decoded logs, including a trailer attribute
// when the fixture has one. The receiver strips that attribute before
// insert and still passes the original events; linking reads the events,
// not the stored row. Rejection lines are discarded. They name a commit
// SHA and, when the id is valid, a decision id.
type AutoLink struct {
	Next Recorder
}

// Name is Next's name plus "+autolink". A nil Next is "skill-only+autolink".
func (a AutoLink) Name() string {
	n := "skill-only"
	if a.Next != nil && a.Next.Name() != "" {
		n = a.Next.Name()
	}
	if strings.HasSuffix(n, "+autolink") {
		return n
	}
	return n + "+autolink"
}

// AfterIngest records with Next and then auto-links git commits.
func (a AutoLink) AfterIngest(s *store.Store, fx Fixture) error {
	next := a.Next
	if next == nil {
		next = SkillOnly{}
	}
	if err := next.AfterIngest(s, fx); err != nil {
		return err
	}
	recs, err := decodeLogs(fx)
	if err != nil {
		return err
	}
	return decision.AutoLinkGitCommits(s, recs, io.Discard)
}
