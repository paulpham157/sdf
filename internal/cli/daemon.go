package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/paulpham157/sdf/internal/sdfhome"
)

var errDaemonRunning = errors.New("daemon already running")

// errDaemonSlotBusy is returned when another sdf start, stop or restart
// holds ~/.sdf/sdf.pid.lock for longer than daemonLockWait.
var errDaemonSlotBusy = errors.New("another sdf start, stop or restart is still running")

// daemonLockWait bounds how long a command waits for the daemon slot lock.
// The longest holder is a restart: up to 10 s in stopDaemon, 200 ms for the
// ports, and 1.5 s in startDaemon.
var daemonLockWait = 30 * time.Second

// daemonLockPath is ~/.sdf/sdf.pid.lock. Every sdf start, stop and restart
// holds an exclusive lock on it from its first read of sdf.pid to its last
// write, so their read, decision and write on sdf.pid are one critical
// section (#518). The file is never removed: a lock on a removed file would
// not exclude a command that opened the new one.
func daemonLockPath(home string) (string, error) {
	path, err := sdfhome.PIDPath(home)
	if err != nil {
		return "", err
	}
	return path + ".lock", nil
}

func cmdStart(args []string, stdout, stderr io.Writer) int {
	return startAs("start", args, stdout, stderr)
}

func startAs(recordAs string, args []string, stdout, stderr io.Writer) int {
	if code := requireDaemonOS(stderr, "start"); code != 0 {
		return code
	}
	opts, code := parseServeArgs(args, "start", stdout, stderr, true)
	if code == -1 {
		return 0
	}
	if code != 0 {
		return code
	}
	if code := checkForward("start", opts, stderr); code != 0 {
		return code
	}
	home, err := sdfhome.UserHome()
	if err != nil {
		fmt.Fprintf(stderr, "sdf start: home directory: %s\n", err)
		return 1
	}
	if err := sdfhome.EnsureLayout(home); err != nil {
		fmt.Fprintf(stderr, "sdf start: %s\n", displayErr(err))
		return 1
	}
	if opts.WriteConfig {
		if code := writeServeConfigBackedUp(recordAs, args, home, opts, stdout, stderr); code != 0 {
			return code
		}
	}
	if opts.ReadSessionsSet {
		fmt.Fprintln(stderr, "sdf serve: "+readSessionsDeprecated)
	}
	return startDaemonFrom(recordAs, home, opts, stdout, stderr)
}

// startDaemonFrom takes the daemon slot lock and starts the daemon.
func startDaemonFrom(recordAs string, home string, opts ServeOpts, stdout, stderr io.Writer) int {
	unlock, err := lockDaemonSlot(home, true)
	if err != nil {
		fmt.Fprintf(stderr, "sdf %s: %s\n", recordAs, displayErr(err))
		return 1
	}
	defer unlock()
	return startDaemonLocked(recordAs, home, opts, stdout, stderr)
}

// startDaemonLocked reads sdf.pid, claims it and spawns the daemon. The
// caller holds the daemon slot lock until this returns.
func startDaemonLocked(recordAs string, home string, opts ServeOpts, stdout, stderr io.Writer) int {
	st, err := readDaemonState(home)
	if err != nil {
		fmt.Fprintf(stderr, "sdf %s: pid file: %s\n", recordAs, displayErr(err))
		return 1
	}
	if st.occupied {
		if st.foreign {
			fmt.Fprintf(stderr, "sdf %s: pid file names live pid %d which is not an sdf daemon; remove ~/.sdf/sdf.pid if it is stale\n", recordAs, st.pid)
			return 1
		}
		fmt.Fprintf(stderr, "sdf %s: daemon already running (pid %d)\n", recordAs, st.pid)
		return 1
	}
	if st.stale {
		_ = removePIDFile(home)
	}
	// Claim the pid file before spawning so concurrent starts cannot both
	// pass the alive check and both launch a child. The name appears only
	// once the pid is already written.
	if err := claimPIDFile(home); err != nil {
		if errors.Is(err, errDaemonRunning) {
			fmt.Fprintf(stderr, "sdf %s: %s\n", recordAs, err)
			return 1
		}
		fmt.Fprintf(stderr, "sdf %s: claim pid: %s\n", recordAs, displayErr(err))
		return 1
	}
	if err := writeForwardState(home, opts); err != nil {
		_ = removePIDFile(home)
		fmt.Fprintf(stderr, "sdf %s: %s\n", recordAs, displayErr(err))
		return 1
	}
	pid, err := startDaemon(home, opts)
	if err != nil {
		_ = removePIDFile(home)
		fmt.Fprintf(stderr, "sdf %s: %s\n", recordAs, displayErr(err))
		return 1
	}
	db := opts.DBPath
	logPath, _ := sdfhome.FullLogPath(home)
	if opts.Forward {
		fmt.Fprintf(stdout, "started sdf daemon pid=%d mode=forward log=%s\n", pid, logPath)
		return 0
	}
	fmt.Fprintf(stdout, "started sdf daemon pid=%d db=%s log=%s\n", pid, db, logPath)
	return 0
}

