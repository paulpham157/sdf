package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/paulpham157/sdf/internal/decision"
	"github.com/paulpham157/sdf/internal/store"
)

const decisionPrePushUsage = "usage: sdf decision pre-push [--db PATH] [--remote NAME] [--mode warn|block|off] [--trust-trailers] < pre-push lines"

// The git pre-push hook from sdf init --git-hooks runs this command with
// the hook's stdin. Exit 0 lets the push go on: no finding, a warning, or,
// in warn and in --mode block --trust-trailers, any reason the check could
// not run (no store, unreadable store, not a git checkout, too slow).
// Strict --mode block exits 1 when a pushed commit is not covered, when
// the store or git cannot be read, when the check times out, or when more
// than the newest 1000 commits were pushed. Exit 2 is usage. A branch
// delete sends no commits and exits 0. The shell hook still continues
// when the sdf binary itself is missing.
const exitPrePushBlocked = 1

// prePushBudget bounds the whole check. Past it the push goes on.
var prePushBudget = 5 * time.Second

// prePushMaxCommits bounds how many pushed commits are read. A first push
// of a long history checks the newest ones. Strict --mode block exits 1
// when the push has more than this many commits. Tests lower it.
var prePushMaxCommits = 1000

// prePushMaxPaths bounds how many changed file names are matched. The rest
// are counted and reported, not checked.
const prePushMaxPaths = 20000

// prePushMaxGitBytes bounds one git invocation's stdout. Past it the
// pre-push check fails open with the same skip line as a git error.
// 32 MiB covers the path cap with long names.
var prePushMaxGitBytes = 32 << 20

// prePushStdin is the hook's stdin. Tests replace it.
var prePushStdin io.Reader = os.Stdin

var (
	prePushSHA    = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
	prePushRemote = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

func cmdDecisionPrePush(args []string, stdout, stderr io.Writer) int {
	dbPath := ""
	remote := ""
	mode := ""
	trustTrailers := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		flag, value, hasValue := arg, "", false
		if j := strings.IndexByte(arg, '='); j > 0 && strings.HasPrefix(arg, "--") {
			flag, value, hasValue = arg[:j], arg[j+1:], true
		}
		switch flag {
		case "--help", "-h":
			fmt.Fprintln(stdout, decisionPrePushUsage)
			fmt.Fprintln(stdout, "")
			fmt.Fprintln(stdout, decisionPrePushHelp)
			return 0
		case "--trust-trailers":
			if hasValue {
				fmt.Fprintln(stderr, "sdf decision pre-push: --trust-trailers does not take a value")
				return 2
			}
			trustTrailers = true
		case "--db", "--remote", "--mode":
			if !hasValue {
				v, ok := take(&i, args)
				if !ok {
					fmt.Fprintf(stderr, "sdf decision pre-push: %s requires a value\n", flag)
					return 2
				}
				value = v
			}
			switch flag {
			case "--db":
				dbPath = value
			case "--remote":
				remote = value
			case "--mode":
				if !validPrePushMode(value) {
					fmt.Fprintln(stderr, "sdf decision pre-push: --mode must be warn, block, or off")
					return 2
				}
				mode = value
			}
		default:
			unrecognizedArgs(stderr, arg)
			return 2
		}
	}
	if mode == "" {
		mode = prePushMode(stderr)
	}
	if mode == "off" {
		return 0
	}
	input, err := io.ReadAll(io.LimitReader(prePushStdin, 1<<20))
	if err != nil {
		if mode == "block" && !trustTrailers {
			fmt.Fprintf(stderr, "sdf: pre-push: reading the hook input: %s. Push blocked (sdf pre-push mode is block).\n", displayErr(err))
			return exitPrePushBlocked
		}
		fmt.Fprintf(stderr, "sdf: pre-push decision check skipped: reading the hook input: %s\n", displayErr(err))
		return 0
	}
	if strings.TrimSpace(dbPath) == "" {
		dbPath = strings.TrimSpace(os.Getenv("SDF_PRE_PUSH_DB"))
	}
	type result struct {
		code int
		text string
	}
	done := make(chan result, 1)
	ctx, cancel := context.WithTimeout(context.Background(), prePushBudget)
	defer cancel()
	go func() {
		var buf bytes.Buffer
		code := runPrePush(ctx, string(input), dbPath, remote, mode == "block", trustTrailers, &buf)
		done <- result{code, buf.String()}
	}()
	select {
	case r := <-done:
		fmt.Fprint(stderr, r.text)
		return r.code
	case <-ctx.Done():
		if mode == "block" && !trustTrailers {
			fmt.Fprintf(stderr, "sdf: pre-push: it took longer than %s. Push blocked (sdf pre-push mode is block).\n", prePushBudget)
			return exitPrePushBlocked
		}
		fmt.Fprintf(stderr, "sdf: pre-push decision check skipped: it took longer than %s. The push continues.\n", prePushBudget)
		return 0
	}
}

