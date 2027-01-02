# Windows daemon

On Windows, `sdf start` detaches the OTLP/HTTP receiver, `sdf status` reports it, and `GET http://127.0.0.1:4318/health` returns `{"status":"ok"}`. Closing the console that ran `sdf start` leaves that health check succeeding. `sdf stop` stops the daemon: `sdf status` then exits 1 and the health check no longer succeeds. `sdf stop` does not kill a live process whose command line is not this `sdf` daemon.

## Sub-features

- `start-status-health` runs `sdf install`, `sdf start`, and `sdf status` under a throwaway `HOME` and `USERPROFILE`. Start returns 0, status exits 0 and prints `status=running`, and `GET http://127.0.0.1:4318/health` returns `{"status":"ok"}`.
- `console-close` runs `sdf start` inside `cmd.exe /c`, so the starting console exits. After that console is gone, the same health check still returns `{"status":"ok"}`.
- `stop-health` starts the daemon, then runs `sdf stop`. Stop returns 0, `sdf status` exits 1, and the health check no longer succeeds.
- `foreign-pid` writes a live `ping -t 127.0.0.1` pid into the throwaway `sdf.pid`. `sdf stop` refuses it, exits non-zero, and leaves that ping process alive.

## How to get to it (user POV)

- On Windows, run `sdf start` in a console. The command returns. `sdf status` shows the daemon. Open `http://127.0.0.1:4318/health`.
- Close that console. The health check still succeeds.
- Run `sdf stop`. `sdf status` reports the daemon is not running. The health check fails.
- If `~/.sdf/sdf.pid` names some other live process, `sdf stop` refuses and leaves that process running.

## Driving it with drive-windows-daemon

Preconditions:

- `$VERIFY_SDF_BIN` is the binary this run built for the host that will execute it.
- `$VERIFY_SDF_EVIDENCE` exists.
- `curl` and `tasklist` are on `PATH` for a Windows drive.
- The drive sets `HOME` and `USERPROFILE` to a temp directory. It does not open the owner's real sdf home.
- Default port is `4318`. `VERIFY_SDF_PORT` overrides it only when that default cannot be used. Ports 4317 and 4320 stay unused.

- **Host.** The drive records `uname -s` in `host.txt`. On a host that is not Windows it writes `result.txt` as `unrun: this host is <os>, not Windows; Windows daemon runtime was not driven` and exits 2. That unrun is not a pass.
- **One feature.** Run `.grok/skills/verify-sdf/scripts/drive-windows-daemon.sh <feature>` with a name from Sub-features. On Windows the script exits 0 only when that feature's checks pass. `result.txt` is `pass`.
- **Commands.** `command.txt` lists every argv in order. `exit-code.txt` has one status per line in the same order.
- **Health.** The drive keeps the response headers and body of each health check.

## Gotchas

- A Mac `sdf start`, a Windows cross-compile, and a docs read do not show these features. Mark a Windows runtime criterion shown only from a Windows run of this drive, or from the Windows CI job that runs `TestWindows`.
- Do not bind 4317, 4318, or 4320 on a developer Mac. This drive does not start a daemon on a host that is not Windows.
- `os.UserHomeDir` on Windows reads `USERPROFILE`. Setting only `HOME` would still open the real Windows profile.
- The sealed tests `TestWindowsDaemonStartStopStatusAndRestart` and `TestWindowsDaemonStopRefusesForeignPID` use a free port, not 4318. This drive uses 4318 because that is the user path.
- Cleanup runs `sdf stop` against the throwaway home and kills only the foreign ping this drive started. It does not kill by process name.
- The script deletes its temp home on exit, including on failure. The proof that remains is the evidence directory.
