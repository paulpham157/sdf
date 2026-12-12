---
name: verify-daemon-lifecycle
description: "Model-check the sdf daemon slot (~/.sdf/sdf.pid) with TLA+: sdf start, sdf stop, sdf restart and the sdf __daemon child, in every order of their steps. Promises: at most one daemon runs, and when the commands are done sdf.pid names the daemon that runs. Use after any change to internal/cli/daemon.go or internal/cli/daemon_unix.go, or to anything that reads, writes, claims or removes sdf.pid."
---

# Verify the daemon lifecycle

`sdf start`, `sdf stop` and `sdf restart` share one file, `~/.sdf/sdf.pid`. Two of them can run at once: two terminals, an agent hook, a script after a reboot. Each command reads the file, looks at the process table, then removes, links or renames the file. The bad cases are orders of those steps that a test with real processes hits only by luck. This skill checks a TLA+ model of those steps in every order, inside a small scope, with the TLC model checker.

## The promises

| Promise | Plain statement | Harm when broken |
| --- | --- | --- |
| `AtMostOneDaemon` | At most one `sdf __daemon` is alive at any moment. This is the promise in the comment at `daemon.go:67-69`. | Two daemons fight over the ports and the store. The loser exits, and its `sdf start` then deletes `sdf.pid` (`daemon.go:80`), which can leave the winner orphaned. |
| `NoOrphan` | When no command is running and every new daemon has written its pid, `sdf.pid` names every live daemon. | `sdf status` says `status=stopped` while a daemon runs. `sdf stop` cannot stop it, and the next `sdf start` spawns a daemon that dies on the busy port. |

## When a change needs this check

Run it when a diff touches a covered file, or adds a caller of `removePIDFile`, `writePIDFile`, `claimPIDFile`, `readDaemonState`, `stopDaemon` or `sdfhome.PIDPath`.

Covered code (sync commit `0cb53ff`, main on 2026-12-12):

- `internal/cli/daemon.go`: `startDaemonFrom`, `cmdStop`, `cmdRestart`, `readDaemonState`, `removePIDFile`, `writePIDFile`, `stagePIDFile`.
- `internal/cli/daemon_unix.go`: `processAlive`, `processIsZombie`, `processIsOurDaemon`, `processLooksLikeSDF`, `processHoldsDaemonSlot`, `claimPIDFile`, `stopDaemon`, `startDaemon`, `cmdDaemon` (only its `writePIDFile` at line 297).

Each action in `formal/DaemonLifecycle.tla` cites the file and lines it stands for. `scripts/anchors.py` holds the code snippets behind each action and the count of every call site that can touch `sdf.pid`. `covered.sha256` holds the digest of both files at the sync commit.

## Run it

From the repository root. Needs `java` 11 or newer and `python3`. The first run downloads `tla2tools.jar` 1.7.4 (TLC 2.19) into `~/.cache/sdf-formal/` and checks its sha256. Set `SDF_TLA2TOOLS_JAR` to use a jar you already have.

```bash
.grok/skills/verify-daemon-lifecycle/scripts/check.py
```

It takes about 5 seconds. Add `-v` to print the steps of each known finding.

What it does:

1. It warns when a covered file differs from `covered.sha256`. Read that diff against the model before you trust a pass.
2. It checks every anchor in `scripts/anchors.py`. A missing snippet, snippets out of order, or a new call site prints `STALE` and exits 2 before any model run. The model then describes code that no longer exists.
3. It runs TLC once per row of `formal/checks.tsv` and compares the result with the row.

| Output | Meaning |
| --- | --- |
| `ok ... holds` | The promise holds in that scope. |
| `ok ... caught` | A broken variant of the code fails the promise, as it must. |
| `finding ... still present` | A known bug on main (below) still reproduces. This is expected until the code is fixed. |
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

`Concurrent` is not in `checks.tsv`. Use it with `--trace` to look for new interleavings after a fix.

## Assumptions and limits

- One action is one step that is indivisible in the code: one `os.ReadFile`, `os.Link`, `os.Rename` or `os.Remove` of `sdf.pid`, one look at the process table, or a process starting or exiting. `sdf.pid` always appears whole, because `stagePIDFile` writes a temp file that `os.Link` or `os.Rename` publishes.
- `readDaemonState` asks the process table up to five times. The model does that as one step. A process that dies between those looks makes the code answer "foreign", and every caller refuses on "foreign" without writing. So this merge drops only refusals.
- `QuickRead` scopes also merge a read of `sdf.pid` with the process-table look that follows it. They assume that no command stalls there for the 1.5 s a start command stays alive. Scopes without `QuickRead` drop that assumption.
- A pid is never reused, and no foreign process appears in `sdf.pid`. `TestReadDaemonStateForeignPID` and `TestStopRefusesForeignPID` cover the foreign case.
- `stopDaemon` always ends with the pid gone (SIGKILL after 8 s). Its "did not exit" error is not modelled.
- Port binding, `serve.json`, the backup journal under `--write-config`, `sdf status` output and Windows (`daemon_windows.go`, where daemon mode is unsupported) are outside the model. The journal has its own check, `verify-backup-journal`.
- A pass covers these scopes. It says nothing about three or more concurrent starts beyond `Concurrent`.

## Known findings on main (sync commit `0cb53ff`)

These are real bugs. They are recorded as `finding:` rows so the check stays green on main and goes red when they change. Do not weaken a promise to make one go away.