func validPrePushMode(v string) bool {
	return v == "warn" || v == "block" || v == "off"
}

// prePushMode is SDF_PRE_PUSH, else git config sdf.prePush, else warn. An
// unknown value is warn, with a note.
func prePushMode(stderr io.Writer) string {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("SDF_PRE_PUSH")))
	from := "SDF_PRE_PUSH"
	if v == "" {
		cmd := exec.Command("git", "config", "--get", "sdf.prePush")
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if out, err := cmd.Output(); err == nil {
			v = strings.ToLower(strings.TrimSpace(string(out)))
			from = "git config sdf.prePush"
		}
	}
	switch v {
	case "":
		return "warn"
	case "0", "false", "no", "skip", "disable", "disabled":
		return "off"
	}
	if validPrePushMode(v) {
		return v
	}
	fmt.Fprintf(stderr, "sdf: %s is %q; using warn (valid: warn, block, off)\n", from, v)
	return "warn"
}

// runPrePush does the work and returns the exit code. In warn, and in
// --mode block --trust-trailers, a failure to check is reported to w and
// returns 0. Strict --mode block returns 1 for the same failures.
func runPrePush(ctx context.Context, input, dbPath, remote string, block, trustTrailers bool, w io.Writer) int {
	strict := block && !trustTrailers
	skip := func(format string, a ...any) int {
		if strict {
			fmt.Fprintf(w, "sdf: pre-push: "+format+" Push blocked (sdf pre-push mode is block).\n", a...)
			return exitPrePushBlocked
		}
		fmt.Fprintf(w, "sdf: pre-push decision check skipped: "+format+" The push continues.\n", a...)
		return 0
	}
	touches := prePushTouches(ctx, w)
	diff, err := pushedCommits(ctx, input, remote)
	if err != nil {
		return skip("%s.", displayErr(err))
	}
	if len(diff.Commits) == 0 {
		return 0
	}
	if dbPath == "" {
		return skip("no SDF store is configured for this hook (re-run sdf init --git-hooks --db PATH, or set SDF_PRE_PUSH_DB).")
	}
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return skip("no SDF store at %s.", displayPath(store.AbsPath(dbPath)))
		}
		return skip("%s.", displayErr(err))
	}
	db, err := store.OpenReadOnly(dbPath)
	if err != nil {
		return skip("%s.", displayErr(err))
	}
	g, err := decision.Load(db)
	if err != nil {
		_ = db.Close()
		return skip("%s.", displayErr(err))
	}
	events, err := db.LoadCommitEvents()
	if err != nil {
		_ = db.Close()
		return skip("%s.", displayErr(err))
	}
	var real map[string]bool
	if strict {
		real, err = db.LoadRealSessionIDs()
		if err != nil {
			_ = db.Close()
			return skip("%s.", displayErr(err))
		}
	}
	_ = db.Close()
	var report decision.PushReport
	if strict {
		report = decision.ClassifyPushStrict(g, events, diff.Commits, real)
	} else {
		report = decision.ClassifyPush(g, events, diff.Commits)
	}
	blocked := block && len(report.Missing) > 0
	if err := decision.WritePushText(w, report, " --db "+shellWord(displayPath(store.AbsPath(dbPath))), blocked); err != nil {
		return 0
	}
	if touches == "warn" {
		found := decision.CheckTouches(g, diff.Paths)
		if err := decision.WriteTouchText(w, found, decision.TouchForPush(!blocked)); err != nil {
			return 0
		}
		if diff.PathsTruncated {
			fmt.Fprintf(w, "sdf: pre-push: only the first %d changed paths were checked.\n", prePushMaxPaths)
		}
	}
	if diff.CommitsTruncated {
		fmt.Fprintf(w, "sdf: pre-push: only the newest %d pushed commits were checked.\n", prePushMaxCommits)
		if strict {
			fmt.Fprintf(w, "sdf: pre-push: commits past that cap were not checked. Push blocked (sdf pre-push mode is block).\n")
			return exitPrePushBlocked
		}
	}
	if blocked {
		return exitPrePushBlocked
	}
	return 0
}

