package sessionread

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestScanSyntheticClaudeAndGrokWrites(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".claude", "projects", "-tmp-proj", "sess.jsonl"), claudeLines(
		assistant("session-claude-a", "2026-12-12T14:59:00Z", "Write", map[string]any{"file_path": "receiver.go", "content": "secret prompt text must not be stored"}),
		assistant("session-claude-a", "2026-12-12T14:59:01Z", "Read", map[string]any{"file_path": "only-read.go"}),
		userLine("please edit the login function and do not store this prompt"),
		assistant("session-claude-a", "2026-12-12T14:59:02Z", "Bash", map[string]any{"command": "echo /tmp/parsed-from-command.go"}),
	))
	writeFile(t, filepath.Join(home, ".grok", "agent-host", "projects", "tmp-proj", "agent-transcripts", "session-grok-a", "session-grok-a.jsonl"), grokLines(
		grokAssistant("2026-12-12T15:00:00Z", "search_replace", map[string]any{"path": "receiver.go", "old_string": "stdout-like diff text", "new_string": "more text"}),
		grokAssistant("2026-12-12T15:00:01Z", "read_file", map[string]any{"file_path": "notes.go"}),
		grokAssistant("2026-12-12T15:00:02Z", "Shell", map[string]any{"command": "cat receiver.go", "description": "show the file"}),
	))
	// These roots exist and must be ignored.
	writeFile(t, filepath.Join(home, ".grok", "sessions", "proj", "prompt_history.jsonl"), `{"prompt":"do not read"}`+"\n")
	writeFile(t, filepath.Join(home, ".grok", "agent-host", "sessions", "session-grok-a", "meta.json"), `{"cwd":"/tmp/proj"}`+"\n")
	writeFile(t, filepath.Join(home, ".grok", "agent-host", "projects", "tmp-proj", "chat_history.jsonl"), `{"role":"user"}`+"\n")

	got, err := Scan(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("writes %d, want 2 (one Claude Write, one Grok search_replace): %+v", len(got), got)
	}
	byAgent := map[string]Write{}
	for _, w := range got {
		byAgent[w.Agent] = w
		if w.Repo != "/tmp/proj" || w.Path != "receiver.go" {
			t.Fatalf("%+v", w)
		}
		if containsText(w, "secret prompt", "stdout-like", "do not store", "parsed-from-command", "only-read", "notes.go") {
			t.Fatalf("stored text that is not a write path: %+v", w)
		}
	}
	claude := byAgent["claude-code"]
	if claude.SessionID != "session-claude-a" || claude.Branch != "" || claude.Written == nil {
		t.Fatalf("claude %+v", claude)
	}
	grok := byAgent["grok"]
	if grok.SessionID != "session-grok-a" || grok.Written == nil {
		t.Fatalf("grok %+v", grok)
	}
}

func TestScanDropsTokenShapedValues(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".claude", "projects", "-tmp-proj", "sess.jsonl"), claudeLines(
		assistant("session-claude-a", "2026-12-12T14:59:00Z", "Write", map[string]any{"file_path": "receiver.go"}),
		assistant("sk-syntheticTokenBody99", "2026-12-12T14:59:00Z", "Write", map[string]any{"file_path": "dropped-session.go"}),
		assistant("session-claude-b", "2026-12-12T14:59:00Z", "Write", map[string]any{"file_path": "ghp_syntheticTokenValue"}),
		assistant("session-claude-c", "2026-12-12T14:59:00Z", "Edit", map[string]any{"file_path": "keep.go", "branch": "github_pat_syntheticToken"}),
		assistant("session-claude-d", "2026-12-12T14:59:00Z", "Delete", map[string]any{"path": "AKIAIOSFODNN7EXAMPLE"}),
		assistant("session-claude-e", "2026-12-12T14:59:00Z", "Write", map[string]any{"file_path": "/tmp/proj/internal/cli/serve.go"}),
		mustJSON(map[string]any{
			"type":      "assistant",
			"sessionId": "session-claude-f",
			"timestamp": "2026-12-12T14:59:00Z",
			"gitBranch": "github_pat_syntheticToken",
			"message": map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "tool_use", "name": "Write", "input": map[string]any{"file_path": "dropped-branch.go"}},
				},
			},
		}),
	))
	got, err := Scan(home)
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]bool{}
	for _, w := range got {
		paths[w.Path] = true
		for _, v := range []string{w.Agent, w.SessionID, w.Repo, w.Branch, w.Path} {
			if looksSecret(v) {
				t.Fatalf("stored a token-shaped value in %+v", w)
			}
		}
	}
	if !paths["receiver.go"] || !paths["/tmp/proj/internal/cli/serve.go"] || !paths["keep.go"] {
		t.Fatalf("kept paths %+v", paths)
	}
	if paths["dropped-session.go"] || paths["ghp_syntheticTokenValue"] || paths["AKIAIOSFODNN7EXAMPLE"] || paths["dropped-branch.go"] {
		t.Fatalf("dropped paths were stored: %+v", paths)
	}
	for _, w := range got {
		if w.Path == "keep.go" && w.Branch != "" {
			t.Fatalf("branch should have been dropped with the row, got %+v", w)
		}
	}
}