func cmdStop(args []string, stdout, stderr io.Writer) int {
	if code := requireDaemonOS(stderr, "stop"); code != 0 {
		return code
	}
	for _, arg := range args {
		switch arg {
		case "--help", "-h":
			fmt.Fprintln(stdout, "usage: sdf stop")
			fmt.Fprintln(stdout, "Stop the sdf daemon recorded in ~/.sdf/sdf.pid.")
			fmt.Fprintln(stdout, "Exit 1 if nothing is running or the PID file is stale.")
			return 0
		default:
			unrecognizedArgs(stderr, arg)
			return 2
		}
	}
	home, err := sdfhome.UserHome()
	if err != nil {
		fmt.Fprintf(stderr, "sdf stop: home directory: %s\n", err)
		return 1
	}
	unlock, err := lockDaemonSlot(home, false)
	if errors.Is(err, fs.ErrNotExist) {
		// No ~/.sdf, so no sdf.pid and no daemon to stop.
		fmt.Fprintln(stderr, "sdf stop: daemon is not running")
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "sdf stop: %s\n", displayErr(err))
		return 1
	}
	defer unlock()
	st, err := readDaemonState(home)
	if err != nil {
		fmt.Fprintf(stderr, "sdf stop: pid file: %s\n", displayErr(err))
		return 1
	}
	if st.foreign {
		fmt.Fprintf(stderr, "sdf stop: pid %d is not an sdf daemon; refusing to signal it\n", st.pid)
		return 1
	}
	if st.stale {
		_ = removePIDFile(home)
		fmt.Fprintln(stderr, "sdf stop: stale pid file (process not running); removed it")
		return 1
	}
	if !st.running {
		fmt.Fprintln(stderr, "sdf stop: daemon is not running")
		return 1
	}
	if err := stopDaemon(st.pid); err != nil {
		fmt.Fprintf(stderr, "sdf stop: %s\n", displayErr(err))
		return 1
	}
	_ = removePIDFile(home)
	fmt.Fprintf(stdout, "stopped sdf daemon pid=%d\n", st.pid)
	return 0
}

