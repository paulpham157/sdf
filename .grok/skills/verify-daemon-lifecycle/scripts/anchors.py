"""Code anchors for DaemonLifecycle.tla.

Each anchor names a model action and the code it stands for. check.py
fails with STALE when a snippet is gone or the snippets of one anchor no
longer appear in this order inside the named function. Whitespace is
collapsed before matching, so gofmt changes do not trip it.

CALL_SITES is the closed world: every non-test call that can touch
~/.sdf/sdf.pid. A new caller means the model is missing a writer.
"""

DAEMON = "internal/cli/daemon.go"
UNIX = "internal/cli/daemon_unix.go"

ANCHORS = [
    # (model action, file, function, snippets in order)
    ("SRead/TRead/RRead: one os.ReadFile of sdf.pid", DAEMON, "readDaemonState", [
        "body, err := os.ReadFile(path)",
        "if os.IsNotExist(err) { return daemonState{}, nil }",
    ]),
    ("Classify: dead pid is stale, __daemon is running, other sdf is occupied", DAEMON, "readDaemonState", [
        "if !processAlive(pid) { return daemonState{pid: pid, stale: true}, nil }",
        "if processIsOurDaemon(pid) { return daemonState{pid: pid, running: true, occupied: true}, nil }",
        "if processLooksLikeSDF(pid) {",
        "return daemonState{pid: pid, occupied: true}, nil",
    ]),
    ("Begin: start takes the lock, then startDaemonLocked", DAEMON, "startDaemonFrom", [
        "unlock, err := lockDaemonSlot(home, true)",
        "defer unlock()",
        "return startDaemonLocked(recordAs, home, opts, stdout, stderr)",
    ]),
    ("SClassify, SRmStale, CLink before Spawn, FailRm", DAEMON, "startDaemonLocked", [
        "st, err := readDaemonState(home)",
        "if st.occupied {",
        "if st.stale { _ = removePIDFile(home) }",
        "if err := claimPIDFile(home); err != nil {",
        "pid, err := startDaemon(home, opts)",
        "if err != nil { _ = removePIDFile(home)",
    ]),
    ("Begin: stop takes the lock; TClassify, TRmStale, TSignal before TRm", DAEMON, "cmdStop", [
        "unlock, err := lockDaemonSlot(home, false)",
        "if errors.Is(err, fs.ErrNotExist) {",
        "defer unlock()",
        "st, err := readDaemonState(home)",
        "if st.stale { _ = removePIDFile(home)",
        "if !st.running {",
        "if err := stopDaemon(st.pid); err != nil {",
        "_ = removePIDFile(home)",
    ]),
    ("Begin: restart takes the lock; RClassify, RSignal, RRm, RRmStale, then startDaemonLocked", DAEMON, "cmdRestart", [
        "unlock, err := lockDaemonSlot(home, true)",
        "defer unlock()",
        "st, err := readDaemonState(home)",
        "if st.running { if err := stopDaemon(st.pid); err != nil {",
        "_ = removePIDFile(home)",
        "} else if st.stale { _ = removePIDFile(home) }",
        'return startDaemonLocked("restart", home, opts, stdout, stderr)',
    ]),
    ("RemoveFile: removePIDFile removes whatever is there", DAEMON, "removePIDFile", [
        "return os.Remove(path)",
    ]),
    ("PWrite/ChildWrite: rename over sdf.pid", DAEMON, "writePIDFile", [
        "tmp, err := stagePIDFile(filepath.Dir(path), pid)",
        "if err := os.Rename(tmp, path); err != nil {",
    ]),
    ("Classify: processAlive is signal 0, zombie is dead", UNIX, "processAlive", [
        "if pid <= 0 || processIsZombie(pid) { return false }",
        "err = p.Signal(syscall.Signal(0))",
    ]),
    ("CCheck: holder is any live pid", UNIX, "processHoldsDaemonSlot", [
        "return pid > 0 && processAlive(pid)",
    ]),
    ("CLink, CRead, CCheck, CRm, MaxTries = 8", UNIX, "claimPIDFile", [
        "for attempt := 0; attempt < 8; attempt++ {",
        "tmp, err := stagePIDFile(filepath.Dir(path), os.Getpid())",
        "linkErr := os.Link(tmp, path)",
        "if linkErr == nil { return nil }",
        "body, readErr := os.ReadFile(path)",
        "if os.IsNotExist(readErr) { continue }",
        "if parseErr == nil && processHoldsDaemonSlot(pid) {",
        "if remErr := os.Remove(path); remErr != nil && !os.IsNotExist(remErr) {",
    ]),
    ("Begin, Unlock: exclusive flock on sdf.pid.lock, released by the returned func", UNIX, "lockDaemonSlot", [
        "path, err := daemonLockPath(home)",
        "f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)",
        "err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)",
        "_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)",
    ]),
    ("Signal, WaitGone: identity check, SIGTERM, wait until gone", UNIX, "stopDaemon", [
        "if !processIsOurDaemon(pid) {",
        "if err := p.Signal(syscall.SIGTERM); err != nil {",
        "for time.Now().Before(deadline) { if !processAlive(pid) { return nil }",
        "_ = p.Signal(syscall.SIGKILL)",
        "for time.Now().Before(deadline) { if !processAlive(pid) { return nil }",
        'return fmt.Errorf("pid %d did not exit", pid)',
    ]),
    ("Spawn, PWrite, Wait", UNIX, "startDaemon", [
        "if err := cmd.Start(); err != nil {",
        "if err := writePIDFile(home, pid); err != nil {",
        "deadline := time.Now().Add(1500 * time.Millisecond)",
        "if !processAlive(pid) {",
        'return 0, fmt.Errorf("daemon exited immediately',
    ]),
    ("ChildWrite: the daemon writes its own pid", UNIX, "cmdDaemon", [
        "if err := writePIDFile(home, os.Getpid()); err != nil {",
    ]),
]

# Non-test call sites under internal/ and cmd/, as "file: count".
CALL_SITES = {
    "removePIDFile(": {DAEMON: 7},
    "writePIDFile(": {DAEMON: 1, UNIX: 2},
    "claimPIDFile(": {DAEMON: 1, UNIX: 1, "internal/cli/daemon_windows.go": 1},
    "readDaemonState(": {DAEMON: 5},
    "stopDaemon(": {DAEMON: 2, UNIX: 1, "internal/cli/daemon_windows.go": 1},
    "PIDPath(": {DAEMON: 5, UNIX: 1, "internal/sdfhome/home.go": 1},
    "lockDaemonSlot(": {DAEMON: 3, UNIX: 1, "internal/cli/daemon_windows.go": 1},
    "startDaemonLocked(": {DAEMON: 3},
    "daemonLockPath(": {DAEMON: 1, UNIX: 1},
}
