// Package sessionread reads local agent transcripts for tool paths a
// session wrote. It stores none of the transcript. Prompt text, tool
// stdout, diffs, and command strings stay in the file.
package sessionread

import (
	"bufio"
	"encoding/json"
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
)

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

// Scan reads Claude Code and Grok Build agent-host transcripts under home.
// A missing root is an empty result.
func Scan(home string) ([]Write, error) {
	var out []Write
	claude, err := scanClaude(home)
	if err != nil {
		return nil, err
	}
	out = append(out, claude...)
	grok, err := scanGrok(home)
	if err != nil {
		return nil, err
	}
	out = append(out, grok...)
	return out, nil
}

// DecodeClaudeProject turns a Claude project directory name back into a
// path. The directory replaces each / with -, and an absolute path keeps
// the leading slash as a leading -.
func DecodeClaudeProject(dir string) string {
	if dir == "" {
		return ""
	}
	return strings.ReplaceAll(dir, "-", "/")
}

// DecodeGrokProject turns a Grok project slug back into a path. The slug
// drops the leading slash, then replaces each / with -.
func DecodeGrokProject(slug string) string {
	if slug == "" {
		return ""
	}
	return "/" + strings.ReplaceAll(slug, "-", "/")
}

func scanClaude(home string) ([]Write, error) {
	root := filepath.Join(home, ".claude", "projects")
	return walkJSONL(root, func(path string) (string, string) {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return "", ""
		}
		dir := strings.Split(rel, string(filepath.Separator))[0]
		return agentClaude, DecodeClaudeProject(dir)
	}, claudeSession)
}

func scanGrok(home string) ([]Write, error) {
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
		return agentGrok, DecodeGrokProject(slug)
	}, grokSession)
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

func walkJSONL(root string, where locate, session sessionOf) ([]Write, error) {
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
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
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
		writes, err := readFile(path, agent, repo, session)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		out = append(out, writes...)
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return out, nil
}

func readFile(path, agent, repo string, session sessionOf) ([]Write, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Write
	var grokTime *time.Time
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		out = append(out, writesFrom(path, agent, repo, rec, session, grokTime)...)
		if agent == agentGrok {
			if when, ok := grokUserTime(rec); ok {
				grokTime = when
			}
		}
	}
	if err := sc.Err(); err != nil && err != io.EOF {
		return nil, err
	}
	return out, nil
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
