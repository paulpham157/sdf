package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/paulpham157/sdf/internal/decision"
)

const verifyUsage = `usage: sdf verify --decision ID [--db PATH]

Checks the working tree. --decision is a decision id in the same store
sdf decision reads. The default database is ~/.sdf/data/sdf-telemetry.sqlite,
the same file sdf serve writes. SDF_DB or --db PATH selects another file.
An existing sdf-telemetry.sqlite in the current directory is used when
neither is set. The read does not create the file and does not start the
daemon.

Prints decision: active, decision: missing, or decision: inactive, then
one trust line per changed path. Paths are relative to the repository
root and are the same from any subdirectory. A path is Go-quoted when it
contains a control character or ": ".

A production Go file is scored through a temporary overlay. Working files
are not modified. A tracked file is faulted by removing added lines. A
new file is faulted by removing the whole file, leaving its package
clause. Red means the package passed, and a test failed after the fault.
Green means the tests exited 0 after the fault, including when the
working tree already failed. Unscored means the path is not a production
Go file, is a symlink, resolves outside the repository, adds no lines,
the package failed both before and after the fault, the fault did not
yield a test result, or build constraints exclude the file on the
platform this command runs on.

A package whose only changed Go files are _test.go files is scored on
the tests. When the working tree passes and restoring those files to
HEAD makes go test fail, each restored file is green. A new untracked
test file is omitted from that copy. When the restored copy still
passes, each of those files is unscored. A package that also changes a
production Go file keeps the production score, and its test files stay
unscored.

Exit 0 when the decision is active and no trust line is green. Exit 1
otherwise, including when the command is interrupted. Exit 2 is a usage
error. This command does not run git push and does not change git hooks.

sdf verify SHA --task ID is rejected. That form no longer runs a task.
`

// goTestWaitDelay bounds how long a go test process may hold its pipes
// after the run context is canceled.
const goTestWaitDelay = 2 * time.Second

// flagValue handles "--name VALUE" and "--name=VALUE". It reports whether
// arg was this flag, and fails when the value is missing.
func flagValue(name string, i *int, args []string) (string, bool, error) {
	arg := args[*i]
	if arg == name {
		v, ok := take(i, args)
		if !ok {
			return "", true, fmt.Errorf("%s requires a value", name)
		}
		return v, true, nil
	}
	if strings.HasPrefix(arg, name+"=") {
		return strings.TrimPrefix(arg, name+"="), true, nil
	}
	return "", false, nil
}

