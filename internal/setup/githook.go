package setup

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/paulpham157/sdf/internal/backup"
	"github.com/paulpham157/sdf/internal/ledger"
)

const hookMarker = "# sdf-git-hook:v1"

// ErrHooksNotActivated means the checkout's active hooks directory belongs to
// husky, lefthook, or pre-commit. The chainable scripts were still written.
// core.hooksPath is not changed.
var ErrHooksNotActivated = errors.New("git hooks were not installed into the active hooks directory")

var hookNames = []string{"post-commit", "post-rewrite", "prepare-commit-msg", "pre-push"}

// HookOptions configure the pre-push hook. Bin is the sdf binary it runs;
// when empty, or when that file is gone at push time, the hook uses sdf
// from PATH. DB is the store sdf serve writes; when empty the hook reads
// SDF_PRE_PUSH_DB at push time and otherwise skips the check with a note.
// The other hooks ignore both.
type HookOptions struct {
	Bin string
	DB  string
	// Backup records every hook this changes. Nil begins a run on the
	// backup journal under the user's home and closes it before returning.
	Backup *backup.Run
}

// hookConfig is what is substituted into every hook script.
type hookConfig struct {
	url string
	bin string
	db  string
}

func newHookConfig(url string, opt HookOptions) (hookConfig, error) {
	cfg := hookConfig{url: url}
	if bin := strings.TrimSpace(opt.Bin); bin != "" && filepath.IsAbs(bin) && !strings.ContainsAny(bin, "\n\r\x00") {
		cfg.bin = filepath.Clean(bin)
	}
	if db := strings.TrimSpace(opt.DB); db != "" {
		if strings.ContainsAny(db, "\n\r\x00") {
			return hookConfig{}, fmt.Errorf("refusing store path %q", db)
		}
		abs, err := filepath.Abs(db)
		if err != nil {
			return hookConfig{}, err
		}
		cfg.db = abs
	}
	return cfg, nil
}

// InstallGitHooks is InstallGitHooksWith with no pre-push options: the
// pre-push hook runs sdf from PATH and reads SDF_PRE_PUSH_DB.
func InstallGitHooks(dir string, ep Endpoint) (Result, error) {
	return InstallGitHooksWith(dir, ep, HookOptions{})
}

// InstallGitHooksWith writes post-commit, post-rewrite, prepare-commit-msg,
// and pre-push into the hooks directory Git will run for this checkout. An
// existing hook is chained, not overwritten. A symlink is left untouched. A
// second run with the same endpoint and options changes nothing.
func InstallGitHooksWith(dir string, ep Endpoint, opt HookOptions) (res Result, err error) {
	url, err := hookLogsURL(ep)
	if err != nil {
		return Result{}, err
	}
	cfg, err := newHookConfig(url, opt)
	if err != nil {
		return Result{}, err
	}
	top, err := checkoutRoot(dir)
	if err != nil {
		return Result{}, err
	}
	run, done, err := beginUserRun(opt.Backup, "init --git-hooks")
	if err != nil {
		return Result{}, err
	}
	defer func() { err = done(err) }()
	hooksDir, err := hooksDirectory(top)
	if err != nil {
		return Result{}, err
	}
	configPath, _ := gitConfig(top, "core.hooksPath")
	var b strings.Builder
	if note := worktreeNote(top, hooksDir); note != "" {
		b.WriteString(note)
	}
	if manager := hookManager(configPath, hooksDir); manager != "" {
		chain, err := writeChainScripts(run, top, cfg)
		if err != nil {
			return Result{Text: b.String()}, err
		}
		b.WriteString(managerInstructions(manager, configPath, chain))
		return Result{Text: b.String()}, ErrHooksNotActivated
	}
	changed, err := installHookFiles(run, hooksDir, cfg)
	if err != nil {
		return Result{Text: b.String()}, err
	}
	if changed {
		fmt.Fprintf(&b, "installed sdf git hooks in %s\n", hooksDir)
	} else {
		fmt.Fprintf(&b, "sdf git hooks already installed in %s\n", hooksDir)
	}
	fmt.Fprintf(&b, "Events go to %s and nowhere else. The body is the commit SHA, checkout path, branch, agent session id, and any SDF-Decision trailer values. The subject, body, other trailers, and the diff are not sent.\n", url)
	fmt.Fprintf(&b, "A commit still succeeds when that receiver is down. prepare-commit-msg adds an SDF-Session trailer only when a session id is present.\n")
	b.WriteString(prePushNote(cfg))
	b.WriteString("If sdf serve requires a token, the hooks send it when SDF_OTLP_TOKEN or SDF_OTLP_TOKEN_FILE is set where git runs; the token is not written to the hooks.\n")
	if hint := idleToolHint(top, configPath); hint != "" {
		b.WriteString(hint)
	}
	b.WriteString("Remove them with: sdf init --uninstall-git-hooks\n")
	return Result{Text: b.String(), Wrote: changed}, nil
}

