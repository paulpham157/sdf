package corpus

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/store"
)

// ExportOptions selects how many sessions to keep and whether log text
// is copied. Content is off unless set. Limit 0 means DefaultLimit.
type ExportOptions struct {
	Limit   int
	Content bool
}

type sessionBucket struct {
	id     string
	recs   []record.Record
	latest int64
	maxID  int64
}

// Export returns the most recent sessions in s. It only reads. A session
// with no log and no commit is skipped. Order is latest log time, then
// the greatest record id, then session id.
func Export(s *store.Store, opt ExportOptions) ([]SessionCase, error) {
	limit := opt.Limit
	if limit == 0 {
		limit = DefaultLimit
	}
	if limit < 1 || limit > MaxLimit {
		return nil, fmt.Errorf("session limit must be from 1 to %d", MaxLimit)
	}
	recs, err := s.Load()
	if err != nil {
		return nil, err
	}
	if !opt.Content {
		recs = record.Redact(recs)
	}
	g, err := decision.Load(s)
	if err != nil {
		return nil, err
	}
	commits, err := s.LoadCommitEvents()
	if err != nil {
		return nil, err
	}
	byID := map[string]*sessionBucket{}
	var order []string
	for _, rec := range recs {
		if rec.SessionID == nil || *rec.SessionID == "" {
			continue
		}
		id := *rec.SessionID
		b := byID[id]
		if b == nil {
			b = &sessionBucket{id: id}
			byID[id] = b
			order = append(order, id)
		}
		b.recs = append(b.recs, rec)
		if rec.ID > b.maxID {
			b.maxID = rec.ID
		}
		if rec.TimeUnixNano != nil && *rec.TimeUnixNano > b.latest {
			b.latest = *rec.TimeUnixNano
		}
	}
	commitBySession := map[string][]string{}
	for _, ev := range commits {
		if ev.SessionID == "" || !shaPattern.MatchString(ev.SHA) {
			continue
		}
		commitBySession[ev.SessionID] = appendUnique(commitBySession[ev.SessionID], ev.SHA)
		if byID[ev.SessionID] == nil {
			byID[ev.SessionID] = &sessionBucket{id: ev.SessionID}
			order = append(order, ev.SessionID)
		}
	}
	var buckets []*sessionBucket
	for _, id := range order {
		b := byID[id]
		if !hasLog(b.recs) && len(commitBySession[id]) == 0 {
			continue
		}
		buckets = append(buckets, b)
	}
	sort.Slice(buckets, func(i, j int) bool {
		if buckets[i].latest != buckets[j].latest {
			return buckets[i].latest > buckets[j].latest
		}
		if buckets[i].maxID != buckets[j].maxID {
			return buckets[i].maxID > buckets[j].maxID
		}
		return buckets[i].id < buckets[j].id
	})
	if len(buckets) > limit {
		buckets = buckets[:limit]
	}
	out := make([]SessionCase, 0, len(buckets))
	for _, b := range buckets {
		out = append(out, buildCase(b, commitBySession[b.id], g, opt.Content))
	}
	return out, nil
}

func hasLog(recs []record.Record) bool {
	for _, rec := range recs {
		if rec.Signal == "logs" {
			return true
		}
	}
	return false
}

func buildCase(b *sessionBucket, commits []string, g decision.Graph, content bool) SessionCase {
	var logs []record.Record
	for _, rec := range b.recs {
		if rec.Signal == "logs" {
			logs = append(logs, rec)
		}
	}
	sort.SliceStable(logs, func(i, j int) bool {
		return nanoOf(logs[i]) < nanoOf(logs[j])
	})
	truncated := false
	if content {
		var dropped bool
		logs, dropped = keepTextTurns(logs)
		truncated = dropped
	} else if len(logs) > maxTurns {
		logs = logs[len(logs)-maxTurns:]
		truncated = true
	}
	turns := make([]Turn, 0, len(logs))
	for _, rec := range logs {
		text, source := "", ""
		if content {
			text, source = turnText(rec)
		}
		turn := Turn{Time: formatNano(nanoOf(rec)), Name: eventName(rec), Role: roleFor(rec, source)}
		if text != "" {
			body := scrubText(text)
			short, cut := trimRunes(body, maxBodyRunes)
			if cut {
				truncated = true
			}
			turn.Body = short
		}
		turns = append(turns, turn)
	}
	if commits == nil {
		commits = []string{}
	}
	c := SessionCase{
		Schema:    SchemaSession,
		SessionID: b.id,
		Content:   content,
		Latest:    formatNano(b.latest),
		Truncated: truncated,
		Turns:     turns,
		Commits:   commits,
		Recorded:  recordedFor(b.id, commits, g),
	}
	c.normalize()
	return c
}