func cmdVerify(args []string, stdout, stderr io.Writer) int {
	const prefix = "sdf verify"
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var id, dbPath string
	dbSet := false
	sawDecision := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--help", "-h":
			fmt.Fprint(stdout, verifyUsage)
			return 0
		}
		if name, ok := dashedName(arg); ok && oldVerifyName(name) {
			fmt.Fprintf(stderr, "%s: this command checks the working tree; pass --decision ID\n", prefix)
			return 2
		}
		if v, ok, err := flagValue("--decision", &i, args); ok {
			if err != nil || v == "" {
				fmt.Fprintf(stderr, "%s: --decision requires a value\n", prefix)
				return 2
			}
			id, sawDecision = v, true
			continue
		}
		if v, ok, err := flagValue("--db", &i, args); ok {
			if err != nil || v == "" {
				fmt.Fprintf(stderr, "%s: --db requires a value\n", prefix)
				return 2
			}
			dbPath, dbSet = v, true
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			fmt.Fprintf(stderr, "%s: this command checks the working tree; pass --decision ID\n", prefix)
			return 2
		}
		unrecognizedArgs(stderr, arg)
		return 2
	}
	if !dbSet {
		dbPath = implicitStorePath()
	}

	// List the changed paths before the decision store is opened: opening it
	// can create -wal and -shm files that would otherwise be listed too.
	root, err := gitRoot()
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", prefix, displayErr(err))
		return 1
	}
	paths, err := changedPaths(root)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", prefix, displayErr(err))
		return 1
	}

	line := "missing"
	if sawDecision {
		var err error
		line, err = decisionLine(dbPath, id)
		if err != nil {
			fmt.Fprintf(stderr, "%s: %s\n", prefix, displayErr(err))
			return 1
		}
	}

	tmp, err := os.MkdirTemp("", "sdf-verify-")
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", prefix, displayErr(err))
		return 1
	}
	defer os.RemoveAll(tmp)

	fmt.Fprintf(stdout, "decision: %s\n", line)
	if ctx.Err() != nil {
		fmt.Fprintf(stderr, "%s: interrupted\n", prefix)
		return 1
	}
	exit := 0
	if line != "active" {
		exit = 1
	}
	baseline := map[string]bool{}
	flipped := map[string]string{}
	for relDir, tests := range testFlipPackages(paths) {
		if ctx.Err() != nil {
			fmt.Fprintf(stderr, "%s: interrupted\n", prefix)
			return 1
		}
		dir, ok := packageDir(root, relDir)
		if !ok {
			continue
		}
		scores, interrupted, err := scoreTestFlip(ctx, root, tmp, dir, tests)
		if interrupted || ctx.Err() != nil {
			fmt.Fprintf(stderr, "%s: interrupted\n", prefix)
			return 1
		}
		if err != nil {
			fmt.Fprintf(stderr, "%s: %s\n", prefix, displayErr(err))
			return 1
		}
		for path, trust := range scores {
			flipped[path] = trust
		}
	}
	for _, path := range paths {
		if ctx.Err() != nil {
			fmt.Fprintf(stderr, "%s: interrupted\n", prefix)
			return 1
		}
		trust, ok := flipped[path]
		var interrupted bool
		var err error
		if !ok {
			trust, interrupted, err = scorePath(ctx, root, tmp, baseline, path)
		}
		if interrupted || ctx.Err() != nil {
			fmt.Fprintf(stderr, "%s: interrupted\n", prefix)
			return 1
		}
		if err != nil {
			fmt.Fprintf(stderr, "%s: %s\n", prefix, displayErr(err))
			return 1
		}
		fmt.Fprintf(stdout, "trust: %s: %s\n", formatTrustPath(path), trust)
		if trust == "green" {
			exit = 1
		}
	}
	return exit
}

// testFlipPackages groups changed _test.go paths by their slash-relative
// directory when that directory has no changed production .go file.
// Any changed non-test .go path blocks the group, including a deletion.
func testFlipPackages(paths []string) map[string][]string {
	type group struct {
		tests      []string
		production bool
	}
	byDir := map[string]*group{}
	var order []string
	for _, path := range paths {
		if !strings.HasSuffix(path, ".go") {
			continue
		}
		cleaned, ok := safeRel(path)
		if !ok {
			continue
		}
		dir := filepath.ToSlash(filepath.Dir(cleaned))
		if dir == "." {
			dir = ""
		}
		g := byDir[dir]
		if g == nil {
			g = &group{}
			byDir[dir] = g
			order = append(order, dir)
		}
		if strings.HasSuffix(path, "_test.go") {
			g.tests = append(g.tests, path)
			continue
		}
		g.production = true
	}
	out := map[string][]string{}
	for _, dir := range order {
		g := byDir[dir]
		if !g.production && len(g.tests) > 0 {
			out[dir] = g.tests
		}
	}
	return out
}

