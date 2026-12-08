package cli

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/paulpham157/sdf/internal/sdfhome"
)

func cmdStart(args []string, stdout, stderr io.Writer) int {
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
	home, err := sdfhome.UserHome()
	if err != nil {
		fmt.Fprintf(stderr, "sdf start: home directory: %s\n", err)
		return 1
	}
	if err := sdfhome.EnsureLayout(home); err != nil {
		fmt.Fprintf(stderr, "sdf start: %s\n", displayErr(err))
		return 1
	}
	if opts.writeConfig {
		cfgPath, err := sdfhome.ServeConfigPath(home)
		if err != nil {
			fmt.Fprintf(stderr, "sdf start: %s\n", err)
			return 1
		}
		if err := writeServeConfig(cfgPath, opts); err != nil {
			fmt.Fprintf(stderr, "sdf start: write config: %s\n", displayErr(err))
			return 1
		}
		fmt.Fprintf(stdout, "wrote %s\n", cfgPath)
	}
	alive, pid, stale, err := readDaemonState(home)
	if err != nil {
		fmt.Fprintf(stderr, "sdf start: pid file: %s\n", displayErr(err))
		return 1
	}
	if alive {
		fmt.Fprintf(stderr, "sdf start: daemon already running (pid %d)\n", pid)
		return 1
	}
	if stale {
		_ = removePIDFile(home)
	}
	pid, err = startDaemon(home, opts)
	if err != nil {
		fmt.Fprintf(stderr, "sdf start: %s\n", displayErr(err))
		return 1
	}
	db := opts.DBPath
	logPath, _ := sdfhome.FullLogPath(home)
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
	alive, pid, stale, err := readDaemonState(home)
	if err != nil {
		fmt.Fprintf(stderr, "sdf stop: pid file: %s\n", displayErr(err))
		return 1
	}
	if stale {
		_ = removePIDFile(home)
		fmt.Fprintln(stderr, "sdf stop: stale pid file (process not running); removed it")
		return 1
	}
	if !alive {
		fmt.Fprintln(stderr, "sdf stop: daemon is not running")
		return 1
	}
	if err := stopDaemon(pid); err != nil {
		fmt.Fprintf(stderr, "sdf stop: %s\n", displayErr(err))
		return 1
	}
	_ = removePIDFile(home)
	fmt.Fprintf(stdout, "stopped sdf daemon pid=%d\n", pid)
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
	if cfg, err := loadServeConfig(cfgPath, serveOpts{DBPath: dbPath}); err == nil && cfg.DBPath != "" {
		dbPath = cfg.DBPath
	}
	alive, pid, stale, err := readDaemonState(home)
	if err != nil {
		fmt.Fprintf(stderr, "sdf status: pid file: %s\n", displayErr(err))
		return 1
	}
	fmt.Fprintf(stdout, "pid_file=%s\n", pidPath)
	fmt.Fprintf(stdout, "db=%s\n", dbPath)
	fmt.Fprintf(stdout, "log=%s\n", logPath)
	fmt.Fprintf(stdout, "error_log=%s\n", errLog)
	if alive {
		fmt.Fprintf(stdout, "status=running pid=%d\n", pid)
		return 0
	}
	if stale {
		fmt.Fprintf(stdout, "status=stale pid=%d (process not running)\n", pid)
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
			return 0
		}
		_ = i
	}
	home, err := sdfhome.UserHome()
	if err != nil {
		fmt.Fprintf(stderr, "sdf restart: home directory: %s\n", err)
		return 1
	}
	alive, pid, stale, err := readDaemonState(home)
	if err != nil {
		fmt.Fprintf(stderr, "sdf restart: pid file: %s\n", displayErr(err))
		return 1
	}
	if alive {
		if err := stopDaemon(pid); err != nil {
			fmt.Fprintf(stderr, "sdf restart: stop: %s\n", displayErr(err))
			return 1
		}
		_ = removePIDFile(home)
		fmt.Fprintf(stdout, "stopped sdf daemon pid=%d\n", pid)
		// Brief pause so listeners can release ports.
		time.Sleep(200 * time.Millisecond)
	} else if stale {
		_ = removePIDFile(home)
	}
	return cmdStart(args, stdout, stderr)
}

func readDaemonState(home string) (alive bool, pid int, stale bool, err error) {
	path, err := sdfhome.PIDPath(home)
	if err != nil {
		return false, 0, false, err
	}
	body, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, 0, false, nil
		}
		return false, 0, false, err
	}
	pid, err = strconv.Atoi(strings.TrimSpace(string(body)))
	if err != nil || pid <= 0 {
		return false, 0, true, nil
	}
	if processAlive(pid) {
		return true, pid, false, nil
	}
	return false, pid, true, nil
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
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(pid)+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
