package backup_test

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var writeFuncs = map[string][]string{
	"os":                    {"WriteFile", "Create", "CreateTemp", "OpenFile", "Rename", "Remove", "RemoveAll", "Link", "Symlink", "Truncate", "Chmod", "Chown", "Mkdir", "MkdirAll", "MkdirTemp", "CopyFS", "OpenRoot", "Lchown"},
	"io/ioutil":             {"WriteFile", "TempFile", "TempDir"},
	"syscall":               rawWriteFuncs,
	"golang.org/x/sys/unix": rawWriteFuncs,
}

var rawWriteFuncs = []string{"Open", "Openat", "Creat", "Rename", "Renameat", "Unlink", "Unlinkat", "Rmdir", "Mkdir", "Mkdirat", "Truncate", "Ftruncate", "Chmod", "Fchmod", "Fchmodat", "Chown", "Lchown", "Fchown", "Link", "Symlink"}

var gitConfigScopes = []string{"--global", "--system", "--file", "-f"}

var gitConfigReads = []string{"--get", "--get-all", "--get-regexp", "--get-urlmatch", "--get-color", "--get-colorbool", "--list", "-l"}

type writeSite struct {
	site string
	what string
	pos  string
}

type allowed struct {
	site   string
	reason string
}

const (
	exclTelemetryDB = "telemetry database and its lock"
	exclLedger      = "ledger.db"
	exclLogs        = "logs"
	exclPIDFile     = "PID file and its lock"
	exclStopMarker  = "stop-hook marker and its lock"
	exclTempFiles   = "temp files"
	exclBinary      = "the binary copy ~/.sdf/bin/sdf"
	exclConfigMove  = "the ~/.config/sdf move to ~/.sdf"
	exclRecall      = "recall cache and exports"
	exclDevTools    = "benchmarks and dev tools"
)

var writeAllowlist = []allowed{
	{"bench/", exclDevTools},
	{"internal/cli/daemon.go:stagePIDFile", exclPIDFile},
	{"internal/cli/daemon.go:writePIDFile", exclPIDFile},
	{"internal/cli/daemon.go:removePIDFile", exclPIDFile},
	{"internal/cli/daemon_unix.go:claimPIDFile", exclPIDFile},
	{"internal/cli/daemon_unix.go:lockDaemonSlot", exclPIDFile},
	{"internal/cli/daemon_windows.go:claimPIDFile", exclPIDFile},
	{"internal/cli/daemon_windows.go:lockDaemonSlot", exclPIDFile},
	{"internal/cli/hook_spool.go", "the spool under ~/.sdf/spool holds a redacted payload when the receiver is down and is not a file sdf rollback restores"},
	{"internal/cli/install.go:copyBinary", exclBinary},
	{"internal/cli/stopmark.go:markStopReminded", exclStopMarker},
	{"internal/cli/stopmark.go:stopLock", exclStopMarker},
	{"internal/cli/verify.go:cmdVerify", exclTempFiles},
	{"internal/cli/verify.go:writeTempFile", exclTempFiles},
	{"internal/dbfile/dbfile.go:Create", exclTelemetryDB + "; " + exclLedger},
	{"internal/dbfile/dbfile.go:chmod", exclTelemetryDB + "; " + exclLedger},
	{"internal/decision/recall/recall.go:runOne", exclTempFiles},
	{"internal/decision/recall/corpus/export.go:WriteDir", exclRecall},
	{"internal/decision/recall/corpus/export.go:writePrivate", exclRecall},
	{"internal/decision/recall/corpus/propose.go:OpenCache", exclRecall},
	{"internal/decision/recall/corpus/propose.go:Cache.Put", exclRecall},
	{"internal/decision/recall/judge/cache.go:OpenCache", exclRecall},
	{"internal/decision/recall/judge/cache.go:Cache.Put", exclRecall},
	{"internal/decision/recall/live/judge_live.go:writeSavedCase", exclRecall},
	{"internal/decision/recall/live/runner.go:openRunLog", exclRecall},
	{"internal/decision/recall/live/runner.go:Run", exclTempFiles},
	{"internal/decision/recall/live/runner.go:runOnce", exclTempFiles},
	{"internal/decision/recall/live/runner.go:resolveSDF", exclTempFiles},
	{"internal/decision/recall/live/runner.go:isolatedHome", exclTempFiles},
	{"internal/decision/recall/live/runner.go:installCLI", exclTempFiles},
	{"internal/decision/recall/live/adapters.go:writeJSON", exclTempFiles},
	{"internal/decision/recall/live/adapters.go:writePrivate", exclTempFiles},
	{"internal/decision/recall/live/skill.go:copyTree", exclTempFiles},
	{"internal/decision/recall/live/skill.go:copyFile", exclTempFiles},
	{"internal/rotatelog/rotate.go:Writer.open", exclLogs},
	{"internal/rotatelog/rotate.go:Writer.rotateLocked", exclLogs},
	{"internal/sdfhome/home.go:EnsureLayout", "the ~/.sdf directories that hold " + exclBinary + ", " + exclLogs + " and the " + exclTelemetryDB},
	{"internal/sdfhome/home.go:MigrateLegacy", exclConfigMove},
	{"internal/sdfhome/home.go:copyDir", exclConfigMove},
	{"internal/sdfhome/home.go:copyFile", exclConfigMove},
	{"internal/setup/jsonfile.go:checkWritable", "no write: opens an existing file write-only to test permission, then closes it"},
	{"internal/setup/writecheck.go:probeDir", exclTempFiles},
	{"internal/store/lock.go:takeLock", exclTelemetryDB},
}