func packageDir(root, relDir string) (string, bool) {
	abs := root
	if relDir != "" {
		abs = filepath.Join(root, filepath.FromSlash(relDir))
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil || !withinRoot(root, resolved) {
		return "", false
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", false
	}
	return resolved, true
}

// scoreTestFlip restores every changed test in one package on a temporary
// overlay. Working files stay as they are. A new test is omitted. Green
// means the working tree passed and the restored copy failed. Unscored
// means the working tree already failed, or the restored copy still passed.
func scoreTestFlip(ctx context.Context, root, tmp, dir string, tests []string) (map[string]string, bool, error) {
	scores := map[string]string{}
	for _, path := range tests {
		scores[path] = "unscored"
	}
	if ctx.Err() != nil {
		return nil, true, nil
	}
	passed, _, interrupted := runGoTest(ctx, dir, "")
	if interrupted {
		return nil, true, nil
	}
	if !passed {
		return scores, false, nil
	}
	replace := map[string]string{}
	for _, path := range tests {
		cleaned, ok := safeRel(path)
		if !ok {
			continue
		}
		abs := filepath.Join(root, cleaned)
		resolved, err := filepath.EvalSymlinks(abs)
		if err != nil || !withinRoot(root, resolved) {
			continue
		}
		info, err := os.Lstat(abs)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if trackedInHEAD(root, path) {
			head, err := gitCmd(root, "show", "HEAD:"+filepath.ToSlash(path))
			if err != nil {
				continue
			}
			name, err := writeTempFile(tmp, head)
			if err != nil {
				return nil, false, err
			}
			replace[resolved] = name
			continue
		}
		replace[resolved] = ""
	}
	if len(replace) == 0 {
		return scores, false, nil
	}
	overlay, err := writeOverlayMap(tmp, replace)
	if err != nil {
		return nil, false, err
	}
	exitOK, _, interrupted := runGoTest(ctx, dir, overlay)
	if interrupted {
		return nil, true, nil
	}
	if exitOK {
		return scores, false, nil
	}
	for path := range scores {
		cleaned, ok := safeRel(path)
		if !ok {
			continue
		}
		resolved, err := filepath.EvalSymlinks(filepath.Join(root, cleaned))
		if err != nil {
			continue
		}
		if _, ok := replace[resolved]; ok {
			scores[path] = "green"
		}
	}
	return scores, false, nil
}

func dashedName(arg string) (string, bool) {
	if !strings.HasPrefix(arg, "-") {
		return "", false
	}
	name := arg
	if eq := strings.IndexByte(name, '='); eq >= 0 {
		name = name[:eq]
	}
	return name, true
}

func oldVerifyName(name string) bool {
	switch name {
	case "--task", "--task-ref", "--task-hash", "--repo", "--data-dir", "--no-data-dir",
		"--ledger", "--out", "--artifacts", "--work-dir", "--path", "--go-cache",
		"--go-mod-cache", "--expect-prefix", "--allow-unisolated", "--allow-network",
		"--writable-checkout", "--allow-tamper-capable", "--allow-no-change", "--keep":
		return true
	default:
		return false
	}
}

func decisionLine(dbPath, id string) (string, error) {
	db, err := openReadOnly(dbPath)
	if err != nil {
		return "", err
	}
	defer db.Close()
	g, err := decision.Load(db)
	if err != nil {
		return "", err
	}
	for _, d := range g.Decisions {
		if d.ID != id {
			continue
		}
		if d.Status == decision.StatusDecision && d.EffectiveStatus == decision.EffectiveActive {
			return "active", nil
		}
		return "inactive", nil
	}
	return "missing", nil
}

func gitRoot() (string, error) {
	out, err := gitCmd("", "rev-parse", "--show-toplevel")
	if err != nil {
		return "", errors.New("not a git work tree")
	}
	root := strings.TrimSpace(string(out))
	if root == "" {
		return "", errors.New("not a git work tree")
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	return filepath.Clean(resolved), nil
}

func changedPaths(root string) ([]string, error) {
	seen := map[string]bool{}
	var paths []string
	add := func(list []string) {
		for _, p := range list {
			p = filepath.ToSlash(p)
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			paths = append(paths, p)
		}
	}
	out, err := gitCmd(root, "diff", "-z", "--name-only", "--no-renames", "HEAD")
	if err != nil {
		return nil, err
	}
	add(splitNUL(out))
	out, err = gitCmd(root, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	add(splitNUL(out))
	sort.Strings(paths)
	return paths, nil
}

func gitCmd(root string, args ...string) ([]byte, error) {
	return runGit(root, disabledFilters(root), withDiffSafety(args)...)
}

func runGit(root string, config []string, args ...string) ([]byte, error) {
	argv := make([]string, 0, len(config)+len(args)+5)
	argv = append(argv, "-c", "core.fsmonitor=false", "-c", "core.hooksPath="+os.DevNull)
	argv = append(argv, config...)
	if root != "" {
		argv = append(argv, "-C", root)
	}
	argv = append(argv, args...)
	cmd := exec.Command("git", argv...)
	cmd.Env = gitEnv()
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("%s", strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, err
	}
	return out, nil
}

func gitEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env)+4)
	for _, kv := range env {
		if strings.HasPrefix(kv, "GIT_") || strings.HasPrefix(kv, "LC_ALL=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out,
		"LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
	)
}

func withDiffSafety(args []string) []string {
	if len(args) == 0 || args[0] != "diff" {
		return args
	}
	out := make([]string, 0, len(args)+2)
	out = append(out, "diff", "--no-ext-diff", "--no-textconv")
	return append(out, args[1:]...)
}

func disabledFilters(root string) []string {
	out, err := runGit(root, nil, "config", "--get-regexp", "^filter\\.")
	if err != nil || len(bytes.TrimSpace(out)) == 0 {
		return nil
	}
	var args []string
	seen := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		key, _, _ := strings.Cut(line, " ")
		key = strings.TrimSpace(key)
		if key == "" || seen[key] {
			continue
		}
		if !strings.HasSuffix(key, ".clean") && !strings.HasSuffix(key, ".smudge") && !strings.HasSuffix(key, ".process") {
			continue
		}
		seen[key] = true
		args = append(args, "-c", key+"=")
	}
	return args
}