func TestScanMissingRootIsEmpty(t *testing.T) {
	home := t.TempDir()
	got, err := Scan(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestScanSessionIDFallsBackToBasename(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".claude", "projects", "-tmp-proj", "session-claude-file.jsonl"),
		`{"type":"assistant","timestamp":"2026-12-12T14:59:00Z","message":{"role":"assistant","content":[{"type":"tool_use","name":"Write","input":{"file_path":"receiver.go"}}]}}`+"\n")
	got, err := Scan(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].SessionID != "session-claude-file" {
		t.Fatalf("%+v", got)
	}
}

func TestScanBranchFromRecordField(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".claude", "projects", "-tmp-proj", "sess.jsonl"),
		`{"type":"assistant","sessionId":"session-claude-a","timestamp":"2026-12-12T14:59:00Z","gitBranch":"feature","message":{"role":"assistant","content":[{"type":"tool_use","name":"Edit","input":{"file_path":"receiver.go"}}]}}`+"\n")
	got, err := Scan(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Branch != "feature" {
		t.Fatalf("%+v", got)
	}
}

func TestScanGrokStrReplaceUsesPrecedingUserTimestamp(t *testing.T) {
	home := t.TempDir()
	user := `{"role":"user","message":{"content":[{"type":"text","text":"<timestamp>Saturday, Dec 12, 2026, 10:00 PM (UTC+7)</timestamp>\n<user_query>\nPlease edit receiver.go. Do not store this query.\n</user_query>"}]}}`
	edit := grokAssistant("", "StrReplace", map[string]any{"path": "receiver.go", "old_string": "before", "new_string": "after"})
	read := grokAssistant("", "Read", map[string]any{"path": "only-read.go"})
	grep := grokAssistant("", "Grep", map[string]any{"path": "searched.go"})
	glob := grokAssistant("", "Glob", map[string]any{"path": "matched.go"})
	shell := grokAssistant("", "Shell", map[string]any{"command": "echo receiver.go"})
	writeFile(t, filepath.Join(home, ".grok", "agent-host", "projects", "tmp-proj", "agent-transcripts", "session-grok-a", "session-grok-a.jsonl"), grokLines(user, read, grep, glob, shell, edit))
	writeFile(t, filepath.Join(home, ".grok", "agent-host", "projects", "tmp-proj", "agent-transcripts", "session-grok-b", "session-grok-b.jsonl"),
		grokAssistant("", "StrReplace", map[string]any{"path": "alone.go", "old_string": "before", "new_string": "after"}))
	got, err := Scan(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("writes %d, want a timed StrReplace and an untimed one: %+v", len(got), got)
	}
	var timed, untimed *Write
	for i := range got {
		switch got[i].Path {
		case "receiver.go":
			timed = &got[i]
		case "alone.go":
			untimed = &got[i]
		}
		if containsText(got[i], "old_string", "new_string", "before", "after", "user_query", "Please edit", "Saturday") {
			t.Fatalf("stored transcript text: %+v", got[i])
		}
	}
	if timed == nil || timed.Agent != "grok" || timed.SessionID != "session-grok-a" {
		t.Fatalf("StrReplace was not stored: %+v", got)
	}
	want := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	if timed.Written == nil || !timed.Written.Equal(want) {
		t.Fatalf("written %+v, want %s", timed.Written, want)
	}
	if untimed == nil || untimed.Written != nil || untimed.SessionID != "session-grok-b" {
		t.Fatalf("untimed write %+v", untimed)
	}
}

func TestParseGrokClockZones(t *testing.T) {
	got, ok := parseGrokClock("Wednesday, Dec 9, 2026, 8:35 PM (UTC+7)")
	if !ok || !got.Equal(time.Date(2026, 12, 9, 13, 35, 0, 0, time.UTC)) {
		t.Fatalf("%v %v", got, ok)
	}
	got, ok = parseGrokClock("Saturday, Dec 12, 2026, 3:00 PM (UTC)")
	if !ok || !got.Equal(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)) {
		t.Fatalf("UTC %v %v", got, ok)
	}
	got, ok = parseGrokClock("Saturday, Dec 12, 2026, 10:30 AM (UTC-5)")
	if !ok || !got.Equal(time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC)) {
		t.Fatalf("UTC-5 %v %v", got, ok)
	}
	got, ok = parseGrokClock("Saturday, Dec 12, 2026, 10:30 PM (UTC+05:30)")
	if !ok || !got.Equal(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC)) {
		t.Fatalf("UTC+05:30 %v %v", got, ok)
	}
	if _, ok := parseGrokClock("not a clock"); ok {
		t.Fatal("unparsed clock accepted")
	}
}

