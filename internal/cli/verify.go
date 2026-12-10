package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/store"
)

const verifyUsage = `usage: sdf verify --decision ID [--db PATH]

Checks the working tree. --decision is a decision id in the same store
sdf decision reads. The default database is sdf-telemetry.sqlite in the
current directory. Pass --db PATH for another file. The read does not
create the file and does not start the daemon.

Prints decision: active, decision: missing, or decision: inactive, then
one trust line per changed path. A production Go file is red when the
package tests fail after the changed lines are removed, green when those
tests exit 0, and unscored when that fault does not compile. Other
changed paths are unscored.

Exit 0 when the decision is active and no trust line is green. Exit 1
otherwise. Exit 2 is a usage error. This command does not run git push
and does not change git hooks.

sdf verify SHA --task ID is rejected. That form no longer runs a task.
`

func cmdVerify(args []string, stdout, stderr io.Writer) int {
	const prefix = "sdf verify"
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
		dbPath = "sdf-telemetry.sqlite"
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

	paths, err := changedPaths()
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s\n", prefix, displayErr(err))
		return 1
	}
	fmt.Fprintf(stdout, "decision: %s\n", line)
	exit := 0
	if line != "active" {
		exit = 1
	}
	for _, path := range paths {
		trust := scorePath(path)
		fmt.Fprintf(stdout, "trust: %s: %s\n", path, trust)
		if trust == "green" {
			exit = 1
		}
	}
	return exit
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
	db, err := store.OpenReadOnly(dbPath)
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

func changedPaths() ([]string, error) {
	if _, err := worktreeGit("rev-parse", "--is-inside-work-tree"); err != nil {
		return nil, errors.New("not a git work tree")
	}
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
	if _, err := worktreeGit("rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
		out, err := worktreeGit("diff", "-z", "--name-only", "HEAD")
		if err != nil {
			return nil, err
		}
		add(splitNUL(out))
	}
	out, err := worktreeGit("ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	add(splitNUL(out))
	sort.Strings(paths)
	return paths, nil
}

func worktreeGit(args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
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

func scorePath(path string) string {
	if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
		return "unscored"
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "unscored"
	}
	orig, err := os.ReadFile(path)
	if err != nil {
		return "unscored"
	}
	drop, skip := linesToDrop(path)
	if skip {
		return "unscored"
	}
	if err := os.WriteFile(path, withoutLines(orig, drop), info.Mode().Perm()); err != nil {
		return "unscored"
	}
	defer func() {
		_ = os.WriteFile(path, orig, info.Mode().Perm())
	}()
	return goTestTrust(filepath.Dir(path))
}

func linesToDrop(path string) (drop map[int]bool, skip bool) {
	if !inHEAD(path) {
		b := mustRead(path)
		n := bytes.Count(b, []byte("\n"))
		if len(b) > 0 && !bytes.HasSuffix(b, []byte("\n")) {
			n++
		}
		drop = map[int]bool{}
		for i := 1; i <= n; i++ {
			drop[i] = true
		}
		return drop, false
	}
	out, err := worktreeGit("diff", "-U0", "--no-color", "--no-ext-diff", "HEAD", "--", path)
	if err != nil {
		return nil, true
	}
	if bytes.Contains(out, []byte("Binary files")) {
		return nil, true
	}
	return addedLineNumbers(out), false
}

func mustRead(path string) []byte {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return b
}

func inHEAD(path string) bool {
	cmd := exec.Command("git", "cat-file", "-e", "HEAD:"+filepath.ToSlash(path))
	cmd.Stdout, cmd.Stderr = nil, nil
	return cmd.Run() == nil
}

func addedLineNumbers(diff []byte) map[int]bool {
	drop := map[int]bool{}
	newLine := 0
	for _, line := range bytes.Split(diff, []byte("\n")) {
		switch {
		case bytes.HasPrefix(line, []byte("@@")):
			newLine = hunkNewStart(string(line))
		case bytes.HasPrefix(line, []byte("+++")) || bytes.HasPrefix(line, []byte("---")) ||
			bytes.HasPrefix(line, []byte("diff ")) || bytes.HasPrefix(line, []byte("index ")) ||
			bytes.HasPrefix(line, []byte("\\")):
			continue
		case bytes.HasPrefix(line, []byte("+")):
			if newLine > 0 {
				drop[newLine] = true
				newLine++
			}
		case bytes.HasPrefix(line, []byte("-")):
			continue
		default:
			if newLine > 0 {
				newLine++
			}
		}
	}
	return drop
}

func hunkNewStart(header string) int {
	plus := strings.IndexByte(header, '+')
	if plus < 0 {
		return 0
	}
	rest := header[plus+1:]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0
	}
	n, err := strconv.Atoi(rest[:end])
	if err != nil {
		return 0
	}
	return n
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

func goTestTrust(dir string) string {
	if dir == "" || dir == string(filepath.Separator) {
		dir = "."
	}
	cmd := exec.Command("go", "test", "-count=1", ".")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err == nil {
		return "green"
	}
	if bytes.Contains(out, []byte("[build failed]")) {
		return "unscored"
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return "red"
	}
	return "unscored"
}
