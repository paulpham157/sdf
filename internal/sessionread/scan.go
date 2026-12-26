// Package sessionread reads local agent transcripts for tool paths a
// session wrote, Claude Code thinking blocks, and Grok session.sqlite
// files for reasoning blocks. It stores none of the transcript. Prompt
// text, tool stdout, diffs, and command strings stay in the file.
package sessionread

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Write is one tool write, edit, create, or delete whose input already
// carried a path as a structured string. Written is nil when the record
// has no timestamp. Branch is empty when the record names none.
type Write struct {
	Agent     string
	SessionID string
	Repo      string
	Branch    string
	Path      string
	Written   *time.Time
}

// Warning is one overlapping write of the same path in the same repo.
type Warning struct {
	Repo       string   `json:"repo"`
	Path       string   `json:"path"`
	SessionIDs []string `json:"session_ids"`
}

const (
	agentClaude = "claude-code"
	agentGrok   = "grok"
	// maxTranscriptLine matches the previous scanner cap. A longer complete
	// line is skipped so later complete lines stay readable.
	maxTranscriptLine = 8 * 1024 * 1024
)

// errStop ends a walk when serve is shutting down. The writes already
// read are kept.
var errStop = errors.New("sessionread: stop")

// pathFields are structured input keys that already name a file.
var pathFields = []string{"file_path", "path", "filePath", "target_file", "notebook_path"}

// writeTools change a file. A read-only tool that only names a path does not.
// strreplace is Grok Build's edit tool. search_replace is the same action.
var writeTools = map[string]bool{
	"write":          true,
	"edit":           true,
	"search_replace": true,
	"strreplace":     true,
	"delete":         true,
	"notebookedit":   true,
	"create":         true,
}

var branchFields = []string{"branch", "gitBranch", "git_branch"}

var (
	reSK   = regexp.MustCompile(`sk-[A-Za-z0-9_-]{8,}`)
	reGH   = regexp.MustCompile(`ghp_[A-Za-z0-9]+`)
	rePat  = regexp.MustCompile(`github_pat_[A-Za-z0-9_]+`)
	reAKIA = regexp.MustCompile(`AKIA[0-9A-Z]{16}`)
)

// Overlaps reports whether a and b are at most window apart.
func Overlaps(a, b time.Time, window time.Duration) bool {
	d := a.Sub(b)
	if d < 0 {
		d = -d
	}
	return d <= window
}

// fileCursor is how far Poll has read one transcript, the Grok user
// clock in effect at that byte, and the next Claude thinking-block
// order. The clock has to cross polls: a later StrReplace line has no
// timestamp of its own. Order has to cross polls so a live thinking
// block keeps its place after a bookmark.
type fileCursor struct {
	offset int64
	grok   *time.Time
	order  int
	size   int64
	mtime  int64
}

// Tail is the cursor for a running serve. Poll reads only the bytes added
// since the previous call. A file that did not grow is not opened.
// Poll also collects Claude Code thinking blocks from those new bytes.
// PollReasoning reads Grok session.sqlite rows past the last rowid and
// stages the next sqlite cursor until CommitReasoning. SQLite is not
// opened when session.sqlite and its -wal sibling still match the
// committed size, mtime, and header change counter.
type Tail struct {
	files         map[string]fileCursor
	sqlite        map[string]sqliteCursor
	sqlitePending map[string]sqliteCursor
	sqliteHold    map[string]struct{}
	jsonlHold     map[string]struct{}
	skipped       map[string]struct{}
	pendingClaude []Reasoning
}

// Scan reads Claude Code and Grok Build agent-host transcripts under home.
// A missing root is an empty result. Scan reads each file from the start,
// including a last line that has no newline.
func Scan(home string) ([]Write, error) {
	return collect(home, nil, nil)
}

// Poll reads transcripts under home that grew since the last Poll. A closed
// stop returns the writes already finished and leaves the rest of the file
// unread. A missing root is an empty result. A line counts only once it
// ends with a newline.
func (t *Tail) Poll(home string, stop <-chan struct{}) ([]Write, error) {
	if t.files == nil {
		t.files = make(map[string]fileCursor)
	}
	return collect(home, t, stop)
}

