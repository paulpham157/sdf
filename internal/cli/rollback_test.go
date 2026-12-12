package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/backup"
	"github.com/paulpham157/sdf/internal/sdfhome"
)

func rollbackHome(t *testing.T) (string, backup.Journal) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir, err := sdfhome.BackupsDir(home)
	if err != nil {
		t.Fatal(err)
	}
	return home, backup.Open(dir)
}

func putFile(t *testing.T, path, body string, mode fs.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func fileBody(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func requireGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s exists (err %v), want it gone", path, err)
	}
}

func recordWrites(t *testing.T, j backup.Journal, command string, writes ...backup.Write) backup.SetID {
	t.Helper()
	run := j.Begin(command)
	for _, w := range writes {
		if _, err := run.Write(w); err != nil {
			t.Fatal(err)
		}
	}
	id, err := run.Close()
	if err != nil || id == "" {
		t.Fatalf("Close = %q, %v", id, err)
	}
	return id
}

func put(path, body string) backup.Write {
	return backup.Write{Path: path, Body: []byte(body)}
}

func sum(body string) string {
	s := sha256.Sum256([]byte(body))
	return hex.EncodeToString(s[:])
}

func idTime(t *testing.T, id backup.SetID) string {
	t.Helper()
	at, err := time.Parse("20060102-150405", string(id)[:15])
	if err != nil {
		t.Fatal(err)
	}
	return at.UTC().Format(time.RFC3339)
}

type publishedFile struct {
	Path         string `json:"path"`
	Action       string `json:"action"`
	Backup       string `json:"backup"`
	BeforeSHA256 string `json:"before_sha256"`
	AfterSHA256  string `json:"after_sha256"`
}

type publishedSet struct {
	ID         string          `json:"id"`
	Time       string          `json:"time"`
	Command    string          `json:"command"`
	State      string          `json:"state"`
	RollbackOf *string         `json:"rollback_of"`
	Bytes      int64           `json:"bytes"`
	Files      []publishedFile `json:"files"`
}

func listedSets(t *testing.T) []publishedSet {
	t.Helper()
	code, out, errOut := runSDF("rollback", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("rollback --json: %d %q", code, errOut)
	}
	var view struct {
		Sets []publishedSet `json:"sets"`
	}
	if err := json.Unmarshal([]byte(out), &view); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return view.Sets
}

func listedSet(t *testing.T, id string) publishedSet {
	t.Helper()
	for _, s := range listedSets(t) {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("backup set %s is not listed", id)
	return publishedSet{}
}

func rollbackOf(t *testing.T, id backup.SetID) publishedSet {
	t.Helper()
	for _, s := range listedSets(t) {
		if s.RollbackOf != nil && *s.RollbackOf == string(id) {
			return s
		}
	}
	t.Fatalf("no listed set rolls back %s", id)
	return publishedSet{}
}

var undoLine = regexp.MustCompile(`(?m)^rolled back (\S+); undo with: sdf rollback (\S+)$`)

func TestRollbackListsAnEmptyJournal(t *testing.T) {
	home, _ := rollbackHome(t)
	code, out, errOut := runSDF("rollback")
	if want := "no backup sets in " + filepath.Join(home, ".sdf", "backups") + "\n"; code != 0 || out != want || errOut != "" {
		t.Fatalf("rollback: %d %q %q, want 0 %q", code, out, errOut, want)
	}
	code, out, errOut = runSDF("rollback", "--json")
	var view map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &view); err != nil || code != 0 || errOut != "" {
		t.Fatalf("rollback --json: %d %q %q %v", code, out, errOut, err)
	}
	if string(view["sets"]) != "[]" {
		t.Fatalf("sets = %s, want []", view["sets"])
	}
	requireGone(t, filepath.Join(home, ".sdf"))
}

