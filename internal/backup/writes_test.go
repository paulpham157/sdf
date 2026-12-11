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

// writeFuncs are the functions that write, rename, remove or create a file or
// directory, by import path.
var writeFuncs = map[string][]string{
	"os":        {"WriteFile", "Create", "CreateTemp", "OpenFile", "Rename", "Remove", "RemoveAll", "Link", "Symlink", "Truncate", "Chmod", "Chown", "Mkdir", "MkdirAll", "MkdirTemp"},
	"io/ioutil": {"WriteFile", "TempFile", "TempDir"},
}

// gitConfigReads are the git config options that only read, so a
// `git config --global` exec that carries one changes no file.
var gitConfigReads = []string{"--get", "--get-all", "--get-regexp", "--get-urlmatch", "--get-color", "--get-colorbool", "--list", "-l"}

// writeSite is a reference to a write outside internal/backup.
type writeSite struct {
	site string // "path/file.go:Func", or "path/file.go:Var" for a package-level var
	what string // "os.Rename", "git config --global"
	pos  string // "path/file.go:12"
}

// allowed is a site that writes a file the SPEC leaves out of the backup
// journal. site is "dir/", "path/file.go" or "path/file.go:Func".
type allowed struct {
	site   string
	reason string
}

// The SPEC's exclusions from the backup journal.
const (
	exclTelemetryDB = "telemetry database and its lock"
	exclLedger      = "ledger.db"
	exclLogs        = "logs"
	exclPIDFile     = "PID file"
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
	reportWrites(t, moduleWrites(t), writeAllowlist)
}

// reportWrites fails t for every write no allowlist entry covers, and for
// every entry that covers no write.
func reportWrites(t testing.TB, sites []writeSite, allow []allowed) {
	violations, stale := checkWrites(sites, allow)
	for _, v := range violations {
		t.Errorf("%s: %s in %s writes a file outside the backup journal; change user files through internal/backup (Journal.Begin, Run.Write, Run.Remove, Run.External), or, for a file the SPEC excludes, add the site to writeAllowlist with its exclusion", v.pos, v.what, v.site)
	}
	for _, a := range stale {
		t.Errorf("writeAllowlist entry %q (%s) matches no write; remove it", a.site, a.reason)
	}
}

// moduleWrites scans every non-test .go file of the module outside
// internal/backup.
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
			if path != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata" || name == "vendor" || rel == "internal/backup") {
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

// scanWrites lists every reference, called or not, to a function in
// writeFuncs, and every exec of `git config --global` that is not a read.
// A function literal that reaches backup.Run.External, which backs up the
// files first, is skipped (see backedUpArgs).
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
				if isExecCall(call, imports) && isGlobalGitConfigWrite(call) {
					sites = append(sites, writeSite{site: site, what: "git config --global", pos: position(fset, call.Pos())})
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

// backedUpArgs marks the function literals among call's arguments that run
// inside backup.Run.External: those passed to an External method, and those
// passed to a function of the same file that hands that parameter straight
// to an External call. It is nil when there are none.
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

// externalWrappers maps each plain function of the file to the indexes of
// the parameters it passes straight to an External call.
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

// isGlobalGitConfigWrite reports whether the string literals of an exec call
// read config, then --global, with no read-only option. The program is not
// required to be the literal "git", so a resolved git path is caught too.
func isGlobalGitConfigWrite(call *ast.CallExpr) bool {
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
	next := 0
	for _, s := range lits {
		if next < 2 && s == []string{"config", "--global"}[next] {
			next++
		}
		if slices.Contains(gitConfigReads, s) {
			return false
		}
	}
	return next == 2
}

func position(fset *token.FileSet, pos token.Pos) string {
	p := fset.Position(pos)
	return fmt.Sprintf("%s:%d", p.Filename, p.Line)
}

// checkWrites splits sites into the ones no allowlist entry covers, and
// returns the entries that cover no site.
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

// failures stands in for the test and keeps what reportWrites fails with.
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
		"p/git.go:35 p/git.go:notBackedUp git config --global",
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
