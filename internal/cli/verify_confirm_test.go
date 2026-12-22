package cli_test

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// TestVerifyOwnerConfirm is the owner step for ticket 551. Before confirm,
// an active hypothesis is inactive for sdf verify. sdf decision confirm --id
// appends an event for that same id and does not edit the decisions row or
// mint a new id. After that, sdf verify prints decision: active and exits 0
// on a clean tree, which has no green trust line. A hypothesis that was not
// confirmed stays inactive. Confirm does not make a retracted id or a
// superseded id active.
func TestVerifyOwnerConfirm(t *testing.T) {
	repo, db := trustModule(t, 0)
	t.Chdir(repo)
	if out := run(t, "decision", "add", "--db", db, "--id", "open", "--statement", "open", "--status", "hypothesis", "--decided-by", "ada"); out.code != 0 {
		t.Fatalf("add open: %d %s", out.code, out.stderr)
	}
	for _, id := range []string{"guess", "open", "old", "aged"} {
		wantDecisionLine(t, db, id, 1, "inactive")
	}

	rowsBefore := decisionTable(t, db)
	idsBefore := storedDecisionIDs(t, db)
	countBefore := storedRowCount(t, db)

	confirmed := run(t, "decision", "confirm", "--db", db, "--id", "guess")
	if confirmed.code != 0 || confirmed.stdout != "" || confirmed.stderr != "" {
		t.Fatalf("sdf decision confirm --id guess: %d %q %q", confirmed.code, confirmed.stdout, confirmed.stderr)
	}
	if got := decisionTable(t, db); got != rowsBefore {
		t.Fatalf("confirm edited a decisions row in place\nbefore:\n%s\nafter:\n%s", rowsBefore, got)
	}
	if got := storedDecisionIDs(t, db); got != idsBefore {
		t.Fatalf("confirm minted a new id: before %s after %s", idsBefore, got)
	}
	if got := storedRowCount(t, db); got <= countBefore {
		t.Fatalf("confirm did not append an event: %d rows before, %d after", countBefore, got)
	}

	wantDecisionLine(t, db, "guess", 0, "active")
	wantDecisionLine(t, db, "open", 1, "inactive")
	guessStatus, guessEffective, guessN := listedDecision(t, db, "guess")
	if guessN != 1 || guessStatus != "decision" || guessEffective != "active" {
		t.Fatalf("guess after confirm: n=%d status=%s effective=%s", guessN, guessStatus, guessEffective)
	}
	openStatus, openEffective, openN := listedDecision(t, db, "open")
	if openN != 1 || openStatus != "hypothesis" || openEffective != "active" {
		t.Fatalf("unconfirmed open: n=%d status=%s effective=%s", openN, openStatus, openEffective)
	}

	for _, id := range []string{"old", "aged"} {
		_ = run(t, "decision", "confirm", "--db", db, "--id", id)
		wantDecisionLine(t, db, id, 1, "inactive")
	}
	if got := decisionTable(t, db); got != rowsBefore {
		t.Fatalf("confirm edited a decisions row in place\nbefore:\n%s\nafter:\n%s", rowsBefore, got)
	}
	if got := storedDecisionIDs(t, db); got != idsBefore {
		t.Fatalf("confirm minted a new id: before %s after %s", idsBefore, got)
	}
	oldEffective := listedEffective(t, db, "old")
	agedEffective := listedEffective(t, db, "aged")
	if oldEffective != "retracted" || agedEffective != "superseded" {
		t.Fatalf("old %s aged %s", oldEffective, agedEffective)
	}
}

func TestVerifyDocOwnerConfirm(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	body, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "docs", "verify.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	at := strings.Index(text, "sdf decision confirm")
	if at < 0 {
		t.Fatal("docs/verify.md does not say an owner confirm makes that same hypothesis id active for sdf verify")
	}
	start := at - 200
	if start < 0 {
		start = 0
	}
	end := at + len("sdf decision confirm") + 400
	if end > len(text) {
		end = len(text)
	}
	if !regexp.MustCompile(`(?i)owner`).MatchString(text[start:end]) ||
		!regexp.MustCompile(`(?i)same hypothesis id[^\n.]{0,80}active`).MatchString(text) {
		t.Fatal("docs/verify.md does not say an owner confirm makes that same hypothesis id active for sdf verify")
	}
	if !regexp.MustCompile(`(?i)retracted(?: or |, or |, )superseded[^\n.]{0,60}(?:stay|stays) inactive`).MatchString(text) {
		t.Fatal("docs/verify.md does not say a retracted or superseded id stays inactive")
	}
}

func wantDecisionLine(t *testing.T, db, id string, code int, line string) {
	t.Helper()
	got := run(t, "verify", "--decision", id, "--db", db)
	want := "decision: " + line + "\n"
	if got.code != code || got.stdout != want {
		t.Fatalf("verify --decision %s: %d %q %q, want %d %q", id, got.code, got.stdout, got.stderr, code, want)
	}
}

func listedDecision(t *testing.T, db, id string) (status, effective string, n int) {
	t.Helper()
	for _, d := range decisionList(t, db) {
		if d.ID != id {
			continue
		}
		n++
		status, effective = d.Status, d.EffectiveStatus
	}
	return status, effective, n
}

func listedEffective(t *testing.T, db, id string) string {
	t.Helper()
	_, effective, n := listedDecision(t, db, id)
	if n != 1 {
		t.Fatalf("%s listed %d times", id, n)
	}
	return effective
}

func decisionList(t *testing.T, db string) []struct {
	ID              string `json:"id"`
	Status          string `json:"status"`
	EffectiveStatus string `json:"effective_status"`
} {
	t.Helper()
	out := run(t, "decision", "list", "--db", db, "--json")
	if out.code != 0 {
		t.Fatalf("list: %d %s", out.code, out.stderr)
	}
	var doc struct {
		Decisions []struct {
			ID              string `json:"id"`
			Status          string `json:"status"`
			EffectiveStatus string `json:"effective_status"`
		} `json:"decisions"`
	}
	if err := json.Unmarshal([]byte(out.stdout), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Decisions
}

func openQuery(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`PRAGMA query_only = ON`); err != nil {
		t.Fatal(err)
	}
	return db
}

func decisionTable(t *testing.T, path string) string {
	t.Helper()
	db := openQuery(t, path)
	defer db.Close()
	rows, err := db.Query(`
		SELECT id, statement, status, recorded_at,
			ifnull(source, ''), ifnull(decided_by, ''), ifnull(decided_by_source, ''),
			ifnull(alternatives, ''), ifnull(reason, ''), ifnull(category, '')
		FROM decisions
		ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var cols [10]string
		if err := rows.Scan(&cols[0], &cols[1], &cols[2], &cols[3], &cols[4], &cols[5], &cols[6], &cols[7], &cols[8], &cols[9]); err != nil {
			t.Fatal(err)
		}
		b.WriteString(strings.Join(cols[:], "\t"))
		b.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func storedDecisionIDs(t *testing.T, path string) string {
	t.Helper()
	db := openQuery(t, path)
	defer db.Close()
	rows, err := db.Query(`SELECT id FROM decisions ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(ids, " ")
}

func storedRowCount(t *testing.T, path string) int {
	t.Helper()
	db := openQuery(t, path)
	defer db.Close()
	names, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for names.Next() {
		var name string
		if err := names.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if err := names.Err(); err != nil {
		t.Fatal(err)
	}
	names.Close()
	total := 0
	for _, name := range tables {
		if !sqlIdent.MatchString(name) {
			t.Fatalf("table %q", name)
		}
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM "` + name + `"`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		total += n
	}
	return total
}

var sqlIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