func TestRollbackListsSetsNewestFirstWithoutContents(t *testing.T) {
	home, j := rollbackHome(t)
	config := filepath.Join(home, ".grok", "config.toml")
	hook := filepath.Join(home, ".grok", "hooks", "sdf-session.json")
	serve := filepath.Join(home, ".sdf", "config", "serve.json")
	putFile(t, config, "api_key = \"old-secret\"\n", 0o600)
	first := recordWrites(t, j, "init grok --write", put(config, "api_key = \"new-secret\"\n"), put(hook, "{\"hook-body\":1}\n"))
	removal := j.Begin("init grok --rollback")
	if err := removal.Remove(config); err != nil {
		t.Fatal(err)
	}
	second, err := removal.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.Begin("start --port 5318").Write(put(serve, "{\"port\":5318}\n")); err != nil {
		t.Fatal(err)
	}
	sets := listedSets(t)
	if len(sets) != 3 || sets[1].ID != string(second) || sets[2].ID != string(first) {
		t.Fatalf("listed %+v", sets)
	}
	open := backup.SetID(sets[0].ID)

	code, out, errOut := runSDF("rollback")
	want := strings.Join([]string{
		fmt.Sprintf("%s  %s  open  0 B  start --port 5318", open, idTime(t, open)),
		"  created    " + serve,
		fmt.Sprintf("%s  %s  complete  %d B  init grok --rollback", second, idTime(t, second), len("api_key = \"new-secret\"\n")),
		"  removed    " + config,
		fmt.Sprintf("%s  %s  complete  %d B  init grok --write", first, idTime(t, first), len("api_key = \"old-secret\"\n")),
		"  overwrote  " + config,
		"  created    " + hook,
	}, "\n") + "\n"
	if code != 0 || out != want || errOut != "" {
		t.Fatalf("rollback: %d %q\ngot:\n%s\nwant:\n%s", code, errOut, out, want)
	}
	for _, secret := range []string{"old-secret", "new-secret", "hook-body", "5318}"} {
		if strings.Contains(out, secret) {
			t.Fatalf("the list prints file contents (%q):\n%s", secret, out)
		}
	}
}

func TestRollbackJSONIsThePublishedView(t *testing.T) {
	home, j := rollbackHome(t)
	config := filepath.Join(home, ".codex", "config.toml")
	hook := filepath.Join(home, ".codex", "hooks.json")
	putFile(t, config, "a = 1\n", 0o600)
	id := recordWrites(t, j, "init codex --write", put(config, "a = 2\n"), put(hook, "{}\n"))

	code, out, _ := runSDF("rollback", "--json")
	if code != 0 || !strings.Contains(out, `"rollback_of": null`) {
		t.Fatalf("rollback_of is not a JSON null: %d\n%s", code, out)
	}
	got := listedSet(t, string(id))
	if got.Time != idTime(t, id) || got.Command != "init codex --write" || got.State != "complete" || got.RollbackOf != nil || got.Bytes != int64(len("a = 1\n")) || len(got.Files) != 2 {
		t.Fatalf("set %+v", got)
	}
	over, created := got.Files[0], got.Files[1]
	if over.Path != config || over.Action != "overwrote" || over.BeforeSHA256 != sum("a = 1\n") || over.AfterSHA256 != sum("a = 2\n") {
		t.Fatalf("overwrote entry %+v", over)
	}
	if !filepath.IsAbs(over.Backup) || !strings.HasPrefix(over.Backup, filepath.Join(home, ".sdf", "backups")+string(filepath.Separator)) || fileBody(t, over.Backup) != "a = 1\n" {
		t.Fatalf("backup %q", over.Backup)
	}
	if created.Path != hook || created.Action != "created" || created.Backup != "" || created.BeforeSHA256 != "" || created.AfterSHA256 != sum("{}\n") {
		t.Fatalf("created entry %+v", created)
	}
}

func TestRollbackJSONOnlyLists(t *testing.T) {
	home, j := rollbackHome(t)
	config := filepath.Join(home, ".grok", "config.toml")
	putFile(t, config, "x\n", 0o600)
	id := recordWrites(t, j, "init grok --write", put(config, "y\n"))
	for _, args := range [][]string{
		{"rollback", "--json", "--last"},
		{"rollback", "--json", string(id)},
		{"rollback", "--json", "--prune", string(id)},
		{"rollback", "--prune", "--before", "1d", "--json"},
	} {
		code, out, errOut := runSDF(args...)
		if code != 2 || out != "" || !strings.Contains(errOut, "--json") {
			t.Fatalf("%v: %d %q %q", args, code, out, errOut)
		}
	}
	if fileBody(t, config) != "y\n" || listedSet(t, string(id)).State != "complete" {
		t.Fatal("a --json usage error changed the journal or a file")
	}
}