// readCtx is one pass over the transcript roots. Cursor moves land in
// staged and are copied onto the Tail only when the pass returns the
// writes. A failed pass leaves the previous cursor in place, so the next
// poll reads those bytes again.
type readCtx struct {
	tail    *Tail
	staged  map[string]fileCursor
	dropped map[string]struct{}
	stop    <-chan struct{}
	cache   map[string][]string
	think   []Reasoning
}

func collect(home string, tail *Tail, stop <-chan struct{}) ([]Write, error) {
	ctx := &readCtx{tail: tail, stop: stop, cache: map[string][]string{}}
	if tail != nil {
		ctx.staged = map[string]fileCursor{}
		ctx.dropped = map[string]struct{}{}
	}
	claude, err := scanClaude(home, ctx)
	claudeErr := err
	if ctx.tail == nil && claudeErr != nil {
		return nil, claudeErr
	}
	if stopped(stop) {
		ctx.commit()
		if tail != nil && len(ctx.think) > 0 {
			tail.pendingClaude = append(tail.pendingClaude, ctx.think...)
		}
		return claude, nil
	}
	grok, err := scanGrok(home, ctx)
	if ctx.tail == nil && err != nil {
		return nil, err
	}
	ctx.commit()
	if tail != nil && len(ctx.think) > 0 {
		tail.pendingClaude = append(tail.pendingClaude, ctx.think...)
	}
	writes := append(claude, grok...)
	if claudeErr != nil {
		return writes, claudeErr
	}
	return writes, err
}

func (c *readCtx) commit() {
	if c == nil || c.tail == nil {
		return
	}
	for path := range c.dropped {
		delete(c.tail.files, path)
	}
	for path, cur := range c.staged {
		c.tail.files[path] = cur
	}
}

// DecodeClaudeProject turns a Claude project directory name back into a
// path. The directory replaces each / with -, and an absolute path keeps
// the leading slash as a leading -. A directory that exists is kept whole,
// so a name that contains a hyphen stays intact. When no directory matches
// the next piece, the remaining hyphens are slashes.
func DecodeClaudeProject(dir string) string {
	return decodeProject(dir, "/", true, nil)
}

// DecodeGrokProject turns a Grok project slug back into a path. The slug
// drops the leading slash, then replaces each / with -. A directory that
// exists is kept whole, so a name that contains a hyphen stays intact.
// When no directory matches the next piece, the remaining hyphens are slashes.
func DecodeGrokProject(slug string) string {
	return decodeProject(slug, "/", false, nil)
}

// decodeProject walks encoded from root. claude is true when a leading -
// stands for the leading slash. cache remembers directory names for this
// walk so each parent is listed once.
func decodeProject(encoded, root string, claude bool, cache map[string][]string) string {
	if encoded == "" {
		return ""
	}
	if cache == nil {
		cache = map[string][]string{}
	}
	if claude {
		if !strings.HasPrefix(encoded, "-") {
			return strings.ReplaceAll(encoded, "-", "/")
		}
		rest := encoded[1:]
		if rest == "" {
			if root == "" {
				return "/"
			}
			return root
		}
		return walkEncoded(root, rest, cache)
	}
	if root == "" {
		root = "/"
	}
	return walkEncoded(root, encoded, cache)
}

func walkEncoded(dir, rest string, cache map[string][]string) string {
	if dir == "" {
		dir = "/"
	}
	for rest != "" {
		name, ok := longestChild(dir, rest, cache)
		if !ok {
			return joinEncoded(dir, rest)
		}
		dir = filepath.Join(dir, name)
		rest = rest[len(name):]
		if rest == "" {
			return dir
		}
		if rest[0] != '-' {
			return joinEncoded(dir, rest)
		}
		rest = rest[1:]
	}
	return dir
}

// longestChild is the longest directory under dir whose name is rest or a
// hyphen-bounded prefix of rest. os.Stat follows a symlink, so a linked
// directory still counts. DirEntry.IsDir does not.
func longestChild(dir, rest string, cache map[string][]string) (string, bool) {
	names, ok := cache[dir]
	if !ok {
		entries, err := os.ReadDir(dir)
		if err != nil {
			cache[dir] = nil
			return "", false
		}
		for _, e := range entries {
			st, err := os.Stat(filepath.Join(dir, e.Name()))
			if err != nil || !st.IsDir() {
				continue
			}
			names = append(names, e.Name())
		}
		cache[dir] = names
	}
	best := ""
	for _, name := range names {
		if name == "" {
			continue
		}
		if rest == name || strings.HasPrefix(rest, name+"-") {
			if len(name) > len(best) {
				best = name
			}
		}
	}
	return best, best != ""
}