// UninstallGitHooks removes sdf hooks and puts a chained previous hook back.
// A hook this command did not write is left in place. It does not edit
// husky, lefthook, or pre-commit files. Every change goes through run; nil
// begins a run on the backup journal under the user's home.
func UninstallGitHooks(dir string, run *backup.Run) (res Result, err error) {
	top, err := checkoutRoot(dir)
	if err != nil {
		return Result{}, err
	}
	run, done, err := beginUserRun(run, "init --uninstall-git-hooks")
	if err != nil {
		return Result{}, err
	}
	defer func() { err = done(err) }()
	var b strings.Builder
	hooksDir, err := hooksDirectory(top)
	if err != nil {
		return Result{}, err
	}
	for _, dir := range []string{hooksDir, chainDir(top)} {
		for _, name := range hookNames {
			line, err := uninstallOne(run, filepath.Join(dir, name))
			if err != nil {
				return Result{Text: b.String()}, err
			}
			b.WriteString(line)
		}
	}
	_ = backup.RemoveEmptyDir(chainDir(top))
	if b.Len() == 0 {
		b.WriteString("no sdf git hooks were installed\n")
	}
	b.WriteString("If husky, lefthook, or pre-commit calls those scripts, remove that line yourself.\n")
	return Result{Text: b.String()}, nil
}

func hookLogsURL(ep Endpoint) (string, error) {
	host := ep.Host
	if host != "" {
		// Same parsing as every agent: [::1] is ::1, and an unsafe or
		// malformed host is refused with the same message.
		checked, err := checkHost(host)
		if err != nil {
			return "", err
		}
		host = checked
	}
	switch host {
	case "", "localhost", "127.0.0.1":
		host = "127.0.0.1"
	case "::1":
	default:
		return "", fmt.Errorf("git hooks only post to loopback, not %q", ep.Host)
	}
	port := ep.HTTPPort
	if port == 0 {
		port = 4318
	}
	if port < 1 || port > 65535 {
		return "", fmt.Errorf("git hooks need an HTTP port")
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/v1/logs", nil
}

// installOne writes an sdf hook at path. A hook of the user's is chained:
// its bytes and mode are written to path.sdf-previous, which the sdf hook
// runs, and then the sdf hook replaces path.
func installOne(run *backup.Run, path, body string) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return true, writeExec(run, path, body)
	}
	if err != nil {
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("%s is a symlink; sdf did not change it", path)
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular file; sdf did not change it", path)
	}
	existing, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if string(existing) == body {
		return false, nil
	}
	if bytes.Contains(existing, []byte(hookMarker)) {
		return true, writeExec(run, path, body)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return false, fmt.Errorf("%s exists and is not executable; sdf did not change it", path)
	}
	prev := path + ".sdf-previous"
	if _, err := os.Lstat(prev); err == nil {
		return false, fmt.Errorf("%s is not an sdf hook and %s already exists; sdf did not change it", path, prev)
	} else if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	mark := run.Mark()
	if _, err := run.Write(backup.Write{Path: prev, Body: existing, Mode: info.Mode().Perm()}); err != nil {
		return false, err
	}
	if err := writeExec(run, path, body); err != nil {
		return false, undoStep(run, mark, err)
	}
	return true, nil
}