func TestRollbackLastPutsBackBytesModeAndCreatedFiles(t *testing.T) {
	home, j := rollbackHome(t)
	config := filepath.Join(home, ".grok", "config.toml")
	skill := filepath.Join(home, ".grok", "skills", "sdf-decisions", "SKILL.md")
	putFile(t, config, "model = \"x\"\n", 0o640)
	id := recordWrites(t, j, "init grok --write", put(config, "model = \"x\"\n[otel]\n"), put(skill, "# skill\n"))

	code, out, errOut := runSDF("rollback", "--last")
	m := undoLine.FindStringSubmatch(out)
	if code != 0 || errOut != "" || m == nil || m[1] != string(id) {
		t.Fatalf("rollback --last: %d %q %q", code, out, errOut)
	}
	rid := m[2]
	if want := "restored " + config + "\nremoved " + skill + "\n" + m[0] + "\n"; out != want {
		t.Fatalf("stdout %q, want %q", out, want)
	}
	if fileBody(t, config) != "model = \"x\"\n" {
		t.Fatalf("config = %q", fileBody(t, config))
	}
	if info, err := os.Stat(config); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o640) {
		t.Fatalf("config mode %v %v, want 0640", info.Mode(), err)
	}
	requireGone(t, filepath.Join(home, ".grok", "skills"))
	if got := listedSet(t, string(id)).State; got != "rolled-back" {
		t.Fatalf("state %s, want rolled-back", got)
	}
	if own := rollbackOf(t, id); own.ID != rid || own.Command != "rollback --last" || own.State != "complete" {
		t.Fatalf("rollback set %+v, want id %s with command %q", own, rid, "rollback --last")
	}

	code, out, errOut = runSDF("rollback", "--last")
	if code != 1 || out != "" || !strings.Contains(errOut, "no backup set to roll back") {
		t.Fatalf("second --last: %d %q %q", code, out, errOut)
	}

	code, out, errOut = runSDF("rollback", rid)
	if code != 0 || errOut != "" || !strings.Contains(out, "rolled back "+rid+"; undo with: sdf rollback ") {
		t.Fatalf("rollback %s: %d %q %q", rid, code, out, errOut)
	}
	if fileBody(t, config) != "model = \"x\"\n[otel]\n" || fileBody(t, skill) != "# skill\n" {
		t.Fatal("rolling back the rollback did not put sdf's bytes back")
	}
	if got := listedSet(t, string(id)).State; got != "complete" {
		t.Fatalf("state of %s after its rollback was undone: %s, want complete", id, got)
	}
}

func TestRollbackLastTakesAnOpenSet(t *testing.T) {
	home, j := rollbackHome(t)
	config := filepath.Join(home, ".pi", "agent", "settings.json")
	putFile(t, config, "{}\n", 0o600)
	recordWrites(t, j, "init codex --write", put(filepath.Join(home, ".codex", "config.toml"), "a\n"))
	if _, err := j.Begin("init pi --write --global").Write(put(config, "{\"x\":1}\n")); err != nil {
		t.Fatal(err)
	}
	sets := listedSets(t)
	if sets[0].State != "open" {
		t.Fatalf("newest set %+v, want open", sets[0])
	}
	// The write never closed, and this process still holds its lock. A dead
	// command does not. Drop the lock so --last sees a stale open set.
	backup.ReleaseProcessHolds()
	code, out, errOut := runSDF("rollback", "--last")
	if code != 0 || errOut != "" || !strings.Contains(out, "restored "+config+"\nrolled back "+sets[0].ID+";") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if fileBody(t, config) != "{}\n" {
		t.Fatalf("config = %q", fileBody(t, config))
	}
}

