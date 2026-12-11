package setup

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"testing"
)

// TestMain points HOME at a temporary directory and unsets the variables
// that name another config location, so no test reads or writes the
// developer's agent configs, git config, or backup journal.
func TestMain(m *testing.M) {
	pinGoBuildEnv()
	home, err := os.MkdirTemp("", "sdf-setup-home-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "setup tests: %v\n", err)
		os.Exit(1)
	}
	for key, value := range map[string]string{"HOME": home, "USERPROFILE": home} {
		if err := os.Setenv(key, value); err != nil {
			fmt.Fprintf(os.Stderr, "setup tests: set %s: %v\n", key, err)
			os.Exit(1)
		}
	}
	for _, key := range []string{"GIT_CONFIG_GLOBAL", "XDG_CONFIG_HOME", "CODEX_HOME", "GROK_HOME", "QWEN_HOME"} {
		if err := os.Unsetenv(key); err != nil {
			fmt.Fprintf(os.Stderr, "setup tests: unset %s: %v\n", key, err)
			os.Exit(1)
		}
	}
	code := m.Run()
	if err := os.RemoveAll(home); err != nil {
		fmt.Fprintf(os.Stderr, "setup tests: %v\n", err)
	}
	os.Exit(code)
}

// pinGoBuildEnv keeps the go command's caches under the inherited home. A
// test that builds sdf would otherwise fill the temporary home with a
// read-only module cache that RemoveAll cannot delete.
func pinGoBuildEnv() {
	keys := []string{"GOPATH", "GOMODCACHE", "GOCACHE", "GOENV"}
	out, err := exec.Command("go", append([]string{"env", "-json"}, keys...)...).Output()
	if err != nil {
		return
	}
	var vals map[string]string
	if json.Unmarshal(out, &vals) != nil {
		return
	}
	for _, key := range keys {
		if vals[key] == "" {
			continue
		}
		if err := os.Setenv(key, vals[key]); err != nil {
			fmt.Fprintf(os.Stderr, "setup tests: set %s: %v\n", key, err)
			os.Exit(1)
		}
	}
}
