package decision

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// commitExistsTimeout bounds one git invocation. A checkout whose
// .git/HEAD is a FIFO would otherwise leave cat-file running. WaitDelay
// bounds the pipes after that kill, so Wait returns. When the caller has
// a deadline, both stay inside the time still left: the command is
// shortened and WaitDelay is reserved, not added after the deadline.
// errExistsNotRun means git was not asked, or was killed before it
// answered. That is not a report that the object is absent.
const (
	commitExistsTimeout   = 2 * time.Second
	commitExistsWaitDelay = 500 * time.Millisecond
)

var errExistsNotRun = errors.New("commit exists check did not finish")

// ErrCheckoutMissing, ErrCheckoutNotGit, and ErrCommitNotInCheckout are
// the exists check on a manual commit link. Exists means the id is a
// commit object in that directory: git cat-file -t prints "commit", and
// git rev-parse --verify <id>^{commit} prints that same id. It does not
// mean the commit is authentic, and it does not fetch the object.
var (
	ErrCheckoutMissing     = errors.New("checkout does not exist")
	ErrCheckoutNotGit      = errors.New("checkout is not a git repository")
	ErrCheckoutOtherOwner  = errors.New("checkout is owned by another user; git refuses it (safe.directory)")
	ErrCommitNotInCheckout = errors.New("commit does not exist in checkout")
)

// FullCommitSHA reports whether ref is a full object id: 40 hex characters,
// or 64 for sha256. Case and surrounding space are ignored. A shorter
// prefix is not a full id and is not expanded. The result is lowercase.
func FullCommitSHA(ref string) (string, bool) {
	sha := strings.ToLower(strings.TrimSpace(ref))
	if !fullIDPattern.MatchString(sha) {
		return "", false
	}
	return sha, true
}

// CommitExists reports whether sha is a commit object in checkout.
// sha must be the full id for that repository's object format. A blob,
// tree, tag, or ref name such as HEAD is rejected. A prefix, including
// the first 40 hex characters of a sha256 id, is rejected and is not
// expanded. The checkout is a directory on this machine. The path is the
// one the caller passed, including a path a client chose.
//
// Each git invocation gets two seconds, then the process is killed.
// GIT_NO_LAZY_FETCH=1 (git 2.44) is set, and the command also passes
// -c protocol.allow=never, -c core.fsmonitor=false, and
// -c core.hooksPath=/dev/null. Git 2.39 and 2.43 ignore the environment
// variable, and a partial-clone checkout can then run core.sshCommand.
// protocol.allow=never stops that fetch.
//
// Auto-link uses this instead of `git cat-file -e`. cat-file -e succeeds
// for any object type and expands a unique abbreviation, so a 7-character
// prefix of a real commit would look present. The arguments are separate
// exec fields, with --end-of-options before the id, so a checkout path or
// an id cannot become a git flag. The peeled id has to equal sha.
func CommitExists(checkout, sha string) error {
	return commitExistsContext(context.Background(), checkout, sha)
}

func commitExistsContext(ctx context.Context, checkout, sha string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if checkout == "" || strings.HasPrefix(checkout, "-") {
		return fmt.Errorf("refusing checkout %q", checkout)
	}
	full, ok := FullCommitSHA(sha)
	if !ok {
		return fmt.Errorf("%w: ref is not a full commit id", ErrCommitNotInCheckout)
	}
	sha = full
	info, err := os.Stat(checkout)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("%w: %s", ErrCheckoutMissing, checkout)
		}
		return fmt.Errorf("checkout: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("checkout is not a directory: %s", checkout)
	}
	kind, stderr, err := gitInCheckout(ctx, checkout, "cat-file", "-t", "--end-of-options", sha)
	if err != nil {
		return mapExistsErr(err, stderr, sha, checkout)
	}
	if kind != "commit" {
		return fmt.Errorf("%w: %s is a %s, not a commit (%s)", ErrCommitNotInCheckout, sha, kind, checkout)
	}
	// cat-file -t expands a unique prefix, so a 40-hex slice of a sha256
	// id still prints "commit". The peeled id has to be the text the
	// caller passed, which is only true for the full id.
	id, stderr, err := gitInCheckout(ctx, checkout, "rev-parse", "--verify", "--end-of-options", sha+"^{commit}")
	if err != nil {
		return mapExistsErr(err, stderr, sha, checkout)
	}
	if id != sha {
		return fmt.Errorf("%w: %s (%s)", ErrCommitNotInCheckout, sha, checkout)
	}
	return nil
}