func joinEncoded(dir, rest string) string {
	return filepath.Join(dir, filepath.FromSlash(strings.ReplaceAll(rest, "-", "/")))
}

func scanClaude(home string, ctx *readCtx) ([]Write, error) {
	root := filepath.Join(home, ".claude", "projects")
	return walkJSONL(root, func(path string) (string, string) {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return "", ""
		}
		dir := strings.Split(rel, string(filepath.Separator))[0]
		return agentClaude, decodeProject(dir, "/", true, ctx.cache)
	}, claudeSession, ctx)
}

func scanGrok(home string, ctx *readCtx) ([]Write, error) {
	root := filepath.Join(home, ".grok", "agent-host", "projects")
	return walkJSONL(root, func(path string) (string, string) {
		if !underAgentTranscripts(path) {
			return "", ""
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return "", ""
		}
		slug := strings.Split(rel, string(filepath.Separator))[0]
		return agentGrok, decodeProject(slug, "/", false, ctx.cache)
	}, grokSession, ctx)
}

func underAgentTranscripts(path string) bool {
	parts := strings.Split(filepath.ToSlash(path), "/")
	for _, p := range parts {
		if p == "agent-transcripts" {
			return true
		}
	}
	return false
}

func claudeSession(path string, rec map[string]any) string {
	if id, ok := rec["sessionId"].(string); ok && id != "" {
		return id
	}
	base := filepath.Base(path)
	return strings.TrimSuffix(base, ".jsonl")
}

func grokSession(path string, _ map[string]any) string {
	dir := filepath.Base(filepath.Dir(path))
	if dir == "agent-transcripts" || dir == "." || dir == string(filepath.Separator) {
		return strings.TrimSuffix(filepath.Base(path), ".jsonl")
	}
	return dir
}

type sessionOf func(path string, rec map[string]any) string
type locate func(path string) (agent, repo string)

func walkJSONL(root string, where locate, session sessionOf, ctx *readCtx) ([]Write, error) {
	info, err := os.Stat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if !info.IsDir() {
		return nil, nil
	}
	var out []Write
	var firstErr error
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if stopped(ctx.stop) {
			return errStop
		}
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		agent, repo := where(path)
		if agent == "" {
			return nil
		}
		writes, err := readOne(path, agent, repo, session, ctx)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			if errors.Is(err, errStop) {
				return err
			}
			// A live poll keeps reading the other transcripts. The failed
			// file keeps its cursor, so the next poll retries it. Scan still
			// fails, because a one-shot read has no later poll.
			if ctx.tail != nil {
				if firstErr == nil {
					firstErr = err
				}
				return nil
			}
			return err
		}
		out = append(out, writes...)
		return nil
	})
	if errors.Is(err, errStop) {
		return out, nil
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if firstErr != nil {
		return out, firstErr
	}
	return out, nil
}