func splitNUL(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	parts := bytes.Split(b, []byte{0})
	var out []string
	for _, p := range parts {
		if len(p) > 0 {
			out = append(out, string(p))
		}
	}
	return out
}

// formatTrustPath quotes a path when Go quoting would escape it, or when
// the raw path contains ": " and could be read as another trust field.
func formatTrustPath(path string) string {
	quoted := strconv.Quote(path)
	if quoted != "\""+path+"\"" || strings.Contains(path, ": ") {
		return quoted
	}
	return path
}

func scorePath(ctx context.Context, root, tmp string, baseline map[string]bool, rel string) (string, bool, error) {
	if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
		return "unscored", false, nil
	}
	cleaned, ok := safeRel(rel)
	if !ok {
		return "unscored", false, nil
	}
	abs := filepath.Join(root, cleaned)
	info, err := os.Lstat(abs)
	if err != nil || !info.Mode().IsRegular() {
		return "unscored", false, nil
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil || !withinRoot(root, resolved) {
		return "unscored", false, nil
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil || !withinRoot(root, parent) || !withinRoot(root, filepath.Dir(resolved)) {
		return "unscored", false, nil
	}
	built, interrupted, known := fileInBuild(ctx, parent, resolved)
	if interrupted {
		return "", true, nil
	}
	if known && !built {
		return "unscored", false, nil
	}

	var fault []byte
	if trackedInHEAD(root, rel) {
		diff, err := gitCmd(root, "diff", "-U0", "--no-color", "--no-renames", "HEAD", "--", rel)
		if err != nil || bytes.Contains(diff, []byte("Binary files")) {
			return "unscored", false, nil
		}
		drop := addedLineNumbers(diff)
		if len(drop) == 0 {
			return "unscored", false, nil
		}
		orig, err := os.ReadFile(resolved)
		if err != nil {
			return "unscored", false, nil
		}
		fault = withoutLines(orig, drop)
	} else {
		fault, ok = packageStub(resolved)
		if !ok {
			return "unscored", false, nil
		}
	}

	dir := filepath.Dir(resolved)
	passed, interrupted := baselinePassed(ctx, baseline, dir)
	if interrupted {
		return "", true, nil
	}
	overlay, err := writeOverlay(tmp, resolved, fault)
	if err != nil {
		return "", false, err
	}
	exitOK, out, interrupted := runGoTest(ctx, dir, overlay)
	if interrupted {
		return "", true, nil
	}
	if exitOK {
		return "green", false, nil
	}
	if passed && failedTest(out) {
		return "red", false, nil
	}
	return "unscored", false, nil
}

func safeRel(rel string) (string, bool) {
	if rel == "" || filepath.IsAbs(rel) {
		return "", false
	}
	cleaned := filepath.Clean(filepath.FromSlash(rel))
	if cleaned == "." || cleaned == "" || filepath.IsAbs(cleaned) {
		return "", false
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", false
	}
	return cleaned, true
}

func withinRoot(root, path string) bool {
	root = filepath.Clean(root)
	path = filepath.Clean(path)
	rel, err := filepath.Rel(root, path)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func trackedInHEAD(root, rel string) bool {
	_, err := gitCmd(root, "cat-file", "-e", "HEAD:"+filepath.ToSlash(rel))
	return err == nil
}

func packageStub(path string) ([]byte, bool) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.PackageClauseOnly)
	if err != nil || f == nil || f.Name == nil || f.Name.Name == "" {
		return nil, false
	}
	return []byte("package " + f.Name.Name + "\n"), true
}