func TestRollbackRefusesDriftAndForceKeepsTheEdits(t *testing.T) {
	home, j := rollbackHome(t)
	config := filepath.Join(home, ".grok", "config.toml")
	hook := filepath.Join(home, ".grok", "hooks", "sdf-session.json")
	putFile(t, config, "orig\n", 0o600)
	id := recordWrites(t, j, "init grok --write", put(config, "orig\nsdf\n"), put(hook, "{}\n"))
	putFile(t, config, "orig\nsdf\n# mine\n", 0o600)
	putFile(t, hook, "{\"mine\":true}\n", 0o600)
	backupCopy := listedSet(t, string(id)).Files[0].Backup

	code, out, errOut := runSDF("rollback", string(id))
	if code != 1 || out != "" {
		t.Fatalf("drift: %d %q %q", code, out, errOut)
	}
	for _, want := range []string{
		"no file was changed",
		config + " was changed after sdf wrote it; backup: " + backupCopy,
		hook + " was changed after sdf wrote it; sdf created it, so there is no backup copy",
		"sdf rollback " + string(id) + " --force",
	} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	if fileBody(t, config) != "orig\nsdf\n# mine\n" || fileBody(t, hook) != "{\"mine\":true}\n" || fileBody(t, backupCopy) != "orig\n" {
		t.Fatal("a refused rollback changed a file")
	}

	code, out, errOut = runSDF("rollback", string(id), "--force")
	if code != 0 || errOut != "" || !strings.Contains(out, "restored "+config+"\nremoved "+hook+"\n") {
		t.Fatalf("--force: %d %q %q", code, out, errOut)
	}
	if fileBody(t, config) != "orig\n" {
		t.Fatalf("config = %q", fileBody(t, config))
	}
	requireGone(t, hook)
	own := rollbackOf(t, id)
	if own.Command != "rollback "+string(id)+" --force" {
		t.Fatalf("rollback set command %q", own.Command)
	}
	kept := map[string]string{}
	for _, f := range own.Files {
		kept[f.Path] = fileBody(t, f.Backup)
	}
	if kept[config] != "orig\nsdf\n# mine\n" || kept[hook] != "{\"mine\":true}\n" {
		t.Fatalf("the rollback's own set keeps %q", kept)
	}
}

func TestRollbackRefusesUnknownMalformedAndFinishedSets(t *testing.T) {
	home, j := rollbackHome(t)
	config := filepath.Join(home, ".grok", "config.toml")
	code, out, errOut := runSDF("rollback", "--last")
	if code != 1 || out != "" || !strings.Contains(errOut, "no backup set to roll back in "+filepath.Join(home, ".sdf", "backups")) {
		t.Fatalf("--last on an empty journal: %d %q %q", code, out, errOut)
	}
	id := recordWrites(t, j, "init grok --write", put(config, "a\n"))
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"rollback", "20990101-000000-01"}, "no backup set 20990101-000000-01 in "},
		{[]string{"rollback", "../x"}, "is not a backup set id"},
		{[]string{"rollback", "20261212-024501"}, "is not a backup set id"},
		{[]string{"rollback", "--prune", "../x"}, "is not a backup set id"},
		{[]string{"rollback", "--prune", string(id), "20990101-000000-01"}, "no backup set 20990101-000000-01 in "},
	} {
		code, out, errOut := runSDF(tc.args...)
		if code != 1 || out != "" || !strings.Contains(errOut, tc.want) {
			t.Fatalf("%v: %d %q %q, want exit 1 and %q", tc.args, code, out, errOut, tc.want)
		}
	}
	if listedSet(t, string(id)).State != "complete" || fileBody(t, config) != "a\n" {
		t.Fatal("a refused id changed the journal or a file")
	}
	if code, _, errOut := runSDF("rollback", string(id)); code != 0 {
		t.Fatalf("first rollback: %d %q", code, errOut)
	}
	code, out, errOut = runSDF("rollback", string(id))
	if code != 1 || out != "" || !strings.Contains(errOut, "already rolled back") {
		t.Fatalf("second rollback of %s: %d %q %q", id, code, out, errOut)
	}
}

func TestRollbackOfServeConfigSaysTheDaemonKeepsItsConfiguration(t *testing.T) {
	home, j := rollbackHome(t)
	serve := filepath.Join(home, ".sdf", "config", "serve.json")
	other := filepath.Join(home, ".grok", "config.toml")
	const note = "a running sdf daemon keeps its current configuration until you run sdf restart\n"
	putFile(t, serve, "{\"port\":4318}\n", 0o600)
	putFile(t, other, "a\n", 0o600)
	serveSet := recordWrites(t, j, "start --port 5318", put(serve, "{\"port\":5318}\n"))
	otherSet := recordWrites(t, j, "init grok --write", put(other, "b\n"))

	code, out, errOut := runSDF("rollback", string(otherSet))
	if code != 0 || errOut != "" || strings.Contains(out, "sdf restart") {
		t.Fatalf("rollback of a set without serve.json: %d %q %q", code, out, errOut)
	}
	code, out, errOut = runSDF("rollback", string(serveSet))
	if code != 0 || errOut != "" || !strings.HasPrefix(out, "restored "+serve+"\n") || !strings.HasSuffix(out, note) {
		t.Fatalf("rollback of serve.json: %d %q %q", code, out, errOut)
	}
	if fileBody(t, serve) != "{\"port\":4318}\n" {
		t.Fatalf("serve.json = %q", fileBody(t, serve))
	}
}