func readOne(path, agent, repo string, session sessionOf, ctx *readCtx) ([]Write, error) {
	if ctx.tail == nil {
		writes, _, _, _, err := readTranscript(path, agent, repo, session, 0, nil, 0, true, nil, nil)
		return writes, err
	}
	if ctx.tail.jsonlHold != nil {
		if _, held := ctx.tail.jsonlHold[path]; held {
			booked, bookErr := bookmarkClaudeJSONL(path, ctx.stop)
			if bookErr != nil {
				if os.IsNotExist(bookErr) {
					delete(ctx.tail.jsonlHold, path)
					delete(ctx.staged, path)
					ctx.dropped[path] = struct{}{}
				}
				// Still unreadable. Leave it held so a later poll retries
				// the bookmark and does not read the file from the start.
				return nil, nil
			}
			delete(ctx.tail.jsonlHold, path)
			if ctx.tail.files == nil {
				ctx.tail.files = map[string]fileCursor{}
			}
			ctx.tail.files[path] = booked
			ctx.staged[path] = booked
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			delete(ctx.staged, path)
			ctx.dropped[path] = struct{}{}
			return nil, nil
		}
		return nil, err
	}
	cur := ctx.tail.files[path]
	if info.Size() < cur.offset {
		// The file was replaced or truncated. A later growth past the old
		// offset must not seek into the new bytes.
		cur = fileCursor{}
		ctx.staged[path] = cur
	}
	if info.Size() == cur.offset {
		return nil, nil
	}
	grok := cur.grok
	if agent == agentGrok && grok == nil && cur.offset > 0 {
		recovered, recErr := grokClockBefore(path, cur.offset, ctx.stop)
		if recErr != nil {
			return nil, recErr
		}
		grok = recovered
	}
	if agent == agentClaude && cur.offset > 0 && cur.order == 0 {
		recovered, recErr := claudeOrderBefore(path, cur.offset, ctx.stop)
		if recErr != nil {
			return nil, recErr
		}
		cur.order = recovered
	}
	order := cur.order
	var think *[]Reasoning
	thinkAt := len(ctx.think)
	if agent == agentClaude {
		think = &ctx.think
	}
	writes, end, grok, order, err := readTranscript(path, agent, repo, session, cur.offset, grok, order, false, ctx.stop, think)
	if err != nil {
		// Drop thinking read from a file whose cursor did not move. The next
		// poll reads those bytes again.
		ctx.think = ctx.think[:thinkAt]
		return nil, err
	}
	delete(ctx.dropped, path)
	ctx.staged[path] = fileCursor{offset: end, grok: grok, order: order, size: info.Size(), mtime: info.ModTime().UnixNano()}
	return writes, nil
}

// grokClockBefore recovers the Grok user clock from bytes a bookmarked or
// restored cursor has already passed. Those bytes are not stored again.
func grokClockBefore(path string, offset int64, stop <-chan struct{}) (*time.Time, error) {
	if offset <= 0 {
		return nil, nil
	}
	if stopped(stop) {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64*1024)
	var pending []byte
	var grokTime *time.Time
	consumed := int64(0)
	for consumed < offset {
		if stopped(stop) {
			return grokTime, nil
		}
		chunk, err := br.ReadSlice('\n')
		if len(chunk) > 0 {
			pending = append(pending, chunk...)
		}
		if len(pending) > maxTranscriptLine {
			already := int64(len(pending))
			complete := pending[len(pending)-1] == '\n'
			pending = nil
			var skipped int64
			if !complete {
				var skipErr error
				skipped, complete, skipErr = discardUntilNewline(br, stop)
				if skipErr != nil {
					if skipErr == errStop {
						return grokTime, nil
					}
					return grokTime, skipErr
				}
			}
			if !complete {
				return grokTime, nil
			}
			next := consumed + already + skipped
			if next > offset {
				return grokTime, nil
			}
			consumed = next
			continue
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			return grokTime, nil
		}
		if err != nil {
			return grokTime, err
		}
		line := pending
		pending = nil
		next := consumed + int64(len(line))
		if next > offset {
			return grokTime, nil
		}
		consumed = next
		text := strings.TrimSpace(string(line))
		if text == "" {
			continue
		}
		var rec map[string]any
		if json.Unmarshal([]byte(text), &rec) != nil {
			continue
		}
		if when, ok := grokUserTime(rec); ok {
			grokTime = when
		}
	}
	return grokTime, nil
}

// readTranscript reads one jsonl file from start. keepPartial includes a
// last line that has no newline, which Scan needs. Poll leaves that line
// unread so a torn line is not skipped once the rest of it arrives. The
// returned offset is the first unread byte. grok is the user clock after
// the last line that was consumed.
func readTranscript(path, agent, repo string, session sessionOf, start int64, grokTime *time.Time, order int, keepPartial bool, stop <-chan struct{}, think *[]Reasoning) ([]Write, int64, *time.Time, int, error) {
	if stopped(stop) {
		return nil, start, grokTime, order, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, start, grokTime, order, err
	}
	defer f.Close()
	if start > 0 {
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return nil, start, grokTime, order, err
		}
	}
	br := bufio.NewReaderSize(f, 64*1024)
	offset := start
	var pending []byte
	var out []Write
	for {
		if stopped(stop) {
			return out, offset, grokTime, order, nil
		}
		chunk, err := br.ReadSlice('\n')
		if len(chunk) > 0 {
			// ReadSlice reuses its buffer on the next read.
			pending = append(pending, chunk...)
		}
		if len(pending) > maxTranscriptLine {
			already := int64(len(pending))
			complete := pending[len(pending)-1] == '\n'
			pending = nil
			var skipped int64
			if !complete {
				var skipErr error
				skipped, complete, skipErr = discardUntilNewline(br, stop)
				if skipErr != nil {
					if skipErr == errStop {
						return out, offset, grokTime, order, nil
					}
					return nil, start, grokTime, order, skipErr
				}
			}
			if !complete {
				if keepPartial {
					offset += already + skipped
				}
				return out, offset, grokTime, order, nil
			}
			offset += already + skipped
			continue
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			if keepPartial && len(pending) > 0 {
				out, grokTime, order = appendLine(out, pending, path, agent, repo, session, grokTime, offset, order, think)
				offset += int64(len(pending))
			}
			return out, offset, grokTime, order, nil
		}
		if err != nil {
			return nil, start, grokTime, order, err
		}
		line := pending
		pending = nil
		lineOff := offset
		offset += int64(len(line))
		out, grokTime, order = appendLine(out, line, path, agent, repo, session, grokTime, lineOff, order, think)
	}
}

