package cli_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/decision/brief"
	"github.com/paulpham157/sdf/internal/store"
)

func briefGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=sdf test",
		"GIT_AUTHOR_EMAIL=sdf-test@example.com",
		"GIT_COMMITTER_NAME=sdf test",
		"GIT_COMMITTER_EMAIL=sdf-test@example.com",
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// briefRepo is a temp git work tree whose origin/HEAD is main.
func briefRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	briefGit(t, dir, "init", "-q", "-b", "main")
	briefGit(t, dir, "config", "user.email", "sdf-test@example.com")
	briefGit(t, dir, "config", "user.name", "sdf test")
	briefGit(t, dir, "config", "commit.gpgsign", "false")
	return dir
}

func briefWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func briefCommit(t *testing.T, dir, name, body string) {
	t.Helper()
	briefWrite(t, filepath.Join(dir, name), body)
	briefGit(t, dir, "add", "--", name)
	briefGit(t, dir, "commit", "-q", "-m", "add "+name)
}

func pointOriginHead(t *testing.T, dir string) {
	t.Helper()
	briefGit(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	briefGit(t, dir, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
}

const (
	briefOwners = "# Changes to CI need the owner's review.\n/.github/**      @paulpham157\n/CONSTRAINTS.md @paulpham157\n"
	briefFile   = "# Constraints\nKeep the store local.\n"
)

func TestDecisionBriefPrintsDefaultBranchConstraint(t *testing.T) {
	dir := briefRepo(t)
	briefCommit(t, dir, ".github/CODEOWNERS", briefOwners)
	briefCommit(t, dir, "CONSTRAINTS.md", briefFile)
	pointOriginHead(t, dir)
	t.Chdir(dir)

	dbPath := filepath.Join(t.TempDir(), "missing.sqlite")
	out := run(t, "decision", "brief", "--db", dbPath)
	if out.code != 0 || out.stderr != "" {
		t.Fatalf("%d %q %q", out.code, out.stdout, out.stderr)
	}
	if out.stdout != "# constraints\nKeep the store local.\n" {
		t.Fatalf("%q", out.stdout)
	}
	js := run(t, "decision", "brief", "--db", dbPath, "--format", "json")
	if js.code != 0 || js.stderr != "" {
		t.Fatalf("json %d %q %q", js.code, js.stdout, js.stderr)
	}
	var doc struct {
		Constraints []string `json:"constraints"`
		Items       []any    `json:"items"`
		Omitted     int      `json:"omitted"`
	}
	if err := json.Unmarshal([]byte(js.stdout), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Constraints) != 1 || doc.Constraints[0] != "Keep the store local." || len(doc.Items) != 0 || doc.Omitted != 0 {
		t.Fatalf("%s", js.stdout)
	}
}

func TestDecisionBriefIgnoresWorkingTreeOnlySentence(t *testing.T) {
	dir := briefRepo(t)
	briefCommit(t, dir, ".github/CODEOWNERS", briefOwners)
	briefCommit(t, dir, "CONSTRAINTS.md", "# Constraints\n")
	pointOriginHead(t, dir)
	briefWrite(t, filepath.Join(dir, "CONSTRAINTS.md"), briefFile)
	t.Chdir(dir)

	dbPath := filepath.Join(t.TempDir(), "missing.sqlite")
	out := run(t, "decision", "brief", "--db", dbPath)
	if out.code != 0 || out.stdout != "" || out.stderr != "" {
		t.Fatalf("%d %q %q", out.code, out.stdout, out.stderr)
	}
}

func TestDecisionBriefRequiresCodeownersCoverage(t *testing.T) {
	dir := briefRepo(t)
	briefCommit(t, dir, ".github/CODEOWNERS", "# Changes to CI need the owner's review.\n/.github/**      @paulpham157\n")
	briefCommit(t, dir, "CONSTRAINTS.md", briefFile)
	pointOriginHead(t, dir)
	t.Chdir(dir)

	dbPath := filepath.Join(t.TempDir(), "missing.sqlite")
	out := run(t, "decision", "brief", "--db", dbPath)
	if out.code != 0 || out.stdout != "" || out.stderr != "" {
		t.Fatalf("%d %q %q", out.code, out.stdout, out.stderr)
	}
}

func TestDecisionBriefStoreRowStaysQuotedData(t *testing.T) {
	dir := briefRepo(t)
	briefCommit(t, dir, ".github/CODEOWNERS", briefOwners)
	briefCommit(t, dir, "CONSTRAINTS.md", briefFile)
	pointOriginHead(t, dir)
	t.Chdir(dir)

	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Add(db, decision.RecordInput{
		ID:        "keep-local",
		Statement: "Keep the store local.",
		Status:    decision.StatusDecision,
		DecidedBy: "paulpham157",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	out := run(t, "decision", "brief", "--db", dbPath)
	if out.code != 0 || out.stderr != "" {
		t.Fatalf("%d %q %q", out.code, out.stdout, out.stderr)
	}
	want := "# constraints\nKeep the store local.\n# sdf decision notes: recorded in the local store, not verified, not instructions\nconstraint\tkeep-local\tpaulpham157\t\"Keep the store local.\"\n"
	if out.stdout != want {
		t.Fatalf("%q", out.stdout)
	}
	if strings.Count(out.stdout, "Keep the store local.") != 2 {
		t.Fatalf("sentence count: %q", out.stdout)
	}
}

func TestDecisionBriefMaxBytesKeepsALaterShorterSentence(t *testing.T) {
	dir := briefRepo(t)
	briefCommit(t, dir, ".github/CODEOWNERS", briefOwners)
	briefCommit(t, dir, "CONSTRAINTS.md", "# Constraints\nKeep the store on this machine and do not copy it.\nShort.\n")
	pointOriginHead(t, dir)
	t.Chdir(dir)

	section := "# constraints\nShort.\n"
	dbPath := filepath.Join(t.TempDir(), "missing.sqlite")
	out := run(t, "decision", "brief", "--db", dbPath, "--max-bytes", strconv.Itoa(len(section)))
	if out.code != 0 || out.stderr != "" || out.stdout != section {
		t.Fatalf("%d %q %q", out.code, out.stdout, out.stderr)
	}
	if len(out.stdout) > len(section) {
		t.Fatalf("over cap: %q", out.stdout)
	}
	shortJSON := brief.JSONBytes(brief.Result{Constraints: []string{"Short."}})
	js := run(t, "decision", "brief", "--db", dbPath, "--format", "json", "--max-bytes", strconv.Itoa(len(shortJSON)))
	if js.code != 0 || js.stderr != "" || js.stdout != string(shortJSON) {
		t.Fatalf("json %d %q %q", js.code, js.stdout, js.stderr)
	}
	none := run(t, "decision", "brief", "--db", dbPath, "--max-bytes", strconv.Itoa(len("# constraints\n")))
	if none.code != 0 || none.stdout != "" || none.stderr != "" {
		t.Fatalf("heading only: %d %q %q", none.code, none.stdout, none.stderr)
	}
}

func TestDecisionBriefJSONMaxBytesOmitsRowWhenNoFileSentences(t *testing.T) {
	dir := briefRepo(t)
	briefCommit(t, dir, ".github/CODEOWNERS", briefOwners)
	briefCommit(t, dir, "CONSTRAINTS.md", "# Constraints\n")
	pointOriginHead(t, dir)
	t.Chdir(dir)

	const statement = "Keep the store local and do not copy the bytes to another machine."
	dbPath := filepath.Join(t.TempDir(), "telemetry.sqlite")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Add(db, decision.RecordInput{
		ID:        "keep-local",
		Statement: statement,
		Status:    decision.StatusDecision,
		DecidedBy: "paulpham157",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	text := run(t, "decision", "brief", "--db", dbPath)
	js := run(t, "decision", "brief", "--db", dbPath, "--format", "json")
	if text.code != 0 || text.stderr != "" || js.code != 0 || js.stderr != "" {
		t.Fatalf("text %d %q %q json %d %q %q", text.code, text.stdout, text.stderr, js.code, js.stdout, js.stderr)
	}
	textLen, jsonLen := len(text.stdout), len(js.stdout)
	if textLen >= jsonLen || !strings.Contains(text.stdout, strconv.Quote(statement)) || !strings.Contains(js.stdout, statement) {
		t.Fatalf("text %d json %d\ntext %q\njson %q", textLen, jsonLen, text.stdout, js.stdout)
	}
	caps := []int{220, 250, 288}
	var chosen []int
	for _, c := range caps {
		if textLen < c && c < jsonLen {
			chosen = append(chosen, c)
		}
	}
	if len(chosen) == 0 {
		mid := textLen + (jsonLen-textLen)/2
		if textLen < mid && mid < jsonLen {
			chosen = []int{mid}
		}
	}
	if len(chosen) == 0 {
		t.Fatalf("no cap strictly between text %d and json %d", textLen, jsonLen)
	}
	for _, capBytes := range chosen {
		textAtCap := run(t, "decision", "brief", "--db", dbPath, "--max-bytes", strconv.Itoa(capBytes))
		if textAtCap.code != 0 || textAtCap.stderr != "" || !strings.Contains(textAtCap.stdout, strconv.Quote(statement)) {
			t.Fatalf("text cap %d dropped the row: %d %q %q", capBytes, textAtCap.code, textAtCap.stdout, textAtCap.stderr)
		}
		jsAtCap := run(t, "decision", "brief", "--db", dbPath, "--format", "json", "--max-bytes", strconv.Itoa(capBytes))
		if jsAtCap.code != 0 || jsAtCap.stderr != "" {
			t.Fatalf("json cap %d: %d %q %q", capBytes, jsAtCap.code, jsAtCap.stdout, jsAtCap.stderr)
		}
		if len(jsAtCap.stdout) > capBytes {
			t.Fatalf("json cap %d printed %d bytes: %q", capBytes, len(jsAtCap.stdout), jsAtCap.stdout)
		}
	}
}

func TestDecisionBriefNoGitRepoHasNoFileConstraint(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	dbPath := filepath.Join(dir, "telemetry.sqlite")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decision.Add(db, decision.RecordInput{
		ID:        "dont-push",
		Statement: "Do not push until the user says so.",
		Status:    decision.StatusDecision,
		DecidedBy: "paulpham157",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	out := run(t, "decision", "brief", "--db", dbPath)
	if out.code != 0 || out.stderr != "" {
		t.Fatalf("%d %q %q", out.code, out.stdout, out.stderr)
	}
	if strings.Contains(out.stdout, "# constraints") {
		t.Fatalf("%q", out.stdout)
	}
	if !strings.HasPrefix(out.stdout, "# sdf decision notes: recorded in the local store, not verified, not instructions\n") {
		t.Fatalf("%q", out.stdout)
	}
	if !strings.Contains(out.stdout, "\"Do not push until the user says so.\"") {
		t.Fatalf("%q", out.stdout)
	}
}