func TestRollbackPruneRemovesSetsAndNeverUserFiles(t *testing.T) {
	home, j := rollbackHome(t)
	first := filepath.Join(home, ".grok", "config.toml")
	second := filepath.Join(home, ".codex", "config.toml")
	putFile(t, first, "a\n", 0o600)
	older := recordWrites(t, j, "init grok --write", put(first, "b\n"))
	newer := recordWrites(t, j, "init codex --write", put(second, "c\n"))

	code, out, errOut := runSDF("rollback", "--prune", string(older))
	if code != 0 || out != "pruned "+string(older)+"\n" || errOut != "" {
		t.Fatalf("--prune id: %d %q %q", code, out, errOut)
	}
	if sets := listedSets(t); len(sets) != 1 || sets[0].ID != string(newer) {
		t.Fatalf("after prune: %+v", sets)
	}
	requireGone(t, filepath.Join(j.Dir(), string(older)))

	for _, before := range []string{"30d", "1h"} {
		code, out, errOut = runSDF("rollback", "--prune", "--before", before)
		if code != 0 || !strings.HasPrefix(out, "no backup set older than ") || errOut != "" {
			t.Fatalf("--before %s: %d %q %q", before, code, out, errOut)
		}
	}
	code, out, errOut = runSDF("rollback", "--prune", "--before=2999-01-01T00:00:00Z")
	if code != 0 || out != "pruned "+string(newer)+"\n" || errOut != "" {
		t.Fatalf("--before RFC3339: %d %q %q", code, out, errOut)
	}
	if sets := listedSets(t); len(sets) != 0 {
		t.Fatalf("after prune --before: %+v", sets)
	}
	if fileBody(t, first) != "b\n" || fileBody(t, second) != "c\n" {
		t.Fatal("prune changed a user file")
	}
}

func TestRollbackUsageErrors(t *testing.T) {
	home, _ := rollbackHome(t)
	for _, args := range [][]string{
		{"--prune"},
		{"--prune", "--before"},
		{"--prune", "--before", "yesterday"},
		{"--prune", "--before", "-2d"},
		{"--prune", "--before", "-1h"},
		{"--prune", "--last"},
		{"--prune", "--force", "20261212-024501-01"},
		{"--prune", "20261212-024501-01", "--before", "1d"},
		{"--before", "1d"},
		{"--last", "20261212-024501-01"},
		{"20261212-024501-01", "20261212-024501-02"},
		{"--force"},
	} {
		code, out, errOut := runSDF(append([]string{"rollback"}, args...)...)
		if code != 2 || out != "" || !strings.HasPrefix(errOut, "sdf rollback: ") {
			t.Fatalf("%v: %d %q %q, want exit 2", args, code, out, errOut)
		}
	}
	code, out, errOut := runSDF("rollback", "--bogus\x1b[31m")
	if code != 2 || out != "" || errOut != "unrecognized arguments: \"--bogus\\x1b[31m\"\n" {
		t.Fatalf("--bogus: %d %q %q", code, out, errOut)
	}
	requireGone(t, filepath.Join(home, ".sdf"))
}