func appendLine(out []Write, line []byte, path, agent, repo string, session sessionOf, grokTime *time.Time, lineOff int64, order int, think *[]Reasoning) ([]Write, *time.Time, int) {
	text := strings.TrimSpace(string(line))
	if text == "" {
		return out, grokTime, order
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(text), &rec); err != nil {
		return out, grokTime, order
	}
	out = append(out, writesFrom(path, agent, repo, rec, session, grokTime)...)
	if think != nil && agent == agentClaude {
		*think = append(*think, thinkingFrom(path, rec, session, lineOff, &order)...)
	}
	if agent == agentGrok {
		if when, ok := grokUserTime(rec); ok {
			grokTime = when
		}
	}
	return out, grokTime, order
}

func stopped(stop <-chan struct{}) bool {
	if stop == nil {
		return false
	}
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

// discardUntilNewline drops the rest of a line that already exceeded
// maxTranscriptLine. complete is true when a newline ended that line.
// n is the number of extra bytes discarded, including that newline.
func discardUntilNewline(br *bufio.Reader, stop <-chan struct{}) (int64, bool, error) {
	var n int64
	for {
		if stopped(stop) {
			return n, false, errStop
		}
		chunk, err := br.ReadSlice('\n')
		n += int64(len(chunk))
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			return n, false, nil
		}
		if err != nil {
			return n, false, err
		}
		return n, true, nil
	}
}

func writesFrom(path, agent, repo string, rec map[string]any, session sessionOf, grokTime *time.Time) []Write {
	if !assistantRecord(agent, rec) {
		return nil
	}
	msg, _ := rec["message"].(map[string]any)
	if msg == nil {
		return nil
	}
	content, _ := msg["content"].([]any)
	if len(content) == 0 {
		return nil
	}
	sid := session(path, rec)
	branch := recordBranch(rec)
	when := recordTime(rec)
	if agent == agentGrok && when == nil {
		when = grokTime
	}
	var out []Write
	for _, item := range content {
		block, ok := item.(map[string]any)
		if !ok || block["type"] != "tool_use" {
			continue
		}
		name, _ := block["name"].(string)
		if !writeTools[strings.ToLower(name)] {
			continue
		}
		input, _ := block["input"].(map[string]any)
		filePath := inputPath(input)
		if filePath == "" {
			continue
		}
		w := Write{
			Agent:     agent,
			SessionID: sid,
			Repo:      repo,
			Branch:    branch,
			Path:      filePath,
			Written:   when,
		}
		if secretValue(w.Agent) || secretValue(w.SessionID) || secretValue(w.Repo) || secretValue(w.Branch) || secretValue(w.Path) {
			continue
		}
		out = append(out, w)
	}
	return out
}

func assistantRecord(agent string, rec map[string]any) bool {
	if agent == agentClaude {
		return rec["type"] == "assistant"
	}
	if rec["role"] == "assistant" {
		return true
	}
	msg, _ := rec["message"].(map[string]any)
	return msg != nil && msg["role"] == "assistant"
}