func TestWritesGoThroughBackup(t *testing.T) {
	var sites []writeSite
	for _, s := range moduleWrites(t) {
		if !secretWriteSite(s.site) && !forwardSpoolSite(s.site) {
			sites = append(sites, s)
		}
	}
	reportWrites(t, sites, writeAllowlist)
}

// forwardSpoolSite reports a site outside hook_spool.go that keeps the
// forwarder's spool or daemon state. Like the hook spool and the PID
// file, those are not files sdf rollback restores.
func forwardSpoolSite(site string) bool {
	file, fn, _ := strings.Cut(site, ":")
	if file == hookSpoolAllowlistSite {
		return false
	}
	file, fn = strings.ToLower(file), strings.ToLower(fn)
	if strings.Contains(file, "spool") || strings.Contains(fn, "spool") {
		return true
	}
	return (strings.Contains(file, "forward") || strings.Contains(fn, "forward")) &&
		(strings.Contains(fn, "state") || strings.Contains(fn, "status") || strings.Contains(fn, "lock"))
}

// secretWriteSite reports a site that writes the sdf-server token pepper.
// A secret must not be copied into the backup journal, so a function whose
// name mentions the pepper may write directly.
func secretWriteSite(site string) bool {
	_, fn, _ := strings.Cut(site, ":")
	return strings.Contains(strings.ToLower(fn), "pepper")
}

func reportWrites(t testing.TB, sites []writeSite, allow []allowed) {
	violations, stale := checkWrites(sites, allow)
	for _, v := range violations {
		t.Errorf("%s: %s in %s writes a file outside the backup journal; change user files through internal/backup (Journal.Begin, Run.Write, Run.Remove, Run.External), or, for a file the SPEC excludes, add the site to writeAllowlist with its exclusion", v.pos, v.what, v.site)
	}
	for _, a := range stale {
		t.Errorf("writeAllowlist entry %q (%s) matches no write; remove it", a.site, a.reason)
	}
}

func TestJournalCodeNeverDefers(t *testing.T) {
	dir := filepath.Join(moduleRoot(t), "internal", "backup")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, ent := range entries {
		name := ent.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if d, ok := n.(*ast.DeferStmt); ok {
				t.Errorf("%s: defer in the journal code; the crash tests kill sdf with a panic at a rename, and a deferred call would run where a dead process runs nothing", fset.Position(d.Pos()))
			}
			return true
		})
	}
}

func moduleWrites(t *testing.T) []writeSite {
	t.Helper()
	root := moduleRoot(t)
	var sites []writeSite
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))
		if d.IsDir() {
			name := d.Name()
			if path != root && (strings.HasPrefix(name, ".") || name == "testdata" || name == "vendor" || rel == "internal/backup") {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(path, "go.mod")); path != root && err == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		found, err := scanWrites(rel, src)
		if err != nil {
			return err
		}
		sites = append(sites, found...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return sites
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		} else if !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test directory")
		}
		dir = parent
	}
}