func recordedFor(session string, commits []string, g decision.Graph) Recorded {
	commitSet := map[string]bool{}
	for _, sha := range commits {
		commitSet[sha] = true
	}
	want := map[string]bool{}
	var links []Link
	seenLink := map[string]bool{}
	for _, e := range g.Edges {
		if e.To.Kind != decision.KindDecision {
			continue
		}
		switch {
		case e.From.Kind == decision.KindSession && e.From.Ref == session:
			want[e.To.Ref] = true
		case e.Relation == decision.RelImplements && e.From.Kind == decision.KindCommit && commitSet[strings.ToLower(e.From.Ref)]:
			want[e.To.Ref] = true
			link := Link{Commit: strings.ToLower(e.From.Ref), Decision: e.To.Ref}
			key := link.Commit + " " + link.Decision
			if !seenLink[key] {
				seenLink[key] = true
				links = append(links, link)
			}
		}
	}
	var decisions []Decision
	for _, d := range g.Decisions {
		if !want[d.ID] {
			continue
		}
		decisions = append(decisions, Decision{
			ID: d.ID, Statement: scrubText(d.Statement), Status: d.Status,
		})
	}
	sort.Slice(decisions, func(i, j int) bool { return decisions[i].ID < decisions[j].ID })
	sort.Slice(links, func(i, j int) bool {
		if links[i].Commit != links[j].Commit {
			return links[i].Commit < links[j].Commit
		}
		return links[i].Decision < links[j].Decision
	})
	if decisions == nil {
		decisions = []Decision{}
	}
	if links == nil {
		links = []Link{}
	}
	return Recorded{Decisions: decisions, Links: links}
}

func eventName(rec record.Record) string {
	if s, ok := rec.Attributes["event.name"].(string); ok && tokenPattern.MatchString(s) {
		return s
	}
	if rec.Name != nil && tokenPattern.MatchString(*rec.Name) {
		if rec.Body != nil && *rec.Name == *rec.Body {
			return ""
		}
		return *rec.Name
	}
	return ""
}

func roleOf(rec record.Record) string {
	for _, key := range []string{"recall.role", "role"} {
		s, ok := rec.Attributes[key].(string)
		if ok && tokenPattern.MatchString(s) && len(s) <= 32 {
			return s
		}
	}
	return ""
}

// roleFor keeps an attribute role. Text taken from prompt or response
// is user or assistant when neither attribute is set. A log body does
// not invent a role, and neither does an export without content.
func roleFor(rec record.Record, source string) string {
	if role := roleOf(rec); role != "" {
		return role
	}
	switch source {
	case "prompt":
		return "user"
	case "response":
		return "assistant"
	default:
		return ""
	}
}

// turnText is the log body when it is non-empty, otherwise the string
// attribute prompt, then response. The source is empty when there is
// no text. A non-string attribute is not text.
func turnText(rec record.Record) (string, string) {
	if rec.Body != nil && *rec.Body != "" {
		return *rec.Body, "body"
	}
	if s, ok := stringAttr(rec, "prompt"); ok {
		return s, "prompt"
	}
	if s, ok := stringAttr(rec, "response"); ok {
		return s, "response"
	}
	return "", ""
}

func stringAttr(rec record.Record, key string) (string, bool) {
	s, ok := rec.Attributes[key].(string)
	if !ok || s == "" {
		return "", false
	}
	return s, true
}

// keepTextTurns keeps every log that carries text, in log order. Logs
// with no text fill the remaining slots up to maxTurns, newest first.
// When the text logs are already maxTurns or more, only those are kept.
// dropped is true when any log was left out.
func keepTextTurns(logs []record.Record) ([]record.Record, bool) {
	text := make([]bool, len(logs))
	nText := 0
	for i, rec := range logs {
		if _, source := turnText(rec); source != "" {
			text[i] = true
			nText++
		}
	}
	keepNon := maxTurns - nText
	if keepNon < 0 {
		keepNon = 0
	}
	keptNon := 0
	keep := make([]bool, len(logs))
	for i := len(logs) - 1; i >= 0; i-- {
		if text[i] {
			keep[i] = true
			continue
		}
		if keptNon < keepNon {
			keep[i] = true
			keptNon++
		}
	}
	out := make([]record.Record, 0, nText+keptNon)
	for i, rec := range logs {
		if keep[i] {
			out = append(out, rec)
		}
	}
	return out, len(out) < len(logs)
}

