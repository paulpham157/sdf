package cli_test

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

var (
	daemonBinOnce sync.Once
	daemonBinPath string
	daemonBinErr  error
)

func daemonBinary(t *testing.T) string {
	t.Helper()
	daemonBinOnce.Do(func() {
		root, err := findModuleRoot()
		if err != nil {
			daemonBinErr = err
			return
		}
		dir, err := os.MkdirTemp("", "sdf-daemon-bin-*")
		if err != nil {
			daemonBinErr = err
			return
		}
		name := "sdf"
		if runtime.GOOS == "windows" {
			name = "sdf.exe"
		}
		daemonBinPath = filepath.Join(dir, name)
		cmd := exec.Command("go", "build", "-o", daemonBinPath, "./cmd/sdf")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		out, err := cmd.CombinedOutput()
		if err != nil {
			daemonBinErr = err
			daemonBinPath = string(out)
		}
	})
	if daemonBinErr != nil {
		t.Fatalf("build sdf: %v\n%s", daemonBinErr, daemonBinPath)
	}
	return daemonBinPath
}

func findModuleRoot() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", os.ErrNotExist
		}
		dir = parent
	}
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port
}
