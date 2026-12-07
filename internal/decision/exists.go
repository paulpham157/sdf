package decision

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// ErrCheckoutMissing, ErrCheckoutNotGit, and ErrCommitNotInCheckout are
// the exists check on a manual commit link. Exists means git cat-file -e
// found the object in that directory. It does not mean the commit is
// authentic: anyone who can write the checkout can create the object.
var (
	ErrCheckoutMissing     = errors.New("checkout does not exist")
	ErrCheckoutNotGit      = errors.New("checkout is not a git repository")
	ErrCommitNotInCheckout = errors.New("commit does not exist in checkout")
)

// FullCommitSHA reports whether ref is 40 hex characters. Case and
// surrounding space are ignored. A shorter prefix is not a full SHA and
// is not expanded. The result is lowercase.
func FullCommitSHA(ref string) (string, bool) {
	sha := strings.ToLower(strings.TrimSpace(ref))
	if !shaPattern.MatchString(sha) {
		return "", false
	}
	return sha, true
}

// CommitExists reports whether sha is an object in checkout.
// sha must be a full lowercase or uppercase 40-character SHA.
// The command is git cat-file -e. A missing git binary, or a git failure
// that is not "no such object" or "not a repository", is returned as-is.
func CommitExists(checkout, sha string) error {
	if checkout == "" || strings.HasPrefix(checkout, "-") {
		return fmt.Errorf("refusing checkout %q", checkout)
	}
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
	// Drop variables that would make git read a different object store
	// than checkout. The SHA existing somewhere else is not exists here.
	cmd := exec.Command("git", "-c", "safe.directory=*", "-C", checkout, "cat-file", "-e", sha)
	cmd.Env = commitExistsEnv()
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	var execErr *exec.Error
	if errors.As(err, &execErr) {
		return fmt.Errorf("git cat-file: %w", err)
	}
	msg := strings.TrimSpace(string(out))
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "not a git repository"):
		return fmt.Errorf("%w: %s", ErrCheckoutNotGit, checkout)
	case msg == "" || strings.Contains(lower, "not a valid object name") || strings.Contains(lower, "could not get object info"):
		// git cat-file -e exits 1 and prints nothing when the name is a
		// full SHA and the object is absent (git 2.43). Some versions
		// print "Not a valid object name" instead.
		return fmt.Errorf("%w: %s (%s)", ErrCommitNotInCheckout, strings.ToLower(sha), checkout)
	default:
		return fmt.Errorf("git cat-file: %s", msg)
	}
}

func commitExistsEnv() []string {
	skip := map[string]bool{
		"GIT_DIR":                          true,
		"GIT_WORK_TREE":                    true,
		"GIT_OBJECT_DIRECTORY":             true,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES": true,
		"GIT_COMMON_DIR":                   true,
	}
	var env []string
	for _, e := range os.Environ() {
		key, _, _ := strings.Cut(e, "=")
		if skip[key] {
			continue
		}
		env = append(env, e)
	}
	return append(env, "GIT_TERMINAL_PROMPT=0")
}