// fileInBuild reports whether go test in dir would compile abs.
// known is false when the list cannot be read, so scoring continues.
// interrupted is true when the run context ended during the list.
func fileInBuild(ctx context.Context, dir, abs string) (built, interrupted, known bool) {
	if ctx.Err() != nil {
		return false, true, false
	}
	files, ok := goListBuiltFiles(ctx, dir)
	if ctx.Err() != nil {
		return false, true, false
	}
	if !ok {
		return false, false, false
	}
	base := filepath.Base(abs)
	for _, name := range files {
		if name == base {
			return true, false, true
		}
	}
	return false, false, true
}

// goListBuiltFiles returns the GoFiles and CgoFiles go test would compile
// in dir. The environment is the process environment, including GOOS,
// GOARCH, CGO_ENABLED, and GOFLAGS, so a -tags value is honored.
// ok is false when the process fails or its JSON cannot be read.
func goListBuiltFiles(ctx context.Context, dir string) ([]string, bool) {
	cmd := exec.CommandContext(ctx, "go", "list", "-e", "-json", ".")
	cmd.Dir = dir
	prepareGoCmd(cmd)
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, false
	}
	if err != nil {
		return nil, false
	}
	var listed struct {
		GoFiles  []string `json:"GoFiles"`
		CgoFiles []string `json:"CgoFiles"`
	}
	if json.Unmarshal(out, &listed) != nil {
		return nil, false
	}
	files := make([]string, 0, len(listed.GoFiles)+len(listed.CgoFiles))
	files = append(files, listed.GoFiles...)
	files = append(files, listed.CgoFiles...)
	return files, true
}

func baselinePassed(ctx context.Context, cache map[string]bool, dir string) (bool, bool) {
	if v, ok := cache[dir]; ok {
		return v, false
	}
	if ctx.Err() != nil {
		return false, true
	}
	ok, _, interrupted := runGoTest(ctx, dir, "")
	if interrupted {
		return false, true
	}
	cache[dir] = ok
	return ok, false
}

type goOverlay struct {
	Replace map[string]string `json:"Replace"`
}

func writeTempFile(tmp string, content []byte) (string, error) {
	f, err := os.CreateTemp(tmp, "fault-")
	if err != nil {
		return "", err
	}
	name := f.Name()
	_, werr := f.Write(content)
	cerr := f.Close()
	if err := errors.Join(werr, cerr); err != nil {
		return "", err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return "", err
	}
	return name, nil
}

func writeOverlay(tmp, abs string, content []byte) (string, error) {
	name, err := writeTempFile(tmp, content)
	if err != nil {
		return "", err
	}
	return writeOverlayMap(tmp, map[string]string{abs: name})
}

func writeOverlayMap(tmp string, replace map[string]string) (string, error) {
	body, err := json.Marshal(goOverlay{Replace: replace})
	if err != nil {
		return "", err
	}
	return writeTempFile(tmp, body)
}