func cmdStatus(args []string, stdout, stderr io.Writer) int {
	if code := requireDaemonOS(stderr, "status"); code != 0 {
		return code
	}
	for _, arg := range args {
		switch arg {
		case "--help", "-h":
			fmt.Fprintln(stdout, "usage: sdf status")
			fmt.Fprintln(stdout, "Print whether the sdf daemon is running and where PID, DB, and logs live.")
			fmt.Fprintln(stdout, "Exit 0 when running, 1 when not (including a stale pid file).")
			return 0
		default:
			unrecognizedArgs(stderr, arg)
			return 2
		}
	}
	home, err := sdfhome.UserHome()
	if err != nil {
		fmt.Fprintf(stderr, "sdf status: home directory: %s\n", err)
		return 1
	}
	pidPath, _ := sdfhome.PIDPath(home)
	logPath, _ := sdfhome.FullLogPath(home)
	errLog, _ := sdfhome.ErrorLogPath(home)
	dbPath, _ := sdfhome.DefaultDBPath(home)
	cfgPath, _ := sdfhome.ServeConfigPath(home)
	fromConfig := false
	if cfg, err := loadServeConfig(cfgPath, ServeOpts{DBPath: dbPath}); err == nil && cfg.DBSet {
		dbPath = cfg.DBPath
		fromConfig = true
	}
	dbPath = resolveServeDB(dbPath, false, fromConfig)
	st, err := readDaemonState(home)
	if err != nil {
		fmt.Fprintf(stderr, "sdf status: pid file: %s\n", displayErr(err))
		return 1
	}
	fmt.Fprintf(stdout, "pid_file=%s\n", pidPath)
	fmt.Fprintf(stdout, "db=%s\n", dbPath)
	fmt.Fprintf(stdout, "log=%s\n", logPath)
	fmt.Fprintf(stdout, "error_log=%s\n", errLog)
	if st.running {
		writeForwardStatus(stdout, home)
		fmt.Fprintf(stdout, "status=running pid=%d\n", st.pid)
		return 0
	}
	if st.foreign {
		fmt.Fprintf(stdout, "status=foreign pid=%d (live process is not an sdf daemon)\n", st.pid)
		return 1
	}
	if st.stale {
		fmt.Fprintf(stdout, "status=stale pid=%d (process not running)\n", st.pid)
		return 1
	}
	fmt.Fprintln(stdout, "status=stopped")
	return 1
}

func cmdRestart(args []string, stdout, stderr io.Writer) int {
	if code := requireDaemonOS(stderr, "restart"); code != 0 {
		return code
	}
	for i, arg := range args {
		if arg == "--help" || arg == "-h" {
			fmt.Fprintln(stdout, "usage: sdf restart [serve flags...] [--write-config]")
			fmt.Fprintln(stdout, "Stop the daemon if it is running, then start it with the given flags.")
			fmt.Fprintln(stdout, "--write-config writes serve.json before the stop, after a pid file that")
			fmt.Fprintln(stdout, "cannot be read and a process that is not sdf have been refused. A backup")
			fmt.Fprintln(stdout, "that cannot be made leaves the running daemon alone.")
			return 0
		}
		_ = i
	}
	opts, code := parseServeArgs(args, "restart", stdout, stderr, true)
	if code == -1 {
		return 0
	}
	if code != 0 {
		return code
	}
	if code := checkForward("restart", opts, stderr); code != 0 {
		return code
	}
	home, err := sdfhome.UserHome()
	if err != nil {
		fmt.Fprintf(stderr, "sdf restart: home directory: %s\n", err)
		return 1
	}
	// One lock covers the stop and the start, so no other start can claim
	// the slot between them, and this restart never removes a pid file that
	// another command wrote after the read below.
	unlock, err := lockDaemonSlot(home, true)
	if err != nil {
		fmt.Fprintf(stderr, "sdf restart: %s\n", displayErr(err))
		return 1
	}
	defer unlock()
	// A pid file that cannot be read, and a live process that is not sdf,
	// are refused before any write. The machine stays as it was.
	st, err := readDaemonState(home)
	if err != nil {
		fmt.Fprintf(stderr, "sdf restart: pid file: %s\n", displayErr(err))
		return 1
	}
	if st.foreign {
		fmt.Fprintf(stderr, "sdf restart: pid %d is not an sdf daemon; refusing to signal it\n", st.pid)
		return 1
	}
	// start used to make the layout on every restart, including one that
	// does not write serve.json. A layout that cannot be made is reported
	// before the daemon is stopped.
	if err := sdfhome.EnsureLayout(home); err != nil {
		fmt.Fprintf(stderr, "sdf restart: %s\n", displayErr(err))
		return 1
	}
	if opts.WriteConfig {
		// The backup has to succeed before the stop. A journal that cannot
		// be written then leaves the running daemon and serve.json as they were.
		if code := writeServeConfigBackedUp("restart", args, home, opts, stdout, stderr); code != 0 {
			return code
		}
	}
	if st.running {
		if err := stopDaemon(st.pid); err != nil {
			fmt.Fprintf(stderr, "sdf restart: stop: %s\n", displayErr(err))
			return 1
		}
		_ = removePIDFile(home)
		fmt.Fprintf(stdout, "stopped sdf daemon pid=%d\n", st.pid)
		// Brief pause so listeners can release ports.
		time.Sleep(200 * time.Millisecond)
	} else if st.stale {
		_ = removePIDFile(home)
	}
	return startDaemonLocked("restart", home, opts, stdout, stderr)
}