func scanWrites(rel string, src []byte) ([]writeSite, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, rel, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	imports := map[string]string{}
	var sites []writeSite
	for _, spec := range file.Imports {
		path, _ := strconv.Unquote(spec.Path.Value)
		name := path[strings.LastIndex(path, "/")+1:]
		if spec.Name != nil {
			name = spec.Name.Name
		}
		if name == "." && (writeFuncs[path] != nil || path == "os/exec") {
			sites = append(sites, writeSite{site: rel, what: "dot import of " + path, pos: position(fset, spec.Pos())})
		}
		imports[name] = path
	}
	wrappers := externalWrappers(file)
	for _, decl := range file.Decls {
		scope := declName(decl)
		site := rel
		if scope != "" {
			site += ":" + scope
		}
		var visit func(ast.Node) bool
		visit = func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if scope := sharedGitConfigWrite(call); scope != "" && isExecCall(call, imports) {
					sites = append(sites, writeSite{site: site, what: "git config " + scope, pos: position(fset, call.Pos())})
				}
				if backedUp := backedUpArgs(call, wrappers); backedUp != nil {
					ast.Inspect(call.Fun, visit)
					for i, arg := range call.Args {
						if !backedUp[i] {
							ast.Inspect(arg, visit)
						}
					}
					return false
				}
			}
			return visitWrite(n, imports, fset, site, &sites)
		}
		ast.Inspect(decl, visit)
	}
	return sites, nil
}

func backedUpArgs(call *ast.CallExpr, wrappers map[string][]int) []bool {
	var params []int
	switch fun := call.Fun.(type) {
	case *ast.SelectorExpr:
		if fun.Sel.Name == "External" {
			for i := range call.Args {
				params = append(params, i)
			}
		}
	case *ast.Ident:
		params = wrappers[fun.Name]
	}
	var backedUp []bool
	for _, i := range params {
		if i >= len(call.Args) {
			continue
		}
		if _, ok := call.Args[i].(*ast.FuncLit); ok {
			if backedUp == nil {
				backedUp = make([]bool, len(call.Args))
			}
			backedUp[i] = true
		}
	}
	return backedUp
}

func externalWrappers(file *ast.File) map[string][]int {
	wrappers := map[string][]int{}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Body == nil {
			continue
		}
		var params []string
		for _, field := range fn.Type.Params.List {
			for _, name := range field.Names {
				params = append(params, name.Name)
			}
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || !isExternalCall(call) {
				return true
			}
			for _, arg := range call.Args {
				if id, ok := arg.(*ast.Ident); ok {
					if i := slices.Index(params, id.Name); i >= 0 {
						wrappers[fn.Name.Name] = append(wrappers[fn.Name.Name], i)
					}
				}
			}
			return true
		})
	}
	return wrappers
}

func visitWrite(n ast.Node, imports map[string]string, fset *token.FileSet, site string, sites *[]writeSite) bool {
	sel, ok := n.(*ast.SelectorExpr)
	if !ok {
		return true
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return true
	}
	path := imports[pkg.Name]
	if slices.Contains(writeFuncs[path], sel.Sel.Name) {
		*sites = append(*sites, writeSite{site: site, what: path + "." + sel.Sel.Name, pos: position(fset, sel.Pos())})
	}
	return true
}

func declName(decl ast.Decl) string {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		if d.Recv == nil || len(d.Recv.List) == 0 {
			return d.Name.Name
		}
		recv := d.Recv.List[0].Type
		for {
			switch r := recv.(type) {
			case *ast.StarExpr:
				recv = r.X
				continue
			case *ast.IndexExpr:
				recv = r.X
				continue
			case *ast.IndexListExpr:
				recv = r.X
				continue
			case *ast.Ident:
				return r.Name + "." + d.Name.Name
			}
			return d.Name.Name
		}
	case *ast.GenDecl:
		for _, spec := range d.Specs {
			if vs, ok := spec.(*ast.ValueSpec); ok && len(vs.Names) > 0 {
				return vs.Names[0].Name
			}
		}
	}
	return ""
}

func isExternalCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "External"
}

func isExecCall(call *ast.CallExpr, imports map[string]string) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && imports[pkg.Name] == "os/exec" && (sel.Sel.Name == "Command" || sel.Sel.Name == "CommandContext")
}

func sharedGitConfigWrite(call *ast.CallExpr) (scope string) {
	var lits []string
	for _, arg := range call.Args {
		ast.Inspect(arg, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if s, err := strconv.Unquote(lit.Value); err == nil {
					lits = append(lits, s)
				}
			}
			return true
		})
	}
	config := false
	for _, s := range lits {
		switch {
		case slices.Contains(gitConfigReads, s):
			return ""
		case s == "config":
			config = true
		case config && scope == "" && slices.Contains(gitConfigScopes, s):
			scope = s
		}
	}
	return scope
}

func position(fset *token.FileSet, pos token.Pos) string {
	p := fset.Position(pos)
	return fmt.Sprintf("%s:%d", p.Filename, p.Line)
}