// uninstallOne removes the sdf hook at path, or writes path.sdf-previous's
// bytes and mode back over it and removes path.sdf-previous.
func uninstallOne(run *backup.Run, path string) (string, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return path + " left in place (not an sdf hook)\n", nil
	}
	existing, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if !bytes.Contains(existing, []byte(hookMarker)) {
		return path + " left in place (not an sdf hook)\n", nil
	}
	prev := path + ".sdf-previous"
	if prevInfo, err := os.Lstat(prev); err == nil {
		if !prevInfo.Mode().IsRegular() {
			return "", fmt.Errorf("%s is not a regular file; sdf did not change %s", prev, path)
		}
		previous, err := os.ReadFile(prev)
		if err != nil {
			return "", err
		}
		mark := run.Mark()
		if _, err := run.Write(backup.Write{Path: path, Body: previous, Mode: prevInfo.Mode().Perm(), Exact: true}); err != nil {
			return "", err
		}
		if err := run.Remove(prev); err != nil {
			return "", undoStep(run, mark, err)
		}
		return "restored " + path + "\n", nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := run.Remove(path); err != nil {
		return "", err
	}
	return "removed " + path + "\n", nil
}

func installHookFiles(run *backup.Run, dir string, cfg hookConfig) (bool, error) {
	changed := false
	for _, name := range hookNames {
		did, err := installOne(run, filepath.Join(dir, name), hookScript(cfg, name))
		if err != nil {
			return changed, err
		}
		if did {
			changed = true
		}
	}
	return changed, nil
}

func writeChainScripts(run *backup.Run, top string, cfg hookConfig) (string, error) {
	dir := chainDir(top)
	for _, name := range hookNames {
		if err := writeExec(run, filepath.Join(dir, name), hookScript(cfg, name)); err != nil {
			return "", err
		}
	}
	return dir, nil
}

func chainDir(top string) string {
	common, err := gitOutput(top, "rev-parse", "--git-common-dir")
	if err != nil {
		return filepath.Join(top, ".git", "sdf-hooks")
	}
	return filepath.Join(absFrom(top, common), "sdf-hooks")
}

func writeExec(run *backup.Run, path, body string) error {
	_, err := run.Write(backup.Write{Path: path, Body: []byte(body), Mode: 0o755, Exact: true, DirMode: 0o755})
	return err
}

// beginUserRun is beginRun on the journal under the user's home.
func beginUserRun(run *backup.Run, command string) (*backup.Run, func(error) error, error) {
	if run != nil {
		return beginRun(run, "", command)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil, err
	}
	return beginRun(nil, home, command)
}

func managerInstructions(manager, configPath, chain string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "This checkout uses %s (core.hooksPath=%s).\n", manager, configPath)
	b.WriteString("sdf did not change core.hooksPath and did not edit that tool's files.\n")
	fmt.Fprintf(&b, "Chain scripts were written to %s. Append these lines yourself:\n", chain)
	for _, name := range hookNames {
		script := filepath.Join(chain, name)
		if name == "prepare-commit-msg" || name == "pre-push" {
			fmt.Fprintf(&b, "  sh %s \"$@\"\n", script)
			continue
		}
		fmt.Fprintf(&b, "  sh %s\n", script)
	}
	b.WriteString("Put each line before any exit 0, or at the top of the file. Lines after exit 0 never run, and the commit still succeeds.\n")
	switch manager {
	case "husky":
		b.WriteString("Put them in the husky files you edit (.husky/post-commit, .husky/post-rewrite, .husky/prepare-commit-msg, and .husky/pre-push), not in the generated .husky/_ copies.\n")
	case "lefthook":
		b.WriteString("Point the matching lefthook.yml commands at those scripts. A shell script those commands call has the same exit 0 rule. Re-run lefthook install if it rewrites the active hooks.\n")
	case "pre-commit":
		b.WriteString("pre-commit does not run post-commit unless you add a hook. Call the scripts from the hook files pre-commit installed, or from a local hook entry. A shell script that calls them has the same exit 0 rule.\n")
	}
	b.WriteString("The scripts post only to loopback. They send the commit SHA, checkout path, branch, agent session id, and any SDF-Decision trailer values, not the subject, body, other trailers, or the diff.\n")
	b.WriteString("The pre-push script sends nothing. It warns about pushed commits that implement no decision and never fails a push because SDF is unavailable.\n")
	return b.String()
}