func mapExistsErr(runErr error, stderr, sha, checkout string) error {
	if errors.Is(runErr, errExistsNotRun) || errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled) || errors.Is(runErr, exec.ErrWaitDelay) {
		return fmt.Errorf("%w: commit exists check timed out: %s (%s)", errExistsNotRun, sha, checkout)
	}
	// CommandContext kills the process on the deadline. Wait then prefers
	// the signal exit over the context error, so a killed git is a timeout.
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) && !exitErr.Exited() {
		return fmt.Errorf("%w: commit exists check timed out: %s (%s)", errExistsNotRun, sha, checkout)
	}
	var execErr *exec.Error
	if errors.As(runErr, &execErr) {
		return fmt.Errorf("git: %w", runErr)
	}
	lower := strings.ToLower(stderr)
	switch {
	case strings.Contains(lower, "not a git repository"):
		return fmt.Errorf("%w: %s", ErrCheckoutNotGit, checkout)
	case strings.Contains(lower, "dubious ownership"):
		return fmt.Errorf("%w: %s", ErrCheckoutOtherOwner, checkout)
	}
	// Any other git diagnostic stays off the terminal. The caller learns
	// that this id is not a commit in the checkout, not what git printed.
	return fmt.Errorf("%w: %s (%s)", ErrCommitNotInCheckout, sha, checkout)
}

// gitInvocationLimits is the command timeout and WaitDelay for one git
// process. With no caller deadline the command gets commitExistsTimeout
// and the pipes get commitExistsWaitDelay. With a deadline, WaitDelay is
// reserved inside the time still left and the command gets what remains,
// capped at commitExistsTimeout. A deadline that cannot hold the pipe
// wait plus a short command does not start git.
func gitInvocationLimits(parent context.Context) (timeout, wait time.Duration, ok bool) {
	timeout = commitExistsTimeout
	wait = commitExistsWaitDelay
	if parent == nil {
		return timeout, wait, true
	}
	deadline, has := parent.Deadline()
	if !has {
		return timeout, wait, true
	}
	remain := time.Until(deadline)
	const minRun = 20 * time.Millisecond
	if remain < wait+minRun {
		return 0, 0, false
	}
	if remain-wait < timeout {
		timeout = remain - wait
	}
	return timeout, wait, true
}

func gitInCheckout(parent context.Context, checkout string, args ...string) (string, string, error) {
	if parent == nil {
		parent = context.Background()
	}
	if err := parent.Err(); err != nil {
		return "", "", err
	}
	timeout, wait, ok := gitInvocationLimits(parent)
	if !ok {
		return "", "", errExistsNotRun
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", gitExistsArgs(checkout, args...)...)
	cmd.WaitDelay = wait
	cmd.Env = commitExistsEnv()
	cmd.Stdin = nil
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return strings.TrimSpace(stdout.String()), strings.TrimSpace(stderr.String()), err
}

// gitExistsArgs is the global git options for one exists check, then args.
// -c is before the subcommand. The values are fixed strings, not the
// checkout path or the object id.
func gitExistsArgs(checkout string, args ...string) []string {
	argv := []string{
		"-C", checkout,
		"-c", "protocol.allow=never",
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=/dev/null",
	}
	return append(argv, args...)
}

func commitExistsEnv() []string {
	skip := map[string]bool{
		"GIT_DIR":                          true,
		"GIT_WORK_TREE":                    true,
		"GIT_OBJECT_DIRECTORY":             true,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES": true,
		"GIT_COMMON_DIR":                   true,
		"GIT_NO_LAZY_FETCH":                true,
		"LC_ALL":                           true,
		"LC_MESSAGES":                      true,
		"LANG":                             true,
	}
	var env []string
	for _, e := range stripOTLPTokenEnv(os.Environ()) {
		key, _, _ := strings.Cut(e, "=")
		if skip[key] {
			continue
		}
		env = append(env, e)
	}
	return append(env,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_NO_LAZY_FETCH=1",
		"LC_ALL=C",
	)
}

// stripOTLPTokenEnv drops SDF_OTLP_TOKEN and any SDF_OTLP_TOKEN* variable
// so a child process cannot read the receiver bearer token.
func stripOTLPTokenEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		key, _, _ := strings.Cut(e, "=")
		if strings.HasPrefix(key, "SDF_OTLP_TOKEN") {
			continue
		}
		out = append(out, e)
	}
	return out
}