func nanoOf(rec record.Record) int64 {
	if rec.TimeUnixNano != nil {
		return *rec.TimeUnixNano
	}
	return 0
}

func formatNano(n int64) string {
	if n <= 0 {
		return ""
	}
	return time.Unix(0, n).UTC().Format(time.RFC3339Nano)
}

func appendUnique(in []string, s string) []string {
	for _, v := range in {
		if v == s {
			return in
		}
	}
	return append(in, s)
}

// Manifest lists the session files in a directory written by WriteDir.
// Note is set when bodies were copied, so a JSON-only run still says
// not to commit the directory.
type Manifest struct {
	Schema   string            `json:"schema"`
	Content  bool              `json:"content"`
	Note     string            `json:"note,omitempty"`
	Sessions []ManifestSession `json:"sessions"`
}

// ManifestSession is one file in the export directory.
type ManifestSession struct {
	File      string `json:"file"`
	SessionID string `json:"session_id"`
}

// WriteDir creates dir and writes the manifest and one JSON file per
// session. dir must be empty. Files are mode 0600. The directory is not
// a place to commit: a content export holds session text.
func WriteDir(dir string, cases []SessionCase) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%s is not empty", dir)
	}
	manifest := Manifest{Schema: SchemaSessions, Sessions: []ManifestSession{}}
	for i, c := range cases {
		c.normalize()
		if c.Content {
			manifest.Content = true
			manifest.Note = "log bodies are included; do not commit this directory"
		}
		name := fmt.Sprintf("session-%03d.json", i+1)
		body, err := json.MarshalIndent(c, "", "  ")
		if err != nil {
			return err
		}
		if err := writePrivate(filepath.Join(dir, name), append(body, '\n'), ""); err != nil {
			return err
		}
		manifest.Sessions = append(manifest.Sessions, ManifestSession{File: name, SessionID: c.SessionID})
	}
	body, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(filepath.Join(dir, "manifest.json"), append(body, '\n'), "")
}

// ReadDir loads an export directory. The manifest order is the order
// returned. A file that does not match its manifest session id is an error.
func ReadDir(dir string) ([]SessionCase, error) {
	body, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(body)))
	dec.DisallowUnknownFields()
	var manifest Manifest
	if err := dec.Decode(&manifest); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if manifest.Schema != SchemaSessions {
		return nil, fmt.Errorf("manifest schema %q", manifest.Schema)
	}
	var out []SessionCase
	for _, item := range manifest.Sessions {
		if item.File == "" || item.File != filepath.Base(item.File) || filepath.Ext(item.File) != ".json" {
			return nil, fmt.Errorf("manifest file %q", item.File)
		}
		raw, err := os.ReadFile(filepath.Join(dir, item.File))
		if err != nil {
			return nil, err
		}
		c, err := parseCase(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", item.File, err)
		}
		if c.SessionID != item.SessionID {
			return nil, fmt.Errorf("%s session id %q", item.File, c.SessionID)
		}
		out = append(out, c)
	}
	if out == nil {
		out = []SessionCase{}
	}
	return out, nil
}

func parseCase(body []byte) (SessionCase, error) {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(body)))
	dec.DisallowUnknownFields()
	var c SessionCase
	if err := dec.Decode(&c); err != nil {
		return SessionCase{}, err
	}
	if c.Schema != SchemaSession {
		return SessionCase{}, fmt.Errorf("schema %q", c.Schema)
	}
	if c.SessionID == "" || strings.ContainsAny(c.SessionID, "\r\n") {
		return SessionCase{}, fmt.Errorf("session id is empty")
	}
	c.normalize()
	return c, nil
}

// writePrivate writes body at path with mode 0600. exclusive creates the
// file and fails when it exists. replace writes a temp file in the same
// directory and renames it onto path, so a reader sees the old file or
// the new file.
func writePrivate(path string, body []byte, mode string) error {
	if mode == "replace" {
		dir := filepath.Dir(path)
		f, err := os.CreateTemp(dir, ".review-*.tmp")
		if err != nil {
			return err
		}
		tmp := f.Name()
		if _, err := f.Write(body); err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
			return err
		}
		if err := f.Chmod(0o600); err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
			return err
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		return nil
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(body); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
