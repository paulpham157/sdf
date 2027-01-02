package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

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
	for _, key := range []string{"GIT_CONFIG_GLOBAL", "XDG_CONFIG_HOME", "CODEX_HOME", "GROK_HOME", "QWEN_HOME", "SDF_SERVER_URL", "SDF_CA_FILE", "SDF_SPKI_PIN"} {
		if err := os.Unsetenv(key); err != nil {
			fmt.Fprintf(os.Stderr, "setup tests: unset %s: %v\n", key, err)
			os.Exit(1)
		}
	}
	bin, err := buildHookSDF()
	if err != nil {
		fmt.Fprintf(os.Stderr, "setup tests: build sdf: %v\n", err)
		os.Exit(1)
	}
	if err := os.Setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		fmt.Fprintf(os.Stderr, "setup tests: set PATH: %v\n", err)
		os.Exit(1)
	}
	code := m.Run()
	if err := os.RemoveAll(home); err != nil {
		fmt.Fprintf(os.Stderr, "setup tests: %v\n", err)
	}
	os.Exit(code)
}

var (
	hookSDFOnce sync.Once
	hookSDF     string
	hookSDFErr  error
)

// buildHookSDF builds this tree's sdf once. Hook tests post through
// `sdf hook emit`, so PATH has to name this binary rather than an older
// install. The binary lives outside the temporary HOME.
func buildHookSDF() (string, error) {
	hookSDFOnce.Do(func() {
		dir, err := os.MkdirTemp("", "sdf-hook-bin-")
		if err != nil {
			hookSDFErr = err
			return
		}
		bin := filepath.Join(dir, "sdf")
		cmd := exec.Command("go", "build", "-o", bin, "./cmd/sdf")
		root, err := os.Getwd()
		if err != nil {
			hookSDFErr = err
			return
		}
		for {
			if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
				break
			}
			parent := filepath.Dir(root)
			if parent == root {
				hookSDFErr = errors.New("go.mod not found")
				return
			}
			root = parent
		}
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			hookSDFErr = fmt.Errorf("go build: %w\n%s", err, out)
			return
		}
		hookSDF = bin
	})
	return hookSDF, hookSDFErr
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
