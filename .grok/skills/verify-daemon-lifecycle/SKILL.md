---
name: verify-daemon-lifecycle
description: "Model-check the sdf daemon slot (~/.sdf/sdf.pid) with TLA+: sdf start, sdf stop, sdf restart and the sdf __daemon child, in every order of their steps. Promises: at most one daemon runs, and when the commands are done sdf.pid names the daemon that runs. Use after any change to internal/cli/daemon.go or internal/cli/daemon_unix.go, or to anything that reads, writes, claims or removes sdf.pid or takes its lock (~/.sdf/sdf.pid.lock)."
---

# Verify the daemon lifecycle

`sdf start`, `sdf stop` and `sdf restart` share one file, `~/.sdf/sdf.pid`. Two of them can run at once: two terminals, an agent hook, a script after a reboot. Each command reads the file, looks at the process table, then removes, links or renames the file. Since #518 each command does that while it holds an exclusive `flock` on `~/.sdf/sdf.pid.lock`. The bad cases are orders of those steps that a test with real processes hits only by luck. This skill checks a TLA+ model of those steps in every order, inside a small scope, with the TLC model checker.

## The promises

| Promise | Plain statement | Harm when broken |
| --- | --- | --- |
| `AtMostOneDaemon` | At most one `sdf __daemon` is alive at any moment. This is the promise in the comment at `daemon.go:103-105`. | Two daemons fight over the ports and the store. The loser exits, and its `sdf start` then deletes `sdf.pid` (`daemon.go:116`), which can leave the winner orphaned. |
| `NoOrphan` | When no command is running and every new daemon has written its pid, `sdf.pid` names every live daemon. | `sdf status` says `status=stopped` while a daemon runs. `sdf stop` cannot stop it, and the next `sdf start` spawns a daemon that dies on the busy port. |
| `LockHeldByRunningCommand` | Only a command that has not finished holds the lock. | A command that kept the lock after it returned would make every later `sdf start`, `sdf stop` and `sdf restart` wait 30 s and fail. |

## When a change needs this check

Run it when a diff touches a covered file, or adds a caller of `removePIDFile`, `writePIDFile`, `claimPIDFile`, `readDaemonState`, `stopDaemon`, `lockDaemonSlot`, `daemonLockPath`, `startDaemonLocked` or `sdfhome.PIDPath`.