// writeServeConfigBackedUp replaces ~/.sdf/config/serve.json through one
// backup run. A file that already has these bytes records no set. The
// caller has parsed args; this does not read the daemon pid file.
func writeServeConfigBackedUp(recordAs string, args []string, home string, opts ServeOpts, stdout, stderr io.Writer) int {
	if err := sdfhome.EnsureLayout(home); err != nil {
		fmt.Fprintf(stderr, "sdf %s: %s\n", recordAs, displayErr(err))
		return 1
	}
	cfgPath, err := sdfhome.ServeConfigPath(home)
	if err != nil {
		fmt.Fprintf(stderr, "sdf %s: %s\n", recordAs, err)
		return 1
	}
	run, err := beginBackup(append([]string{recordAs}, args...))
	if err != nil {
		fmt.Fprintf(stderr, "sdf %s: write config: %s\n", recordAs, displayErr(err))
		return 1
	}
	if err := writeServeConfig(run, cfgPath, opts); err != nil {
		fmt.Fprintf(stderr, "sdf %s: write config: %s\n", recordAs, displayErr(err))
		return closeBackup(run, recordAs, 1, stdout, stderr)
	}
	fmt.Fprintf(stdout, "wrote %s\n", cfgPath)
	return closeBackup(run, recordAs, 0, stdout, stderr)
}

// daemonState is the interpreted contents of ~/.sdf/sdf.pid.
type daemonState struct {
	pid      int
	running  bool // confirmed sdf __daemon
	occupied bool // any live process named by the pid file
	stale    bool // file present, process gone
	foreign  bool // live process that is not sdf / not our daemon
}

func readDaemonState(home string) (daemonState, error) {
	path, err := sdfhome.PIDPath(home)
	if err != nil {
		return daemonState{}, err
	}
	body, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return daemonState{}, nil
		}
		return daemonState{}, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(body)))
	if err != nil || pid <= 0 {
		return daemonState{stale: true}, nil
	}
	if !processAlive(pid) {
		return daemonState{pid: pid, stale: true}, nil
	}
	if processIsOurDaemon(pid) {
		return daemonState{pid: pid, running: true, occupied: true}, nil
	}
	if processLooksLikeSDF(pid) {
		// Concurrent sdf start claimer (or other sdf CLI) still alive.
		return daemonState{pid: pid, occupied: true}, nil
	}
	return daemonState{pid: pid, occupied: true, foreign: true}, nil
}

func removePIDFile(home string) error {
	path, err := sdfhome.PIDPath(home)
	if err != nil {
		return err
	}
	return os.Remove(path)
}

func writePIDFile(home string, pid int) error {
	path, err := sdfhome.PIDPath(home)
	if err != nil {
		return err
	}
	tmp, err := stagePIDFile(filepath.Dir(path), pid)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// stagePIDFile writes pid into a new temp file in dir. Callers link or
// rename it into place. The temp name is unique, so two publishers do not
// rename one shared sdf.pid.tmp out from under each other.
func stagePIDFile(dir string, pid int) (string, error) {
	f, err := os.CreateTemp(dir, "sdf.pid.*.tmp")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	_, writeErr := fmt.Fprintf(f, "%d\n", pid)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(tmp)
		if writeErr != nil {
			return "", writeErr
		}
		return "", closeErr
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}