// prePushTouches is git config sdf.prePushTouches, else warn. It silences
// only the path-scope warning. off, 0, false, no, skip, disable, and
// disabled are off. An unknown value, including block, is warn, with a note.
// A missing key or a git failure is warn.
func prePushTouches(ctx context.Context, w io.Writer) string {
	cmd := exec.CommandContext(ctx, "git", "config", "--get", "sdf.prePushTouches")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Stdin = strings.NewReader("")
	out, err := cmd.Output()
	if err != nil {
		return "warn"
	}
	v := strings.ToLower(strings.TrimSpace(string(out)))
	switch v {
	case "", "warn":
		return "warn"
	case "off", "0", "false", "no", "skip", "disable", "disabled":
		return "off"
	}
	fmt.Fprintf(w, "sdf: git config sdf.prePushTouches is %q; using warn (valid: warn, off)\n", v)
	return "warn"
}

// pushDiff is the commits a push sends and the file names those commits
// change. Paths are names only. CommitsTruncated and PathsTruncated report
// the caps.
type pushDiff struct {
	Commits          []decision.PushCommit
	Paths            []decision.PushPath
	CommitsTruncated bool
	PathsTruncated   bool
}

// pushedCommits reads git's pre-push lines (local_ref local_sha remote_ref
// remote_sha) and lists the non-merge commits the push sends, newest first,
// with their SDF-Decision trailer values and changed file names. A delete
// (local sha all zeros) sends no commits. A new branch (remote sha all
// zeros), or a remote sha this repository does not have, is compared with
// the remote-tracking branches of the remote (all remotes when the remote
// is a URL). Only %(trailers:key=SDF-Decision) is read from the message.
// File names come from --name-status; content is not read.
func pushedCommits(ctx context.Context, input, remote string) (pushDiff, error) {
	var out pushDiff
	seen := map[string]bool{}
	sc := bufio.NewScanner(strings.NewReader(input))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 4 {
			return pushDiff{}, fmt.Errorf("unexpected pre-push input %q", sc.Text())
		}
		local, remoteSHA := strings.ToLower(fields[1]), strings.ToLower(fields[3])
		if !prePushSHA.MatchString(local) || !prePushSHA.MatchString(remoteSHA) {
			return pushDiff{}, fmt.Errorf("unexpected pre-push input %q", sc.Text())
		}
		if allZero(local) {
			continue
		}
		args := []string{"log", "--no-merges", "--name-status", "--no-renames", "-z",
			fmt.Sprintf("--max-count=%d", prePushMaxCommits+1),
			"--format=%H%x1f%(trailers:key=SDF-Decision,valueonly=true,unfold=true,separator=%x1f)%x1e", local}
		if !allZero(remoteSHA) && gitHasCommit(ctx, remoteSHA) {
			args = append(args, "^"+remoteSHA)
		} else if prePushRemote.MatchString(remote) {
			args = append(args, "--not", "--remotes="+remote)
		} else {
			args = append(args, "--not", "--remotes")
		}
		raw, err := gitOutput(ctx, args)
		if err != nil {
			return pushDiff{}, err
		}
		parsed, err := parseNameStatusLog(raw)
		if err != nil {
			return pushDiff{}, err
		}
		for _, c := range parsed {
			if seen[c.SHA] {
				continue
			}
			if len(out.Commits) == prePushMaxCommits {
				out.CommitsTruncated = true
				break
			}
			seen[c.SHA] = true
			out.Commits = append(out.Commits, decision.PushCommit{SHA: c.SHA, Trailers: c.Trailers})
			for _, p := range c.Paths {
				if len(out.Paths) == prePushMaxPaths {
					out.PathsTruncated = true
					break
				}
				out.Paths = append(out.Paths, decision.PushPath{SHA: c.SHA, Path: p, Trailers: c.Trailers})
			}
		}
	}
	return out, sc.Err()
}