func inputPath(input map[string]any) string {
	if input == nil {
		return ""
	}
	for _, key := range pathFields {
		if v, ok := input[key].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func recordBranch(rec map[string]any) string {
	for _, key := range branchFields {
		if v, ok := rec[key].(string); ok {
			return v
		}
	}
	return ""
}

func recordTime(rec map[string]any) *time.Time {
	raw, ok := rec["timestamp"].(string)
	if !ok || raw == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			return nil
		}
	}
	return &t
}

// grokUserTime reads a Grok user line's <timestamp> tag. ok is false when
// the line is not a user line or the tag is absent. A tag that does not
// parse returns ok with a nil time, so a later write does not keep an
// older stamp. The user text is not returned.
func grokUserTime(rec map[string]any) (*time.Time, bool) {
	if !grokUserRecord(rec) {
		return nil, false
	}
	raw, found := timestampTag(messageText(rec))
	if !found {
		return nil, false
	}
	when, ok := parseGrokClock(raw)
	if !ok {
		return nil, true
	}
	return &when, true
}

func grokUserRecord(rec map[string]any) bool {
	if rec["role"] == "user" {
		return true
	}
	msg, _ := rec["message"].(map[string]any)
	return msg != nil && msg["role"] == "user"
}

func messageText(rec map[string]any) string {
	msg, _ := rec["message"].(map[string]any)
	if msg == nil {
		return ""
	}
	switch content := msg["content"].(type) {
	case string:
		return content
	case []any:
		var b strings.Builder
		for _, item := range content {
			block, ok := item.(map[string]any)
			if !ok || block["type"] != "text" {
				continue
			}
			text, _ := block["text"].(string)
			b.WriteString(text)
			b.WriteByte('\n')
		}
		return b.String()
	default:
		return ""
	}
}

func timestampTag(s string) (string, bool) {
	const open, close = "<timestamp>", "</timestamp>"
	i := strings.Index(s, open)
	if i < 0 {
		return "", false
	}
	rest := s[i+len(open):]
	j := strings.Index(rest, close)
	if j < 0 {
		return "", true
	}
	return strings.TrimSpace(rest[:j]), true
}

// parseGrokClock parses a Grok user clock such as
// "Saturday, Dec 12, 2026, 10:00 PM (UTC+7)". The zone is UTC, UTC+H,
// UTC-H, or UTC±HH:MM. The clock is that zone's wall time.
func parseGrokClock(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	open := strings.LastIndex(raw, "(UTC")
	if open < 0 || !strings.HasSuffix(raw, ")") {
		return time.Time{}, false
	}
	clock := strings.TrimSpace(raw[:open])
	zone := strings.TrimSuffix(raw[open+1:], ")")
	wall, err := time.Parse("Monday, Jan 2, 2006, 3:04 PM", clock)
	if err != nil {
		return time.Time{}, false
	}
	loc, ok := parseUTCZone(zone)
	if !ok {
		return time.Time{}, false
	}
	local := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), 0, 0, loc)
	return local.UTC(), true
}

func parseUTCZone(zone string) (*time.Location, bool) {
	if zone == "UTC" {
		return time.UTC, true
	}
	if len(zone) < 5 || !strings.HasPrefix(zone, "UTC") {
		return nil, false
	}
	sign := 1
	switch zone[3] {
	case '+':
	case '-':
		sign = -1
	default:
		return nil, false
	}
	rest := zone[4:]
	hours, mins := 0, 0
	if colon := strings.IndexByte(rest, ':'); colon >= 0 {
		if len(rest[:colon]) == 0 || len(rest[:colon]) > 2 || len(rest[colon+1:]) != 2 {
			return nil, false
		}
		h, errH := strconv.Atoi(rest[:colon])
		m, errM := strconv.Atoi(rest[colon+1:])
		if errH != nil || errM != nil || h > 14 || m > 59 {
			return nil, false
		}
		hours, mins = h, m
	} else {
		if len(rest) == 0 || len(rest) > 2 {
			return nil, false
		}
		h, err := strconv.Atoi(rest)
		if err != nil || h > 14 {
			return nil, false
		}
		hours = h
	}
	return time.FixedZone(zone, sign*(hours*3600+mins*60)), true
}

// secretValue reports whether v matches a token or key shape. The value
// itself is not logged.
func secretValue(v string) bool {
	if v == "" {
		return false
	}
	return reSK.MatchString(v) || reGH.MatchString(v) || rePat.MatchString(v) || reAKIA.MatchString(v)
}