Common cause: `os.Link` in `claimPIDFile` guards only the case where `sdf.pid` is absent. Every other step acts on a pid that the command read earlier, and nothing checks that the file still holds it: the stale removals (`daemon.go:65`, `:121`, `:254`), the removal in `claimPIDFile` (`daemon_unix.go:164`), the removals after a stop or failure (`daemon.go:133`, `:249`, `:80`), and the renames (`daemon_unix.go:225`, `:297`).

- **F1, two starts on a stale `sdf.pid` both spawn.** Scope `TwoStartsQuick`, promise `AtMostOneDaemon`. Start s1 and start s2 both read the stale pid. s1 removes the file (`daemon.go:65`), links its claim (`daemon_unix.go:145`) and spawns. s2 then removes s1's claim (`daemon.go:65`), links its own claim and spawns a second daemon. Reproduced on the real binary on Linux: four `sdf start` processes against a stale `sdf.pid` spawned a second daemon in 7 of 10 rounds. Each time the second daemon exited at once ("daemon exited immediately"), its start removed `sdf.pid` (`daemon.go:80`), and the first daemon kept running with no `sdf.pid`. The window is wide because `processIsZombie` runs `ps` when `/proc/<pid>/stat` is missing, which is always the case for a dead pid (`daemon_unix.go:39-50`).
- **F2, a stop deletes the pid file of a daemon that a racing start just made.** Scope `StartStopLiveQuick`, promise `NoOrphan`. A stop sends SIGTERM to the running daemon and waits (`daemon_unix.go:182-199`). The daemon exits. A start reads the dead pid as stale, removes it, claims, spawns a new daemon and writes its pid. The stop's wait ends and it removes `sdf.pid` (`daemon.go:133`). The new daemon runs with no `sdf.pid`.
- **F3, a restart and a start on a stale `sdf.pid` both spawn.** Scope `RestartStartQuick`, promise `AtMostOneDaemon`. This is F1 with the restart's stale removal (`daemon.go:254`) deleting the start's claim.
- **F4, a start that stalls after reading a claim deletes the next daemon's pid file.** Scope `TwoStartsFresh` (no `QuickRead`), promise `AtMostOneDaemon`. s2 reads s1's claim and stalls in `readDaemonState` until s1 has spawned, written its daemon's pid and exited (at least 1.5 s). s2 then sees a dead pid, removes the daemon's `sdf.pid` (`daemon.go:65`) and spawns a second daemon. This needs a long stall, so it is less likely than F1 to F3.

A fix that makes the read, the decision and the write one critical section, for example an `flock` on a separate lock file held from `readDaemonState` to the last write of `sdf.pid`, should turn F1 to F4 into `FIXED?`. Model the lock in `DaemonLifecycle.tla` in the same change.

## Read a failure

`BROKEN` prints the steps in sdf's words:

```text
  start: sdf.pid=old, live daemons=none
   2. sdf start s1 reads sdf.pid (daemon.go:299 via :51) [sees old; next: s_rmstale]
   4. sdf start s2 reads sdf.pid (daemon.go:299 via :51) [sees old; next: s_rmstale]
   5. sdf start s1 removes sdf.pid as stale (daemon.go:65) [sdf.pid old -> absent]
   6. sdf start s1 claimPIDFile: os.Link (daemon_unix.go:145) [sdf.pid absent -> s1]
   8. sdf start s2 removes sdf.pid as stale (daemon.go:65) [sdf.pid s1 -> absent]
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
| `stop-no-wait` | `stopDaemon` returns right after SIGTERM, without waiting for the pid to go (`daemon_unix.go:185-199`) | `AtMostOneDaemon` in `Serial`: a restart spawns while the old daemon still runs |
| `no-parent-write` | `startDaemon` stops writing the child's pid (`daemon_unix.go:225`) | `NoOrphan` in `Serial` |
| `alive-always-false` | `processAlive` answers false for a live pid (`daemon_unix.go:27-37`) | `NoOrphan` in `Serial`: stop removes a live daemon's pid file as stale |
| `no-claim` | `startDaemonFrom` spawns without `claimPIDFile` (`daemon.go:70`) | `AtMostOneDaemon` in `TwoStartsFreshQuick` |
| `claim-ignores-holder` | `claimPIDFile` removes the claim of a live holder (`daemon_unix.go:161`) | `AtMostOneDaemon` in `TwoStartsFreshQuick` |

When you add a guard that a careless edit could remove, add a mutant for it in `DaemonLifecycle.tla` and a `violated` row in `checks.tsv`.

Move the sync forward only after `check.py` exits 0, every mutant row says `caught`, and you have read every change to a covered file against the model. Then update the sync commit in this file and run:

```bash
shasum -a 256 internal/cli/daemon.go internal/cli/daemon_unix.go > .grok/skills/verify-daemon-lifecycle/covered.sha256
```

After code changes that skipped this check, use the pstack `/maintain-formal-verification-skill` skill to bring the model back in line.

## Files

- `formal/DaemonLifecycle.tla`: the model and the two promises.
- `formal/*.cfg`: the scopes.
- `formal/checks.tsv`: what each scope, promise and mutant must give.
- `scripts/check.py`: the one command.
- `scripts/anchors.py`: code snippets and call-site counts behind the model.
- `scripts/tlc_trace.py`: turns a TLC counterexample into steps in sdf's words.
- `covered.sha256`: digests of the covered files at the sync commit.
