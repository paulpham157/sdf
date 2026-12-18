package ui_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulpham157/sdf/internal/record"
	"github.com/paulpham157/sdf/internal/ui"
)

// Round-2 council feedback on PR #553: out-of-order responses in app.js.
// The race runner is the page runner plus held fetches and clicks that do
// not wait for a held response, so a later response can finish first.

func raceRunner(t *testing.T) string {
	t.Helper()
	r := pageRunner
	replace := func(old, new string) {
		if !strings.Contains(r, old) {
			t.Fatalf("page runner changed; missing %q", old)
		}
		r = strings.Replace(r, old, new, 1)
	}
	replace("  const window = {", "  const heldGates = [];\n  const holdMatch = [];\n  const window = {")
	replace("      const response = await fetch(new URL(url, base));",
		"      const response = await fetch(new URL(url, base));\n"+
			"      const holdAt = holdMatch.findIndex((m) => String(url).indexOf(m) >= 0);\n"+
			"      if (holdAt >= 0) {\n"+
			"        holdMatch.splice(holdAt, 1);\n"+
			"        await new Promise((resolve) => heldGates.push({ match: String(url), resolve: resolve }));\n"+
			"      }")
	replace("    else if (verb === \"wait\") await new Promise((resolve) => setTimeout(resolve, parseInt(arg, 10)));",
		"    else if (verb === \"wait\") await new Promise((resolve) => setTimeout(resolve, parseInt(arg, 10)));\n"+
			`    else if (verb === "hold") { holdMatch.push(arg); continue; }` + "\n" +
			`    else if (verb === "holdfirst") { continue; }` + "\n" +
			"    else if (verb === \"clickheld\") { dispatch(find(arg), \"click\"); await new Promise((r) => setTimeout(r, 150)); continue; }\n"+
			"    else if (verb === \"hashheld\") {\n"+
			"      location.hash = arg;\n"+
			"      (winListeners.hashchange || []).slice().forEach(function (fn) { fn({ type: \"hashchange\" }); });\n"+
			"      await new Promise((r) => setTimeout(r, 150));\n"+
			"      continue;\n"+
			"    }\n"+
			"    else if (verb === \"release\") {\n"+
			"      const keep = [];\n"+
			"      heldGates.splice(0).forEach(function (g) { if (arg && g.match.indexOf(arg) < 0) keep.push(g); else g.resolve(); });\n"+
			"      heldGates.push.apply(heldGates, keep);\n"+
			"      await new Promise((r) => setTimeout(r, 300));\n"+
			"      continue;\n"+
			"    }")
	replace("  run(window, document, location, fetching, Node, window.addEventListener);\n  await settle();",
		`  flags.split(",").filter(Boolean).forEach(function (item) { if (item.indexOf("holdfirst=") === 0) holdMatch.push(item.slice(10)); });
`+
			"  run(window, document, location, fetching, Node, window.addEventListener);\n  await settle();")
	replace("        if (pending.size !== 0) {", "        if (pending.size > heldGates.length) {")
	return r
}

func runRacePage(t *testing.T, srv *ui.Server, hash, flags string) pageResult {
	t.Helper()
	status, _, html := get(t, srv.URL())
	if status != 200 {
		t.Fatalf("page %d", status)
	}
	_, _, script := get(t, srv.URL()+"app.js")
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(t.TempDir(), "page.cjs")
	if err := os.WriteFile(page, []byte(raceRunner(t)), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, page)
	cmd.Stdin = strings.NewReader(srv.URL() + "\n" + hash + "\n" + flags + "\n" + html + "\n/*SDF_PAGE_SPLIT*/\n" + script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("render: %v\n%s", err, out)
	}
	parts := strings.SplitN(string(out), "\n/*SDF_PAGE_RESULT*/\n", 2)
	res := pageResult{Text: parts[0]}
	if len(parts) == 2 {
		res.Markup = parts[1]
		if markup, _, ok := strings.Cut(res.Markup, "\n/*SDF_PAGE_EXTRA*/\n"); ok {
			res.Markup = markup
		}
	}
	return res
}

func seedRaceSessions(t *testing.T) *ui.Server {
	t.Helper()
	db := openDB(t)
	const total = recallPageSize + 5
	recs := make([]record.Record, 0, total)
	for i := 0; i < total; i++ {
		id := recallSessionID(i)
		tool, name := "claude-code", "claude_code.user_prompt"
		if i < 5 {
			tool, name = "codex", "codex.user_prompt"
		}
		recs = append(recs, record.Record{
			Signal: "logs", ServiceName: record.Str(tool), SessionID: record.Str(id),
			Name: record.Str(name), TimeUnixNano: record.Int64(int64(i+1) * 1_000_000_000),
			Attributes: map[string]any{"prompt": "p"},
			Resource:   map[string]any{},
		})
	}
	if _, err := db.Insert(recs); err != nil {
		t.Fatal(err)
	}
	return startUI(t, db)
}

func pressedAgent(markup string) string {
	idx := strings.Index(markup, "aria-label=\"Filter by agent\"")
	if idx < 0 {
		return ""
	}
	rest := markup[idx:]
	if end := strings.Index(rest, "</div>"); end > 0 {
		rest = rest[:end]
	}
	parts := strings.Split(rest, "<button")
	for _, part := range parts[1:] {
		if strings.Contains(part, "aria-pressed=\"true\"") {
			gt := strings.Index(part, ">")
			close := strings.Index(part, "</button>")
			if gt >= 0 && close > gt {
				return part[gt+1 : close]
			}
		}
	}
	return ""
}

func TestStaleLoadResponseDoesNotOverwriteNewerFilter(t *testing.T) {
	srv := seedRaceSessions(t)
	// Hold the codex snapshot, click codex, then click claude-code, which
	// finishes first. Releasing codex afterwards must not replace the
	// claude-code rows.
	res := runRacePage(t, srv, "#/sessions", "hold=agent=codex,clickheld=~codex,clickheld=~claude-code,release=agent=codex")
	if got := pressedAgent(res.Markup); got != "claude-code" {
		t.Fatalf("active filter %q, want claude-code\n%s", got, res.Text)
	}
	if strings.Contains(res.Text, "of 5.") || strings.Contains(res.Text, recallSessionID(0)) {
		t.Fatalf("stale codex response replaced the claude-code list:\n%s", res.Text)
	}
	if !strings.Contains(res.Text, "of "+strconv.Itoa(recallPageSize)+".") {
		t.Fatalf("claude-code list missing its 20 matching sessions:\n%s", res.Text)
	}
}

func TestDetailSwitchDuringInitialLoadKeepsNewSession(t *testing.T) {
	srv := seedRaceSessions(t)
	first, second := recallSessionID(1), recallSessionID(3)
	// The initial detail request for a page-2 session is held. Before it
	// returns, the hash moves to another page-2 session. The late response
	// must not replace that newer session.
	res := runRacePage(t, srv, "#/sessions/"+first,
		"holdfirst=api/session?id="+first+",hashheld=#/sessions/"+second+",release=api/session?id="+first)
	if strings.Contains(res.Text, "No session with that id.") {
		t.Fatalf("switching to %s while %s was loading lost the session:\n%s", second, first, res.Text)
	}
	if !strings.Contains(res.Markup, ">"+second+"</h2>") {
		t.Fatalf("detail does not show %s:\n%s", second, res.Text)
	}
}