func gitHasCommit(ctx context.Context, sha string) bool {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "--quiet", sha+"^{commit}")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Stdin = strings.NewReader("")
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run() == nil
}

func gitOutput(ctx context.Context, args []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Stdin = strings.NewReader("")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("git log: %s", firstLine(err.Error()))
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("git log: %s", firstLine(err.Error()))
	}
	raw, readErr := io.ReadAll(io.LimitReader(stdout, int64(prePushMaxGitBytes)+1))
	if len(raw) > prePushMaxGitBytes {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_, _ = io.Copy(io.Discard, stdout)
		_ = cmd.Wait()
		return nil, fmt.Errorf("git log: output exceeded %d bytes", prePushMaxGitBytes)
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, fmt.Errorf("git log: %s", firstLine(readErr.Error()))
	}
	if waitErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = waitErr.Error()
		}
		return nil, fmt.Errorf("git log: %s", firstLine(msg))
	}
	return raw, nil
}

func allZero(sha string) bool {
	return strings.Trim(sha, "0") == ""
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	if len(line) > 200 {
		line = line[:200]
	}
	return line
}

const decisionPrePushHelp = `Checks the commits a git push sends. The pre-push hook from sdf init
--git-hooks runs it with the hook's stdin; you rarely run it by hand.

warn (the default) judges a pushed commit SDF recorded (a stored
sdf.git.commit or a Claude Code tool result names the SHA) or that
carries an SDF-Decision: ID trailer. Such a commit should have a
recorded, non-retracted decision: an implements edge from commit:SHA,
or the trailer naming one. The exists flag is not read. A commit with
no stored event and no trailer is not judged. The SDF-Decision trailer
is a claim in the commit message, not a verified implements edge.

--mode block judges every pushed commit and does not fail open when
the hook never saw it, when the store or git cannot be read, when the
check takes longer than 5 seconds, or when the push has more than the
newest 1000 commits. A commit is covered by an implements edge that
sdf decision link stored after confirming the commit in a checkout
(exists true, source manual) and whose decision is not retracted, or
by an sdf.git.commit event whose session id also appears on some other
stored row (a real session, not the commit event alone). An auto-link
exists flag, including one the hook stored from an SDF-Decision trailer
with no real session, is not covered. A bare trailer is not covered.
An implements edge with exists false, unset, or with no recorded source
is not covered on its own. A forged commit event posted to an
unauthenticated receiver is not covered unless it reuses a session id
that is already real. Stderr names each uncovered SHA and prints
sdf decision link.

--trust-trailers with --mode block keeps the previous rules: a trailer
or any implements edge can cover a commit, a commit SDF never saw and
that has no trailer is not judged, and a store, git, or timeout failure
still lets the push continue. The hook now records every commit, so a
human commit with no trailer is judged under those rules. The default
mode stays warn. --trust-trailers does not change warn. Merge commits
are left out before either check (git log --no-merges).

Only the SDF-Decision trailer is read from commit messages. File names
of pushed commits are read, never content, and matched against path
globs on active decisions. A path match warns and does not block, even
with --mode block. git config sdf.prePushTouches off silences that
warning only.

Local pre-push is advisory. It cannot stop git push --no-verify. An
unauthenticated receiver can still accept a forged event that reuses a
real session id already in the store, and that event covers strict
block. Strict block fails closed on a missing, unreadable, or corrupt
store, a git error, a timeout, and a push of more than 1000 commits.
warn and --trust-trailers still continue in those cases. CI is the
authoritative gate.

  --db PATH          the sdf serve store (default SDF_PRE_PUSH_DB; none:
                     skip in warn, block in strict block)
  --remote NAME      the remote being pushed to (the hook's first argument)
  --mode MODE        warn (default), block, or off; default SDF_PRE_PUSH,
                     then git config sdf.prePush
  --trust-trailers   with --mode block, keep the previous trailer and
                     fail-open rules

Exit 0 lets the push go on, including a path match, and including a
check that cannot run in warn or with --trust-trailers. Exit 1 is
strict block with a commit that is not covered, or a check that cannot
run. Bypass with git push --no-verify or SDF_PRE_PUSH=off.`