Covered code (sync commit `f410aed`, the #518 fix):

- `internal/cli/daemon.go`: `daemonLockPath`, `startDaemonFrom`, `startDaemonLocked`, `cmdStop`, `cmdRestart`, `readDaemonState`, `removePIDFile`, `writePIDFile`, `stagePIDFile`.
- `internal/cli/daemon_unix.go`: `processAlive`, `processIsZombie`, `processIsOurDaemon`, `processLooksLikeSDF`, `processHoldsDaemonSlot`, `claimPIDFile`, `lockDaemonSlot`, `stopDaemon`, `startDaemon`, `cmdDaemon` (only its `writePIDFile` at line 343).

Each action in `formal/DaemonLifecycle.tla` cites the file and lines it stands for. `scripts/anchors.py` holds the code snippets behind each action and the count of every call site that can touch `sdf.pid`. `covered.sha256` holds the digest of both files at the sync commit.

## Run it

From the repository root. Needs `java` 11 or newer and `python3`. The first run downloads `tla2tools.jar` 1.7.4 (TLC 2.19) into `~/.cache/sdf-formal/` and checks its sha256. Set `SDF_TLA2TOOLS_JAR` to use a jar you already have.

```bash
.grok/skills/verify-daemon-lifecycle/scripts/check.py
```

It takes about 20 seconds; the `Concurrent` rows take most of it. Add `-v` to print the steps of each known finding.

What it does:

1. It warns when a covered file differs from `covered.sha256`. Read that diff against the model before you trust a pass.
2. It checks every anchor in `scripts/anchors.py`. A missing snippet, snippets out of order, or a new call site prints `STALE` and exits 2 before any model run. The model then describes code that no longer exists.
3. It runs TLC once per row of `formal/checks.tsv` and compares the result with the row.

| Output | Meaning |
| --- | --- |
| `ok ... holds` | The promise holds in that scope. |
| `ok ... caught` | A broken variant of the code fails the promise, as it must. |
| `finding ... still present` | A known bug on main still reproduces. This is expected until the code is fixed. No row is a finding now (see "Fixed findings (#518)" below). |
| `BROKEN` | A promise that held at the sync commit fails now. The steps follow. Exit 1. |
| `MISSED` | A broken variant passed. The check lost its teeth. Fix the model first. Exit 1. |
| `FIXED?` | A known finding no longer reproduces. Exit 1 until you confirm the fix and set the row to `holds`. |

Exit 0 means every row gave its expected result.

To read any result, use the pstack `/statechart` skill on `formal/DaemonLifecycle.tla` with the scope's `.cfg` file plus the `Mutant` and `INVARIANT` lines that `check.py` appends. `/statechart` tells a violation as its shortest path in plain words, and charts the states when the check passes. `check.py --trace SCOPE INVARIANT [MUTANT]` prints one counterexample in sdf's words without it.

## Scope

All checks use `MaxTries = 8`, as in `claimPIDFile`. Each scope starts from every `sdf.pid` listed: absent, stale (names a dead pid), or live (names a running daemon `d0`).

| Scope | Commands | Start states | Daemons die on their own | QuickRead |
| --- | --- | --- | --- | --- |
| `Serial` | 2 starts, 1 stop, 1 restart, one at a time, any order | all three | yes | no |
| `TwoStartsFreshQuick` | 2 starts at once | absent | no | yes |
| `TwoStartsFresh` | 2 starts at once | absent | no | no |
| `TwoStartsQuick` | 2 starts at once | all three | no | yes |
| `StartStopQuick` | 1 start and 1 stop at once | all three | no | yes |
| `StartStopLiveQuick` | 1 start and 1 stop at once | live | no | yes |
| `RestartStartQuick` | 1 restart and 1 start at once | all three | no | yes |
| `Concurrent` | 2 starts, 1 stop, 1 restart at once | all three | yes | no |

`Concurrent` runs in seconds since the lock serializes the commands. `check.py --model-as` skips it, because a variant that drops the lock makes it too large.

## Assumptions and limits

- One action is one step that is indivisible in the code: one `os.ReadFile`, `os.Link`, `os.Rename` or `os.Remove` of `sdf.pid`, one look at the process table, a process starting or exiting, or taking or releasing the lock.
- `Begin` takes the lock. In the code, `sdf start`, `sdf stop` and `sdf restart` take it before their first read of `sdf.pid` and release it when they return (`defer unlock()`), so `sdf restart` holds it across its stop and its start. Nothing they do before it touches `sdf.pid`. A command that waits 30 s (`daemonLockWait`) for the lock gives up without a write, which is a refusal and is not modelled. `sdf stop` with no `~/.sdf` says "not running" without the lock; it reads and writes nothing.
- The `sdf __daemon` child does not take the lock. Its one step on `sdf.pid` is writing its own pid while it is alive (`ChildWrite`), and its parent already wrote that pid under the lock. The lock descriptor is close-on-exec, so the child does not inherit the lock.
- The lock is a kernel `flock`. It is released when its holder exits, even by SIGKILL, and it is advisory: an older `sdf` binary that does not take it is not excluded. `sdf.pid` always appears whole, because `stagePIDFile` writes a temp file that `os.Link` or `os.Rename` publishes.
- `readDaemonState` asks the process table up to five times. The model does that as one step. A process that dies between those looks makes the code answer "foreign", and every caller refuses on "foreign" without writing. So this merge drops only refusals.
- `QuickRead` scopes also merge a read of `sdf.pid` with the process-table look that follows it. They assume that no command stalls there for the 1.5 s a start command stays alive. Scopes without `QuickRead` drop that assumption.
- A pid is never reused, and no foreign process appears in `sdf.pid`. `TestReadDaemonStateForeignPID` and `TestStopRefusesForeignPID` cover the foreign case.
- `stopDaemon` always ends with the pid gone (SIGKILL after 8 s). Its "did not exit" error is not modelled.
- Port binding, `serve.json`, the backup journal under `--write-config`, `sdf status` output (it reads without the lock and writes nothing) and Windows (`daemon_windows.go`, including `LockFileEx` on `sdf.pid.lock`) are outside the model. The journal has its own check, `verify-backup-journal`. The Windows runtime path is `verify-sdf` `features/windows-daemon.md`.
- A pass covers these scopes. It says nothing about three or more concurrent starts beyond `Concurrent`.

## Fixed findings (#518)

The model found four bugs at sync commit `0cb53ff`. Their common cause: `os.Link` in `claimPIDFile` guarded only the case where `sdf.pid` was absent. Every other step acted on a pid that the command had read earlier, and nothing checked that the file still held it.

- **F1, two starts on a stale `sdf.pid` both spawned.** Scope `TwoStartsQuick`, promise `AtMostOneDaemon`. Reproduced on Linux in 7 of 10 rounds of four `sdf start` processes.
- **F2, a stop deleted the pid file of a daemon that a racing start had just made.** Scope `StartStopLiveQuick`, promise `NoOrphan`.
- **F3, a restart and a start on a stale `sdf.pid` both spawned.** Scope `RestartStartQuick`, promise `AtMostOneDaemon`.
- **F4, a start that stalled after reading a claim deleted the next daemon's pid file.** Scope `TwoStartsFresh` (no `QuickRead`), promise `AtMostOneDaemon`.

The fix makes the read, the decision and the last write one critical section: an exclusive `flock` on `~/.sdf/sdf.pid.lock` (`lockDaemonSlot`, `daemon_unix.go:178-212`), taken by `sdf start` (`daemon.go:75-80`), `sdf stop` (`daemon.go:147-157`) and `sdf restart` (`daemon.go:269-274`, held across its stop and its start). The four rows now say `holds`. `check.py --model-as no-lock` turns exactly those four rows into `BROKEN` again, and the `no-lock`, `stop-no-lock`, `restart-no-lock` and `unlock-before-spawn` rows in `checks.tsv` keep those teeth. `internal/cli/daemon_race_test.go` races the real binary for F1, F2 and F3; each of those tests fails on `0cb53ff`.

## Read a failure

`BROKEN` prints the steps in sdf's words:

```text
  start: sdf.pid=old, live daemons=none
   2. sdf start s1 reads sdf.pid (daemon.go:355 via :87) [sees old; next: s_rmstale]
   4. sdf start s2 reads sdf.pid (daemon.go:355 via :87) [sees old; next: s_rmstale]
   5. sdf start s1 removes sdf.pid as stale (daemon.go:101) [sdf.pid old -> absent]
   6. sdf start s1 claimPIDFile: os.Link (daemon_unix.go:146) [sdf.pid absent -> s1]
   8. sdf start s2 removes sdf.pid as stale (daemon.go:101) [sdf.pid s1 -> absent]
  end: sdf.pid=s2, live daemons=['d_s1', 'd_s2'] -> AtMostOneDaemon violated
```

Replay the steps against the code at the cited lines. If every step can happen to a real user, the code is wrong. Report it with the steps and the harm, and leave the promise as it is. If a step cannot happen, for example because the code holds a lock the model lacks or re-reads the file before it removes it, the model is wrong. Fix `DaemonLifecycle.tla` and say what was wrong. A real process race is the strongest evidence: build `./cmd/sdf`, give each command the same throwaway `HOME`, and start them together with free ports.

## Change the code on purpose

When a change moves, removes or adds a step on `sdf.pid`:

1. Run `check.py`. A `STALE` line names the model action whose code changed.
2. Change `formal/DaemonLifecycle.tla` so that the action does what the code now does, with new line citations. Change the snippets in `scripts/anchors.py` to match.
3. If the change is one of the broken variants below, you can check the changed code without editing the model first: `check.py --model-as MUTANT` runs the baseline and finding rows with that variant in place. A `BROKEN` row there means your change breaks the promise.

| Mutant | Code change it stands for | Caught by |
| --- | --- | --- |
| `stop-no-wait` | `stopDaemon` returns right after SIGTERM, without waiting for the pid to go (`daemon_unix.go:228-242`) | `AtMostOneDaemon` in `Serial`: a restart spawns while the old daemon still runs |
| `no-parent-write` | `startDaemon` stops writing the child's pid (`daemon_unix.go:267`) | `NoOrphan` in `Serial` |
| `alive-always-false` | `processAlive` answers false for a live pid (`daemon_unix.go:28-38`) | `NoOrphan` in `Serial`: stop removes a live daemon's pid file as stale |
| `no-lock` | No command takes `lockDaemonSlot` | `AtMostOneDaemon` in `TwoStartsQuick` (F1) and `TwoStartsFresh` (F4) |
| `stop-no-lock` | `cmdStop` skips the lock (`daemon.go:147-157`) | `NoOrphan` in `StartStopLiveQuick` (F2) |
| `restart-no-lock` | `cmdRestart` skips the lock (`daemon.go:269-274`) | `AtMostOneDaemon` in `RestartStartQuick` (F3) |
| `unlock-before-spawn` | `sdf start` releases the lock after `claimPIDFile`, before the spawn and the pid write | `AtMostOneDaemon` in `TwoStartsFresh` |
| `no-lock+no-claim` | No lock, and `startDaemonLocked` spawns without `claimPIDFile` (`daemon.go:106`) | `AtMostOneDaemon` in `TwoStartsFreshQuick` |
| `no-lock+claim-ignores-holder` | No lock, and `claimPIDFile` removes the claim of a live holder (`daemon_unix.go:162`) | `AtMostOneDaemon` in `TwoStartsFreshQuick` |

`claimPIDFile` is a second line of defence behind the lock, for example against an older `sdf` binary that does not take it. With the lock in place, dropping the claim breaks no promise, so its two mutants are checked with the lock gone.

When you add a guard that a careless edit could remove, add a mutant for it in `DaemonLifecycle.tla` and a `violated` row in `checks.tsv`.

Move the sync forward only after `check.py` exits 0, every mutant row says `caught`, and you have read every change to a covered file against the model. Then update the sync commit in this file and run:

```bash
shasum -a 256 internal/cli/daemon.go internal/cli/daemon_unix.go > .grok/skills/verify-daemon-lifecycle/covered.sha256
```

After code changes that skipped this check, use the pstack `/maintain-formal-verification-skill` skill to bring the model back in line.

## Files

- `formal/DaemonLifecycle.tla`: the model and its three promises.
- `formal/*.cfg`: the scopes.
- `formal/checks.tsv`: what each scope, promise and mutant must give.
- `scripts/check.py`: the one command.
- `scripts/anchors.py`: code snippets and call-site counts behind the model.
- `scripts/tlc_trace.py`: turns a TLC counterexample into steps in sdf's words.
- `covered.sha256`: digests of the covered files at the sync commit.