func TestScanCreateAndDeleteCount(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".grok", "agent-host", "projects", "tmp-proj", "agent-transcripts", "session-grok-a", "a.jsonl"), grokLines(
		grokAssistant("", "Write", map[string]any{"filePath": "created.go"}),
		grokAssistant("", "Delete", map[string]any{"target_file": "removed.go"}),
		grokAssistant("", "NotebookEdit", map[string]any{"notebook_path": "notes.ipynb"}),
	))
	got, err := Scan(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("%+v", got)
	}
	for _, w := range got {
		if w.Written != nil {
			t.Fatalf("missing timestamp stored a time: %+v", w)
		}
	}
}

func TestDecodeRepos(t *testing.T) {
	if got := DecodeClaudeProject("-tmp-proj"); got != "/tmp/proj" {
		t.Fatalf("claude %q", got)
	}
	if got := DecodeGrokProject("tmp-proj"); got != "/tmp/proj" {
		t.Fatalf("grok %q", got)
	}
}

func TestDecodeKeepsHyphenatedDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "work", "sdf-core", "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "work", "sdf", "core"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := decodeProject("work-sdf-core", root, false, nil), filepath.Join(root, "work", "sdf-core"); got != want {
		t.Fatalf("longest %s, want %s", got, want)
	}
	if got, want := decodeProject("-work-sdf-core", root, true, nil), filepath.Join(root, "work", "sdf-core"); got != want {
		t.Fatalf("claude %s, want %s", got, want)
	}
	if got, want := decodeProject("work-sdf-core-internal", root, false, nil), filepath.Join(root, "work", "sdf-core", "internal"); got != want {
		t.Fatalf("child %s, want %s", got, want)
	}
	onlySlash := t.TempDir()
	if err := os.MkdirAll(filepath.Join(onlySlash, "work", "sdf", "core"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := decodeProject("work-sdf-core", onlySlash, false, nil), filepath.Join(onlySlash, "work", "sdf", "core"); got != want {
		t.Fatalf("slash %s, want %s", got, want)
	}
	linked := t.TempDir()
	if err := os.Mkdir(filepath.Join(linked, "realdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("realdir", filepath.Join(linked, "sdf-core")); err != nil {
		t.Fatal(err)
	}
	if got, want := decodeProject("sdf-core", linked, false, nil), filepath.Join(linked, "sdf-core"); got != want {
		t.Fatalf("symlink %s, want %s", got, want)
	}
}

func TestTailPollReadsGrowthOnce(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "projects", "-tmp-proj", "sess.jsonl")
	writeFile(t, path, claudeLines(
		assistant("session-claude-a", "2026-12-12T14:59:00Z", "Write", map[string]any{"file_path": "a.go"}),
	))
	var tail Tail
	got, err := tail.Poll(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != "a.go" {
		t.Fatalf("first %+v", got)
	}
	got, err = tail.Poll(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("second poll re-read %+v", got)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(assistant("session-claude-a", "2026-12-12T14:59:01Z", "Write", map[string]any{"file_path": "b.go"}) + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	got, err = tail.Poll(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != "b.go" {
		t.Fatalf("append %+v", got)
	}
}

func TestTailLeavesPartialLine(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "projects", "-tmp-proj", "sess.jsonl")
	line := assistant("session-claude-a", "2026-12-12T14:59:00Z", "Write", map[string]any{"file_path": "a.go"})
	writeFile(t, path, line)
	var tail Tail
	got, err := tail.Poll(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("partial line stored %+v", got)
	}
	if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = tail.Poll(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != "a.go" {
		t.Fatalf("completed %+v", got)
	}
}

func TestTailKeepsGrokClockAcrossPolls(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".grok", "agent-host", "projects", "tmp-proj", "agent-transcripts", "session-grok-a", "session-grok-a.jsonl")
	user := `{"role":"user","message":{"content":[{"type":"text","text":"<timestamp>Saturday, Dec 12, 2026, 10:00 PM (UTC+7)</timestamp>\n<user_query>\nPlease edit receiver.go. Do not store this query.\n</user_query>"}]}}`
	writeFile(t, path, grokLines(user))
	var tail Tail
	got, err := tail.Poll(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("user line stored %+v", got)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	edit := grokAssistant("", "StrReplace", map[string]any{"path": "receiver.go", "old_string": "before", "new_string": "after"})
	if _, err := f.WriteString(edit + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	got, err = tail.Poll(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != "receiver.go" || got[0].SessionID != "session-grok-a" {
		t.Fatalf("%+v", got)
	}
	want := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	if got[0].Written == nil || !got[0].Written.Equal(want) {
		t.Fatalf("written %+v, want %s", got[0].Written, want)
	}
	if containsText(got[0], "Please edit", "Saturday", "old_string", "before") {
		t.Fatalf("stored transcript text %+v", got[0])
	}
}

func TestTailRereadsWhenFileShrinks(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude", "projects", "-tmp-proj", "sess.jsonl")
	first := assistant("session-claude-a", "2026-12-12T14:59:00Z", "Write", map[string]any{"file_path": "a.go"})
	second := assistant("session-claude-a", "2026-12-12T14:59:01Z", "Write", map[string]any{"file_path": "b.go"})
	writeFile(t, path, claudeLines(first, second))
	var tail Tail
	got, err := tail.Poll(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("first %+v", got)
	}
	if err := os.WriteFile(path, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = tail.Poll(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("empty %+v", got)
	}
	if err := os.WriteFile(path, []byte(first+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = tail.Poll(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != "a.go" {
		t.Fatalf("regrown %+v", got)
	}
}

func TestScanKeepsLastLineWithoutNewline(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".claude", "projects", "-tmp-proj", "sess.jsonl"),
		assistant("session-claude-a", "2026-12-12T14:59:00Z", "Write", map[string]any{"file_path": "a.go"}))
	got, err := Scan(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != "a.go" {
		t.Fatalf("%+v", got)
	}
}

func TestTailStopReadsNothing(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".claude", "projects", "-tmp-proj", "sess.jsonl"), claudeLines(
		assistant("session-claude-a", "2026-12-12T14:59:00Z", "Write", map[string]any{"file_path": "a.go"}),
	))
	stop := make(chan struct{})
	close(stop)
	var tail Tail
	got, err := tail.Poll(home, stop)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("stop still read %+v", got)
	}
	got, err = tail.Poll(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != "a.go" {
		t.Fatalf("after stop %+v", got)
	}
}

func looksSecret(v string) bool {
	for _, needle := range []string{"sk-", "ghp_", "github_pat_", "AKIA"} {
		if len(v) >= len(needle) && contains(v, needle) {
			return true
		}
	}
	return false
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || (len(s) > 0 && indexOf(s, sub) >= 0))
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func containsText(w Write, parts ...string) bool {
	blob := w.Agent + "\n" + w.SessionID + "\n" + w.Repo + "\n" + w.Branch + "\n" + w.Path
	for _, p := range parts {
		if indexOf(blob, p) >= 0 {
			return true
		}
	}
	return false
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func claudeLines(lines ...string) string {
	out := ""
	for _, line := range lines {
		out += line + "\n"
	}
	return out
}

func grokLines(lines ...string) string { return claudeLines(lines...) }

func assistant(session, ts, tool string, input map[string]any) string {
	return mustJSON(map[string]any{
		"type":      "assistant",
		"sessionId": session,
		"timestamp": ts,
		"cwd":       "/tmp/proj",
		"message": map[string]any{
			"role": "assistant",
			"content": []any{
				map[string]any{"type": "text", "text": "I will edit the file now. Do not store this sentence."},
				map[string]any{"type": "tool_use", "name": tool, "input": input},
			},
		},
	})
}

func userLine(text string) string {
	return mustJSON(map[string]any{
		"type":      "user",
		"sessionId": "session-claude-a",
		"timestamp": "2026-12-12T14:58:00Z",
		"message":   map[string]any{"role": "user", "content": text},
	})
}

func grokAssistant(ts, tool string, input map[string]any) string {
	rec := map[string]any{
		"role": "assistant",
		"message": map[string]any{
			"content": []any{
				map[string]any{"type": "text", "text": "Running a tool. Do not store this sentence."},
				map[string]any{"type": "tool_use", "name": tool, "input": input},
				map[string]any{"type": "tool_result", "content": "tool stdout that must not be stored"},
			},
		},
	}
	if ts != "" {
		rec["timestamp"] = ts
	}
	return mustJSON(rec)
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func TestWrittenWithinHour(t *testing.T) {
	a := time.Date(2026, 12, 12, 14, 59, 0, 0, time.UTC)
	b := time.Date(2026, 12, 12, 15, 1, 0, 0, time.UTC)
	if !Overlaps(a, b, time.Hour) {
		t.Fatal("14:59 and 15:01 overlap")
	}
	c := a.Add(time.Hour + time.Nanosecond)
	if Overlaps(a, c, time.Hour) {
		t.Fatal("more than one hour apart overlaps")
	}
}