func runGoTest(ctx context.Context, dir, overlay string) (bool, []byte, bool) {
	args := []string{"test", "-json", "-count=1"}
	if overlay != "" {
		args = append(args, "-overlay="+overlay)
	}
	args = append(args, ".")
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	prepareGoCmd(cmd)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return false, out, true
	}
	return err == nil, out, false
}

func failedTest(out []byte) bool {
	for _, line := range bytes.Split(out, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var ev struct {
			Action string `json:"Action"`
			Test   string `json:"Test"`
		}
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		if ev.Action == "fail" && ev.Test != "" {
			return true
		}
	}
	return false
}

// addedLineNumbers returns 1-based new-file line numbers introduced by a
// unified diff. Header lines are recognized only outside a hunk, so a body
// line that looks like "+++" or "---" still counts. A missing hunk count
// means 1, and ",0" means 0.
func addedLineNumbers(diff []byte) map[int]bool {
	drop := map[int]bool{}
	lines := bytes.Split(diff, []byte("\n"))
	for i := 0; i < len(lines); {
		line := lines[i]
		if !bytes.HasPrefix(line, []byte("@@")) {
			i++
			continue
		}
		newStart, oldN, newN, ok := parseHunk(line)
		i++
		if !ok {
			continue
		}
		newLine := newStart
	hunk:
		for i < len(lines) && (oldN > 0 || newN > 0) {
			l := lines[i]
			if bytes.HasPrefix(l, []byte("\\")) {
				i++
				continue
			}
			if len(l) == 0 {
				break
			}
			switch l[0] {
			case '+':
				if newN == 0 {
					break hunk
				}
				if newLine > 0 {
					drop[newLine] = true
				}
				newLine++
				newN--
			case '-':
				if oldN == 0 {
					break hunk
				}
				oldN--
			case ' ':
				if oldN == 0 || newN == 0 {
					break hunk
				}
				oldN--
				newN--
				newLine++
			default:
				break hunk
			}
			i++
		}
	}
	return drop
}

func parseHunk(header []byte) (newStart, oldCount, newCount int, ok bool) {
	s := string(header)
	minus := strings.IndexByte(s, '-')
	plus := strings.IndexByte(s, '+')
	if minus < 0 || plus < 0 || plus < minus {
		return 0, 0, 0, false
	}
	_, oldCount, ok1 := parseHunkSpan(s[minus+1 : plus])
	newStart, newCount, ok2 := parseHunkSpan(s[plus+1:])
	if !ok1 || !ok2 {
		return 0, 0, 0, false
	}
	return newStart, oldCount, newCount, true
}

func parseHunkSpan(s string) (start, count int, ok bool) {
	s = strings.TrimSpace(s)
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, 0, false
	}
	start, err := strconv.Atoi(s[:i])
	if err != nil {
		return 0, 0, false
	}
	if i >= len(s) || s[i] != ',' {
		return start, 1, true
	}
	j := i + 1
	k := j
	for k < len(s) && s[k] >= '0' && s[k] <= '9' {
		k++
	}
	if k == j {
		return 0, 0, false
	}
	count, err = strconv.Atoi(s[j:k])
	if err != nil {
		return 0, 0, false
	}
	return start, count, true
}

func withoutLines(orig []byte, drop map[int]bool) []byte {
	if len(drop) == 0 {
		return orig
	}
	nl := byte('\n')
	trailing := len(orig) > 0 && orig[len(orig)-1] == nl
	parts := bytes.Split(orig, []byte{nl})
	if trailing && len(parts) > 0 && len(parts[len(parts)-1]) == 0 {
		parts = parts[:len(parts)-1]
	}
	var kept [][]byte
	for i, line := range parts {
		if drop[i+1] {
			continue
		}
		kept = append(kept, line)
	}
	if len(kept) == 0 {
		return nil
	}
	out := bytes.Join(kept, []byte{nl})
	if trailing || len(kept) < len(parts) {
		out = append(out, nl)
	}
	return out
}
