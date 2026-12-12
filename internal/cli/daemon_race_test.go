//go:build unix

package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Regression tests for #518: sdf start, sdf stop and sdf restart race on
// ~/.sdf/sdf.pid. Each test runs the real binary against one throwaway
// HOME, as the finding was reproduced, and checks the two promises of
// .grok/skills/verify-daemon-lifecycle: at most one daemon runs, and once
// the commands are done sdf.pid names the daemon that runs.

type daemonHome struct {
	t    *testing.T
	bin  string
	home string
	env  []string
	args []string
}

func newDaemonHome(t *testing.T) *daemonHome {
	t.Helper()
	h := &daemonHome{t: t, bin: daemonBinary(t), home: t.TempDir()}
	h.env = append(os.Environ(), "HOME="+h.home)
	h.args = []string{
		"--no-ui",
		"--port", freeDaemonPort(t),
		"--grpc-port", freeDaemonPort(t),
		"--ui-addr", "127.0.0.1:" + freeDaemonPort(t),
	}
	if out, err := h.cmd("install").CombinedOutput(); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	t.Cleanup(h.killAll)
	return h
}

func (h *daemonHome) cmd(args ...string) *exec.Cmd {
	c := exec.Command(h.bin, args...)
	c.Env = h.env
	return c
}

func (h *daemonHome) pidPath() string { return filepath.Join(h.home, ".sdf", "sdf.pid") }

// liveDaemons lists the sdf __daemon processes of this HOME. Their argv
// carries --db under this HOME, so other tests' daemons do not match.
func (h *daemonHome) liveDaemons() []int {
	h.t.Helper()
	out, err := exec.Command("ps", "-eo", "pid=,stat=,args=").Output()
	if err != nil {
		h.t.Fatalf("ps: %v", err)
	}
	var pids []int
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || strings.HasPrefix(f[1], "Z") {
			continue
		}
		args := strings.Join(f[2:], " ")
		if !strings.Contains(args, "__daemon") || !strings.Contains(args, h.home) {
			continue
		}
		if pid, err := strconv.Atoi(f[0]); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

// pidFile returns the pid in sdf.pid, or 0 when there is no file.
func (h *daemonHome) pidFile() int {
	h.t.Helper()
	body, err := os.ReadFile(h.pidPath())
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		h.t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(body)))
	if err != nil {
		h.t.Fatalf("sdf.pid = %q", body)
	}
	return pid
}