func checkWrites(sites []writeSite, allow []allowed) (violations []writeSite, stale []allowed) {
	used := make([]bool, len(allow))
	for _, s := range sites {
		ok := false
		for i, a := range allow {
			if covers(a.site, s.site) {
				used[i], ok = true, true
			}
		}
		if !ok {
			violations = append(violations, s)
		}
	}
	for i, a := range allow {
		if !used[i] {
			stale = append(stale, a)
		}
	}
	return violations, stale
}

func covers(entry, site string) bool {
	if strings.HasSuffix(entry, "/") {
		return strings.HasPrefix(site, entry)
	}
	file, _, _ := strings.Cut(site, ":")
	return entry == site || entry == file
}

type failures struct {
	testing.TB
	msgs []string
}

func (f *failures) Errorf(format string, args ...any) {
	f.msgs = append(f.msgs, fmt.Sprintf(format, args...))
}

func scanSources(t *testing.T, files map[string]string) []writeSite {
	t.Helper()
	var sites []writeSite
	for _, name := range slices.Sorted(maps.Keys(files)) {
		found, err := scanWrites(name, []byte(files[name]))
		if err != nil {
			t.Fatal(err)
		}
		sites = append(sites, found...)
	}
	return sites
}

func TestWriteScannerFlagsCallsValuesAliasesAndGlobalGitConfig(t *testing.T) {
	sites := scanSources(t, map[string]string{
		"p/call.go": `package p

import "os"

func save() error { return os.WriteFile("f", nil, 0o600) }

func load() ([]byte, error) { return os.ReadFile("f") }
`,
		"p/value.go": `package p

import "os"

var move = os.Rename
`,
		"p/alias.go": `package p

import fs "os"

func drop() error { return fs.Remove("f") }
`,
		"p/dot.go": `package p

import . "os"

func drop2() error { return Remove("f") }
`,
		"p/git.go": `package p

import (
	"os/exec"

	"example.com/backup"
)

func set() error { return exec.Command("git", "config", "--global", "init.templateDir", "d").Run() }

func unset(git string) error { return exec.Command(git, "config", "--global", "--unset", "init.templateDir").Run() }

func get() ([]byte, error) { return exec.Command("git", "config", "--global", "--get", "init.templateDir").Output() }

func local() error { return exec.Command("git", "config", "core.hooksPath", "h").Run() }

func other() error { return exec.Command("git", "config", "--file", "/h/.gitconfig", "user.name", "n").Run() }

func wrapped(run *backup.Run) error {
	return run.External([]string{"/h/.gitconfig"}, func() error {
		return exec.Command("git", "config", "--global", "init.templateDir", "d").Run()
	})
}

func viaHelper(run *backup.Run) error {
	return gitConfigRun(run, func() error {
		return exec.Command("git", "config", "--global", "--unset", "init.templateDir").Run()
	})
}

func gitConfigRun(run *backup.Run, fn func() error) error {
	return run.External([]string{"/h/.gitconfig"}, fn)
}

func notBackedUp() error {
	return later(func() error {
		return exec.Command("git", "config", "--global", "init.templateDir", "d").Run()
	})
}
`,
	})
	var got []string
	for _, s := range sites {
		got = append(got, s.pos+" "+s.site+" "+s.what)
	}
	want := []string{
		"p/alias.go:5 p/alias.go:drop os.Remove",
		"p/call.go:5 p/call.go:save os.WriteFile",
		"p/dot.go:3 p/dot.go dot import of os",
		"p/git.go:9 p/git.go:set git config --global",
		"p/git.go:11 p/git.go:unset git config --global",
		"p/git.go:17 p/git.go:other git config --file",
		"p/git.go:37 p/git.go:notBackedUp git config --global",
		"p/value.go:5 p/value.go:move os.Rename",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("scan found\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	f := &failures{TB: t}
	reportWrites(f, sites, nil)
	if len(f.msgs) != len(want) {
		t.Fatalf("reportWrites failed %d times, want %d: %q", len(f.msgs), len(want), f.msgs)
	}
	for _, msg := range f.msgs {
		if !strings.Contains(msg, "outside the backup journal") || !strings.Contains(msg, "internal/backup") {
			t.Fatalf("failure does not point at internal/backup: %s", msg)
		}
	}
}

func TestWriteScannerFlagsRawSyscallsAndWholeTreeWrites(t *testing.T) {
	sites := scanSources(t, map[string]string{
		"p/raw.go": `package p

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func unlink() error { return syscall.Unlink("f") }

func open() (int, error) { return unix.Open("f", unix.O_WRONLY, 0o600) }

func tree() error { return os.CopyFS("d", os.DirFS("s")) }

func root() (*os.Root, error) { return os.OpenRoot("d") }

func owner() error { return os.Lchown("f", 0, 0) }

func pid() int { return syscall.Getpid() }
`,
	})
	var got []string
	for _, s := range sites {
		got = append(got, s.site+" "+s.what)
	}
	want := []string{
		"p/raw.go:unlink syscall.Unlink",
		"p/raw.go:open golang.org/x/sys/unix.Open",
		"p/raw.go:tree os.CopyFS",
		"p/raw.go:root os.OpenRoot",
		"p/raw.go:owner os.Lchown",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("scan found\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestWriteScannerFailsOnAStaleAllowlistEntry(t *testing.T) {
	sites := scanSources(t, map[string]string{
		"p/pid.go": `package p

import "os"

func writePID() error { return os.WriteFile("sdf.pid", nil, 0o600) }

func writeConfig() error { return os.WriteFile("serve.json", nil, 0o600) }
`,
		"tools/x/main.go": `package main

import "os"

func main() { _ = os.Remove("out") }
`,
	})
	allow := []allowed{
		{"p/pid.go:writePID", exclPIDFile},
		{"tools/", exclDevTools},
		{"p/pid.go:removePID", exclPIDFile},
	}
	f := &failures{TB: t}
	reportWrites(f, sites, allow)
	if len(f.msgs) != 2 {
		t.Fatalf("reportWrites failed with %q, want the unlisted write and the stale entry", f.msgs)
	}
	if !strings.Contains(f.msgs[0], "p/pid.go:writeConfig") || !strings.Contains(f.msgs[0], "internal/backup") {
		t.Fatalf("first failure %q, want writeConfig", f.msgs[0])
	}
	if !strings.Contains(f.msgs[1], `"p/pid.go:removePID"`) || !strings.Contains(f.msgs[1], "matches no write") {
		t.Fatalf("second failure %q, want the stale entry", f.msgs[1])
	}
}

// hookSpoolAllowlistSite is the whole-file allowlist row for the spool.
// covers treats a path with no function name as the whole file, so this
// is the site string, not a function.
const hookSpoolAllowlistSite = "internal/cli/hook_spool.go"

const hookSpoolAllowlistReason = "the spool under ~/.sdf/spool holds a redacted payload when the receiver is down and is not a file sdf rollback restores"

// TestHookSpoolAllowlistRowIsLoadBearing fails when the hook_spool.go
// row is dropped from writeAllowlist. A previous slice scored a lone
// allowlist line green because removing the row still left go test
// passing. This test is the failure that removal must cause.
func TestHookSpoolAllowlistRowIsLoadBearing(t *testing.T) {
	found := false
	for _, a := range writeAllowlist {
		if a.site == hookSpoolAllowlistSite && a.reason == hookSpoolAllowlistReason {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("writeAllowlist is missing {%q, %q}", hookSpoolAllowlistSite, hookSpoolAllowlistReason)
	}
	if strings.Contains(hookSpoolAllowlistSite, ":") {
		t.Fatal("the spool row names a function; covers would not treat it as the whole file")
	}

	// A write in that file is covered only while the row is present.
	// Dropping the row makes that write a violation.
	sites := scanSources(t, map[string]string{
		hookSpoolAllowlistSite: "package cli\n\nimport \"os\"\n\nfunc appendSpool(dir, name string, body []byte) error {\n\treturn os.WriteFile(dir+\"/\"+name, body, 0o600)\n}\n",
	})
	if len(sites) == 0 {
		t.Fatal("scanner found no write in the spool file")
	}
	f := &failures{TB: t}
	reportWrites(f, sites, writeAllowlist)
	for _, msg := range f.msgs {
		if strings.Contains(msg, hookSpoolAllowlistSite) {
			t.Fatalf("row is present and a write in %s is still reported: %s", hookSpoolAllowlistSite, msg)
		}
	}
	var dropped []allowed
	for _, a := range writeAllowlist {
		if a.site == hookSpoolAllowlistSite {
			continue
		}
		dropped = append(dropped, a)
	}
	f = &failures{TB: t}
	reportWrites(f, sites, dropped)
	named := false
	for _, msg := range f.msgs {
		if strings.Contains(msg, hookSpoolAllowlistSite) && strings.Contains(msg, "outside the backup journal") {
			named = true
		}
	}
	if !named {
		t.Fatalf("removing the row did not fail the spool write: %q", f.msgs)
	}
}