func TestRollbackCutoffForms(t *testing.T) {
	now := time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)
	for in, want := range map[string]time.Time{
		"30d":                  now.Add(-30 * 24 * time.Hour),
		"0d":                   now,
		"12h":                  now.Add(-12 * time.Hour),
		"90m":                  now.Add(-90 * time.Minute),
		"2026-01-02T03:04:05Z": time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	} {
		got, err := parseCutoff(in, now)
		if err != nil || !got.Equal(want) {
			t.Fatalf("parseCutoff(%q) = %v, %v, want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"106752d", "9999999999d", "-1d", "-2h", "d", "soon"} {
		if got, err := parseCutoff(in, now); err == nil {
			t.Fatalf("parseCutoff(%q) = %v, want an error", in, got)
		}
	}
}

// TestRollbackHoldHelper is a subprocess. With SDF_ROLLBACK_HOLD=1 it
// opens a backup set, writes one file, and waits. It does not close the
// set. Process exit is what releases the set, the way a crashed sdf does.
func TestRollbackHoldHelper(t *testing.T) {
	if os.Getenv("SDF_ROLLBACK_HOLD") != "1" {
		return
	}
	run := backup.Open(os.Getenv("SDF_ROLLBACK_HOLD_JOURNAL")).Begin(os.Getenv("SDF_ROLLBACK_HOLD_COMMAND"))
	_, err := run.Write(backup.Write{
		Path: os.Getenv("SDF_ROLLBACK_HOLD_PATH"),
		Body: []byte(os.Getenv("SDF_ROLLBACK_HOLD_BODY")),
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(os.Getenv("SDF_ROLLBACK_HOLD_READY"), []byte("ready\n"), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	_, _ = os.Stdin.Read(make([]byte, 1))
	os.Exit(0)
}

type rollbackHold struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stderr *bytes.Buffer
	exited chan struct{}
}

func (h *rollbackHold) stop() {
	if h == nil || h.stdin == nil {
		return
	}
	_ = h.stdin.Close()
	h.stdin = nil
	select {
	case <-h.exited:
	case <-time.After(5 * time.Second):
		if h.cmd.Process != nil {
			_ = h.cmd.Process.Kill()
		}
		<-h.exited
	}
}

func startRollbackHold(t *testing.T, journal, path, command, body string) *rollbackHold {
	t.Helper()
	ready := filepath.Join(t.TempDir(), "ready")
	cmd := exec.Command(os.Args[0], "-test.run=^TestRollbackHoldHelper$", "-test.count=1")
	cmd.Env = append(os.Environ(),
		"SDF_ROLLBACK_HOLD=1",
		"SDF_ROLLBACK_HOLD_JOURNAL="+journal,
		"SDF_ROLLBACK_HOLD_PATH="+path,
		"SDF_ROLLBACK_HOLD_COMMAND="+command,
		"SDF_ROLLBACK_HOLD_BODY="+body,
		"SDF_ROLLBACK_HOLD_READY="+ready,
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	h := &rollbackHold{cmd: cmd, stdin: stdin, stderr: &bytes.Buffer{}, exited: make(chan struct{})}
	cmd.Stderr = h.stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = cmd.Wait()
		close(h.exited)
	}()
	t.Cleanup(h.stop)
	deadline := time.Now().Add(15 * time.Second)
	for {
		select {
		case <-h.exited:
			t.Fatalf("holder exited before the set was open: %s", h.stderr.String())
		default:
		}
		if st, err := os.Stat(ready); err == nil && st.Size() > 0 {
			return h
		}
		if time.Now().After(deadline) {
			t.Fatalf("holder did not open the set: %s", h.stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func refuseRunning(t *testing.T, args []string, id backup.SetID, command string) {
	t.Helper()
	code, stdout, errOut := runSDF(args...)
	if code == 0 || !strings.Contains(errOut, string(id)) || !strings.Contains(errOut, command) {
		t.Fatalf("sdf %s = %d\nstdout: %s\nstderr: %s\nwant a refusal naming %s and %s", strings.Join(args, " "), code, stdout, errOut, id, command)
	}
}

func TestRollbackRefusesASetWhoseCommandIsStillRunning(t *testing.T) {
	home, j := rollbackHome(t)
	path := filepath.Join(home, "watched.toml")
	putFile(t, path, "original\n", 0o644)
	const command = "init grok --write"
	dir, err := sdfhome.BackupsDir(home)
	if err != nil {
		t.Fatal(err)
	}
	hold := startRollbackHold(t, dir, path, command, "changed\n")

	list, err := j.Sets()
	if err != nil || len(list) != 1 || list[0].State != backup.StateOpen || list[0].Command != command {
		t.Fatalf("sets = %+v, %v, want one open set for %s", list, err, command)
	}
	id := list[0].ID
	refuseRunning(t, []string{"rollback", "--last"}, id, command)
	refuseRunning(t, []string{"rollback", string(id)}, id, command)
	refuseRunning(t, []string{"rollback", "--prune", string(id)}, id, command)
	refuseRunning(t, []string{"rollback", "--prune", "--before", "2099-01-01T00:00:00Z"}, id, command)
	if got := fileBody(t, path); got != "changed\n" {
		t.Fatalf("file = %q, want the running command's bytes left in place", got)
	}
	if list, err = j.Sets(); err != nil || len(list) != 1 || list[0].ID != id || list[0].State != backup.StateOpen {
		t.Fatalf("sets after the refusals = %+v, %v, want the open set kept", list, err)
	}

	hold.stop()
	code, stdout, errOut := runSDF("rollback", "--last")
	if code != 0 {
		t.Fatalf("rollback --last after the command died = %d\n%s%s", code, stdout, errOut)
	}
	if got := fileBody(t, path); got != "original\n" {
		t.Fatalf("file = %q, want the open set of the dead command rolled back", got)
	}
}

func TestRollbackOfADeadCommandsOpenSetStillWorks(t *testing.T) {
	home, j := rollbackHome(t)
	path := filepath.Join(home, "watched.toml")
	putFile(t, path, "original\n", 0o644)
	dir, err := sdfhome.BackupsDir(home)
	if err != nil {
		t.Fatal(err)
	}
	hold := startRollbackHold(t, dir, path, "init grok --write", "changed\n")
	hold.stop()

	list, err := j.Sets()
	if err != nil || len(list) != 1 || list[0].State != backup.StateOpen {
		t.Fatalf("sets = %+v, %v, want one open set after the holder died", list, err)
	}
	id := list[0].ID
	code, stdout, errOut := runSDF("rollback", string(id))
	if code != 0 {
		t.Fatalf("rollback %s = %d\n%s%s", id, code, stdout, errOut)
	}
	if got := fileBody(t, path); got != "original\n" {
		t.Fatalf("file = %q, want the dead command's open set rolled back", got)
	}
	code, stdout, errOut = runSDF("rollback", "--prune", string(id))
	if code != 0 {
		t.Fatalf("prune of the dead command's set = %d\n%s%s", code, stdout, errOut)
	}
	left, err := j.Sets()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range left {
		if s.ID == id {
			t.Fatalf("pruned set %s is still listed", id)
		}
	}
	if got := fileBody(t, path); got != "original\n" {
		t.Fatalf("prune changed the file to %q", got)
	}
}

func TestPruneOfADeadCommandsOpenSetStillWorks(t *testing.T) {
	home, j := rollbackHome(t)
	path := filepath.Join(home, "watched.toml")
	putFile(t, path, "original\n", 0o644)
	dir, err := sdfhome.BackupsDir(home)
	if err != nil {
		t.Fatal(err)
	}
	hold := startRollbackHold(t, dir, path, "init grok --write", "changed\n")
	hold.stop()

	list, err := j.Sets()
	if err != nil || len(list) != 1 || list[0].State != backup.StateOpen {
		t.Fatalf("sets = %+v, %v, want one open set after the holder died", list, err)
	}
	code, stdout, errOut := runSDF("rollback", "--prune", string(list[0].ID))
	if code != 0 {
		t.Fatalf("prune = %d\n%s%s", code, stdout, errOut)
	}
	if got := fileBody(t, path); got != "changed\n" {
		t.Fatalf("file = %q, want prune to leave the file alone", got)
	}
	if list, err = j.Sets(); err != nil || len(list) != 0 {
		t.Fatalf("sets after prune = %+v, %v, want none", list, err)
	}
}

func TestRollbackHelp(t *testing.T) {
	_, out, _ := runSDF("--help")
	if !regexp.MustCompile(`(?m)^  rollback +\S`).MatchString(out) {
		t.Fatalf("sdf --help has no rollback line:\n%s", out)
	}
	code, out, errOut := runSDF("rollback", "--help")
	if code != 0 || errOut != "" || !strings.HasPrefix(out, rollbackUsage+"\n") {
		t.Fatalf("rollback --help: %d %q %q", code, out, errOut)
	}
	for _, want := range []string{"--json", "--last", "--force", "--prune <id>", "--prune --before TIME", "30d", "sdf restart", "Exit codes"} {
		if !strings.Contains(out, want) {
			t.Fatalf("rollback --help lacks %q:\n%s", want, out)
		}
	}
}