// writeStalePID points sdf.pid at a process that has exited and been reaped.
func (h *daemonHome) writeStalePID() {
	h.t.Helper()
	c := exec.Command("true")
	if err := c.Run(); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.pidPath(), []byte(strconv.Itoa(c.ProcessState.Pid())+"\n"), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

// checkSlot asserts both promises after the commands are done: at most
// one daemon, and sdf.pid names it. It returns the daemon pid or 0.
func (h *daemonHome) checkSlot(round int, outs []string) int {
	h.t.Helper()
	live := h.liveDaemons()
	file := h.pidFile()
	switch {
	case len(live) > 1:
		h.t.Fatalf("round %d: %d daemons alive %v, sdf.pid=%d\n%s", round, len(live), live, file, strings.Join(outs, "\n"))
	case len(live) == 1 && file != live[0]:
		h.t.Fatalf("round %d: daemon %d runs but sdf.pid=%d\n%s", round, live[0], file, strings.Join(outs, "\n"))
	case len(live) == 1:
		return live[0]
	}
	return 0
}

func (h *daemonHome) killAll() {
	for _, pid := range h.liveDaemons() {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

// race runs every command at once and returns their exit codes and output.
func (h *daemonHome) race(cmds ...[]string) ([]int, []string) {
	return h.raceAfter(nil, cmds...)
}

// raceAfter is race with command i launched delays[i] after the others.
func (h *daemonHome) raceAfter(delays []time.Duration, cmds ...[]string) ([]int, []string) {
	codes := make([]int, len(cmds))
	outs := make([]string, len(cmds))
	var ready, done sync.WaitGroup
	gate := make(chan struct{})
	for i, args := range cmds {
		ready.Add(1)
		done.Add(1)
		go func(i int, args []string) {
			defer done.Done()
			c := h.cmd(args...)
			ready.Done()
			<-gate
			if i < len(delays) {
				time.Sleep(delays[i])
			}
			out, err := c.CombinedOutput()
			outs[i] = args[0] + ": " + strings.TrimSpace(string(out))
			if ee, ok := err.(*exec.ExitError); ok {
				codes[i] = ee.ExitCode()
			} else if err != nil {
				codes[i] = -1
				outs[i] += " (" + err.Error() + ")"
			}
		}(i, args)
	}
	ready.Wait()
	close(gate)
	done.Wait()
	return codes, outs
}

func (h *daemonHome) stopClean(round int) {
	h.t.Helper()
	if out, err := h.cmd("stop").CombinedOutput(); err != nil {
		h.t.Fatalf("round %d: stop: %v\n%s", round, err, out)
	}
	if live := h.liveDaemons(); len(live) != 0 {
		h.t.Fatalf("round %d: daemons %v alive after stop", round, live)
	}
	if pid := h.pidFile(); pid != 0 {
		h.t.Fatalf("round %d: sdf.pid=%d after stop", round, pid)
	}
}

// F1: four starts on a stale sdf.pid. Before the lock, a second start
// removed the first one's claim and spawned a second daemon in 7 of 10
// rounds; that daemon died on the busy port, its start removed sdf.pid,
// and the first daemon ran with no pid file.
func TestDaemonConcurrentStartsOnStalePIDFile(t *testing.T) {
	h := newDaemonHome(t)
	start := append([]string{"start"}, h.args...)
	for round := 1; round <= 3; round++ {
		h.writeStalePID()
		codes, outs := h.race(start, start, start, start)
		winners := 0
		for i, code := range codes {
			if code == 0 {
				winners++
				continue
			}
			if !strings.Contains(outs[i], "already running") {
				t.Fatalf("round %d: loser %d: %s", round, i, outs[i])
			}
		}
		if winners != 1 {
			t.Fatalf("round %d: %d starts succeeded, want 1\n%s", round, winners, strings.Join(outs, "\n"))
		}
		if h.checkSlot(round, outs) == 0 {
			t.Fatalf("round %d: no daemon after a successful start\n%s", round, strings.Join(outs, "\n"))
		}
		h.stopClean(round)
	}
}

// F2: a stop and a start while a daemon runs. Before the lock, the stop
// could remove the pid file of the daemon the start had just spawned: the
// start read the pid after the daemon exited and before the stop's next
// 50 ms poll. Each round launches the start a little later after the stop,
// so some round lands in that window.
func TestDaemonStopAndStartRace(t *testing.T) {
	h := newDaemonHome(t)
	start := append([]string{"start"}, h.args...)
	for round := 1; round <= 6; round++ {
		if out, err := h.cmd(start...).CombinedOutput(); err != nil {
			t.Fatalf("round %d: start: %v\n%s", round, err, out)
		}
		delay := time.Duration(round-1) * 20 * time.Millisecond
		_, outs := h.raceAfter([]time.Duration{0, delay}, []string{"stop"}, start)
		if h.checkSlot(round, outs) != 0 {
			h.stopClean(round)
		}
	}
}

// F3: a restart and a start on a stale sdf.pid. Before the lock, the
// restart's stale removal could delete the start's claim, and both spawned.
func TestDaemonRestartAndStartOnStalePIDFile(t *testing.T) {
	h := newDaemonHome(t)
	start := append([]string{"start"}, h.args...)
	restart := append([]string{"restart"}, h.args...)
	for round := 1; round <= 3; round++ {
		h.writeStalePID()
		codes, outs := h.race(restart, start, start)
		winners := 0
		for _, code := range codes {
			if code == 0 {
				winners++
			}
		}
		if winners == 0 {
			t.Fatalf("round %d: no command started the daemon\n%s", round, strings.Join(outs, "\n"))
		}
		if h.checkSlot(round, outs) == 0 {
			t.Fatalf("round %d: no daemon\n%s", round, strings.Join(outs, "\n"))
		}
		h.stopClean(round)
	}
}

// A start waits while another command holds ~/.sdf/sdf.pid.lock and acts
// only after it is released, on what sdf.pid holds then. The daemon child
// does not inherit the lock, so a later stop does not wait for it.
func TestDaemonStartWaitsForSlotLock(t *testing.T) {
	h := newDaemonHome(t)
	h.writeStalePID()
	stale := h.pidFile()
	lockPath := h.pidPath() + ".lock"
	f, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	start := h.cmd(append([]string{"start"}, h.args...)...)
	var out strings.Builder
	start.Stdout = &out
	start.Stderr = &out
	if err := start.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- start.Wait() }()
	select {
	case err := <-exited:
		t.Fatalf("start did not wait for the lock: %v\n%s", err, out.String())
	case <-time.After(700 * time.Millisecond):
	}
	if got := h.pidFile(); got != stale {
		t.Fatalf("start changed sdf.pid to %d while the lock was held (stale %d)", got, stale)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("start: %v\n%s", err, out.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("start still waiting after the lock was released")
	}
	if h.checkSlot(1, []string{out.String()}) == 0 {
		t.Fatalf("no daemon after start\n%s", out.String())
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("lock still held while only the daemon runs: %v", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("lock file mode %o, want 600", perm)
	}
	h.stopClean(1)
}