func idleToolHint(top, configPath string) string {
	if configPath != "" {
		return ""
	}
	var found []string
	if info, err := os.Stat(filepath.Join(top, ".husky")); err == nil && info.IsDir() {
		found = append(found, ".husky")
	}
	for _, name := range []string{"lefthook.yml", "lefthook.yaml", ".pre-commit-config.yaml"} {
		if _, err := os.Stat(filepath.Join(top, name)); err == nil {
			found = append(found, name)
		}
	}
	if len(found) == 0 {
		return ""
	}
	return "This checkout also has " + strings.Join(found, ", ") + ", and core.hooksPath is unset, so Git is not running those hooks. If you point core.hooksPath at one of them later, re-run sdf init --git-hooks and add the chain lines it prints. sdf will not change core.hooksPath.\n"
}

func worktreeNote(top, hooksDir string) string {
	gitDir, err := gitOutput(top, "rev-parse", "--git-dir")
	if err != nil {
		return ""
	}
	common, err := gitOutput(top, "rev-parse", "--git-common-dir")
	if err != nil {
		return ""
	}
	if absFrom(top, gitDir) == absFrom(top, common) {
		return ""
	}
	return "This checkout is a linked worktree. Git runs hooks from " + hooksDir + ", which is shared by the worktrees of this repository. Each event records the toplevel of the worktree that committed.\n"
}

func hookManager(configValue, effective string) string {
	if strings.TrimSpace(configValue) == "" {
		return ""
	}
	text := strings.ToLower(filepath.ToSlash(configValue + "/" + effective))
	switch {
	case strings.Contains(text, "husky"):
		return "husky"
	case strings.Contains(text, "lefthook"):
		return "lefthook"
	case strings.Contains(text, "pre-commit"):
		return "pre-commit"
	}
	if _, err := os.Stat(filepath.Join(effective, "husky.sh")); err == nil {
		return "husky"
	}
	return ""
}

func checkoutRoot(dir string) (string, error) {
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		dir = wd
	}
	top, err := gitOutput(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("%s is not a git checkout", dir)
	}
	return filepath.Clean(top), nil
}

func hooksDirectory(top string) (string, error) {
	raw, err := gitOutput(top, "rev-parse", "--git-path", "hooks")
	if err != nil {
		return "", err
	}
	return absFrom(top, raw), nil
}

func absFrom(base, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Clean(filepath.Join(base, path))
}

func gitConfig(dir, key string) (string, bool) {
	cmd := exec.Command("git", "-C", dir, "config", "--get", key)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

func gitOutput(dir string, args ...string) (string, error) {
	if strings.HasPrefix(dir, "-") {
		return "", fmt.Errorf("refusing git directory %q", dir)
	}
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return "", fmt.Errorf("git: %s", msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// prePushNote is the install text about the pre-push decision check.
func prePushNote(cfg hookConfig) string {
	var b strings.Builder
	b.WriteString("pre-push warns about pushed commits SDF recorded that implement no decision, and when changed file names of pushed commits match a path on an active decision. It sends nothing and reads the SDF-Decision trailer and file names of pushed commits only, never content. A path match warns and does not block, even with git config sdf.prePush block; git config sdf.prePushTouches off silences that warning. The push still succeeds (warn mode), including when SDF is unavailable. Skip the check with git push --no-verify or SDF_PRE_PUSH=off; git config sdf.prePush block makes a missing decision block.\n")
	if cfg.db != "" {
		fmt.Fprintf(&b, "pre-push reads the store %s.\n", ledger.Safe(cfg.db))
	} else {
		b.WriteString("pre-push has no store to read: re-run with --db PATH (the db= path sdf serve prints), or set SDF_PRE_PUSH_DB. Until then it skips the check with a one-line note.\n")
	}
	return b.String()
}
