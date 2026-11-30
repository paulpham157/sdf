package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// serveProc is one `sdf serve` child.
type serveProc struct {
	cmd    *exec.Cmd
	url    string
	stderr *strings.Builder
}

// startServe builds nothing. bin is the sdf binary. raised sets an
// explicit connection cap, per-address cap, per-token cap, and a larger
// in-flight budget so a saturated run is not stopped by the defaults.
func startServe(bin, dbPath string, raised bool) (*serveProc, error) {
	var last error
	for attempt := 0; attempt < 5; attempt++ {
		httpPort, err := freePort()
		if err != nil {
			return nil, err
		}
		grpcPort, err := freePort()
		if err != nil {
			return nil, err
		}
		args := []string{
			"serve", "--no-ui",
			"--host", "127.0.0.1",
			"--port", httpPort,
			"--grpc-port", grpcPort,
			"--db", dbPath,
		}
		if raised {
			args = append(args,
				"--max-conns=4096",
				"--max-conns-per-ip=4096",
				"--max-conns-per-token=4096",
				"--max-inflight-bytes=268435456",
			)
		}
		cmd := exec.Command(bin, args...)
		cmd.Dir = filepath.Dir(dbPath)
		cmd.Env = benchEnv()
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		stderr, err := cmd.StderrPipe()
		if err != nil {
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		sp := &serveProc{cmd: cmd, stderr: &strings.Builder{}}
		errc := make(chan error, 1)
		go func() {
			_, _ = io.Copy(sp.stderr, io.LimitReader(stderr, 4096))
			_, _ = io.Copy(io.Discard, stderr)
		}()
		go func() {
			errc <- waitListen(stdout, sp)
		}()
		select {
		case err := <-errc:
			if err != nil {
				_ = stopProcess(cmd)
				last = fmt.Errorf("sdf serve: %w (stderr: %s)", err, oneLine(sp.stderr.String(), 200))
				continue
			}
			return sp, nil
		case <-time.After(15 * time.Second):
			_ = stopProcess(cmd)
			last = fmt.Errorf("sdf serve: no listen line after 15s (stderr: %s)", oneLine(sp.stderr.String(), 200))
		}
	}
	return nil, last
}

// waitListen reads stdout until the listen line, then keeps reading until
// EOF so the pipe cannot fill. It returns when the line has been parsed.
func waitListen(stdout io.Reader, sp *serveProc) error {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	found := make(chan error, 1)
	go func() {
		sent := false
		for sc.Scan() {
			if sent {
				continue
			}
			line := sc.Text()
			const prefix = "OTLP/HTTP listening on "
			i := strings.Index(line, prefix)
			if i < 0 {
				continue
			}
			rest := strings.TrimSpace(line[i+len(prefix):])
			fields := strings.Fields(rest)
			if len(fields) == 0 {
				found <- fmt.Errorf("listen line %q", line)
				sent = true
				continue
			}
			sp.url = strings.TrimRight(fields[0], "/")
			found <- nil
			sent = true
		}
		if !sent {
			if err := sc.Err(); err != nil {
				found <- err
				return
			}
			found <- fmt.Errorf("process exited before listening")
		}
	}()
	return <-found
}

func (s *serveProc) stop() {
	if s == nil || s.cmd == nil {
		return
	}
	_ = stopProcess(s.cmd)
}

func (s *serveProc) pid() int {
	if s == nil || s.cmd == nil || s.cmd.Process == nil {
		return 0
	}
	return s.cmd.Process.Pid
}

func stopProcess(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		return nil
	}
}

func freePort() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	return port, err
}

// benchEnv is the child environment. SDF_* is stripped so a caller's
// token or connection cap cannot change the run. CGO is irrelevant to
// the already-built binary and is left alone here.
func benchEnv() []string {
	var out []string
	for _, e := range os.Environ() {
		key, _, ok := strings.Cut(e, "=")
		if !ok {
			continue
		}
		if strings.HasPrefix(key, "SDF_") {
			continue
		}
		out = append(out, e)
	}
	return out
}

func cgoEnv() []string {
	var out []string
	for _, e := range os.Environ() {
		key, _, ok := strings.Cut(e, "=")
		if !ok || key == "CGO_ENABLED" {
			continue
		}
		out = append(out, e)
	}
	return append(out, "CGO_ENABLED=0")
}
