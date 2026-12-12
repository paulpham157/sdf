---
name: verify-backup-journal
description: "Check the promises of the sdf backup journal (internal/backup) over every small scenario: backup before change, refusal on drift, all-or-nothing rollback, an interrupted command or rollback stays reversible, two commands keep two sets. Use after any change to internal/backup, or to a caller's use of Run.Write, Run.Remove, Run.External or Journal.Rollback."
---

# Verify the backup journal

`internal/backup` is the one place sdf changes a user file. A bug there loses a user's config, and the bad cases are orders of steps that a hand-written test rarely reaches: sdf dies halfway, the user edits in between, a rollback dies halfway. This skill runs the real package through every such order in a small scope and compares the disk with six promises.

## When a change needs this check

Run it when a diff touches any covered file, or changes how a caller sequences `Run.Write`, `Run.Remove`, `Run.External`, `Run.UndoSince`, `Run.Close` or `Journal.Rollback`.

Covered code:

- `internal/backup/run.go`: `Run.Write`, `Run.Remove`, `Run.change`, `Run.entry`, `Run.takeBack`, `Run.Close`, `Run.open`.
- `internal/backup/rollback.go`: `planRollback`, `forced`, `Journal.Rollback`, `Journal.abandon`, `Journal.unmark`, `Journal.markChain`.
- `internal/backup/journal.go`: `Journal.claim`, `Journal.marker`, `Journal.view`, the `manifest` and `fileEntry` shapes.
- `internal/backup/fsutil.go`: `writeAtomic`, `writePrivate`, `resolveTarget`, `stateOf`.

`covered.sha256` in this directory holds the digest of each covered file at the last confirmed sync. This tells you whether covered code changed since:

```bash
shasum -a 256 -c .grok/skills/verify-backup-journal/covered.sha256
```

A `FAILED` line means that file changed after the last sync. Read the change before you trust a pass.

## Run it

From the repository root. Go only, no other tool.

```bash
SDF_VERIFY_JOURNAL_DEPTH=4 CGO_ENABLED=0 go test -count=1 -run 'TestJournalInvariants' ./internal/backup/
.grok/skills/verify-backup-journal/scripts/mutants.py
```

The first command takes about 40 seconds. Depth 4 is the full scope. `make test` runs the same check at depth 2 in about 5 seconds. The second command needs `python3` and takes about a minute. It never edits the working tree.

## What is checked

The check is `internal/backup/invariants_test.go`. No verifier runs on Go file I/O, so the check plays the real package against a real temp directory. It is exhaustive inside the scope below and says nothing outside it.

| Promise | Plain statement | Harm when broken |
| --- | --- | --- |
| `BACKUP-FIRST` | Whenever a file differs from how the user had it, a backup set lists that file and holds a copy of the old bytes. | sdf changed a file and nothing can put it back. |
| `REFUSE-ON-DRIFT` | A rollback without `--force` that meets a file the user edited changes no file and no set, and names the file and its copy. | Rollback overwrites the user's edit. |
| `ALL-OR-NOTHING` | A rollback that succeeds leaves every file of the set as it was before the set, with its old mode, and leaves other files alone. | Half the files are old and half are new. |
| `STAYS-REVERSIBLE` | After sdf dies during a command, that set rolls back. After sdf dies during a rollback, rolling back the open rollback set returns the disk to the state before the rollback, and the first set then rolls back. | A crash strands the user between two states. |
| `NOTHING-LOST` | The original bytes and the user's edited bytes are each either in the file or in a copy in some set, including after `--force` and after a crash. | `--force` or a crash destroys bytes the user wrote. |
| `TWO-COMMANDS` | Two commands that start in the same second and interleave their writes keep two sets, each with its own copies, and both roll back in either order. | One command's backup overwrites the other's. |

Scope of `TestJournalInvariants`:

- A home with file `a` (exists, mode 0644) and file `b` (absent, in a directory that does not exist).
- One sdf command made of up to `SDF_VERIFY_JOURNAL_DEPTH` distinct changes in every order: overwrite `a`, write `a` again, create `b`, remove `a`.
- sdf dies just before or just after any replacement of a user file, or does not die.
- Then one user action: none, edit `a`, edit `b`, delete `a`, delete `b`.
- Then `Journal.Rollback`, with and without `Force`, dying before or after any replacement, or not dying. After a death the check follows the recovery the error message gives: roll back the open rollback set, then roll back the first set again.

Scope of `TestJournalInvariantsTwoCommands`: two runs, two writes each, all six interleavings, both close orders, both rollback orders, same clock second.

## Assumptions and limits

- A death is modelled as a panic at `backup.RenameFile`, the step that replaces a user file. Deaths between taking the copy and writing `set.json`, or inside the write of `set.json`, are not played. `TestBackupSetInterrupted` kills a real process at two of those points. The check then closes the advisory locks that command held. The kernel releases those locks when the process dies; a recovered panic would otherwise keep them, and a later rollback would treat the dead command as still running.
- `fsync` is switched off in the check (`backup.SkipSync`). The check is about order, not about what survives power loss.
- The two-commands check interleaves whole writes in one process. `TestBackupSetConcurrent` races real processes for the set id.
- Symlinks, `Run.External`, `Run.UndoSince`, `Run.RemoveDir`, prune, a rollback of a rollback of a rollback, and more than two files are outside this check. They have ordinary tests in `backup_test.go` and `edge_test.go`.
- A directory two commands both wrote into is removed only when the command that created it is rolled back last. In the other order it stays, empty. The check accepts that.
- A file that sdf was rewriting when it died, and that the user then put into the state it had just before that rewrite, is rolled back without `--force`. No user bytes are involved, so the check accepts that.

## Read a failure

A failure prints the scenario as steps, then the promise:

```text
sdf overwrites a; sdf writes a again [sdf dies before file replacement 2]; the user changes nothing; sdf rollback
  STAYS-REVERSIBLE: the interrupted command cannot be rolled back: ...
```

Replay the steps by hand against the code. If every step can happen to a real user, the code is wrong. Report it with the steps and the harm, and do not weaken the promise. If a step cannot happen, the check is wrong. Fix the check and say what was wrong.

That example is a real finding from the first run of this check. A second write to the same file replaced the recorded after-state before the write landed, so a death in between left bytes that matched neither state and rollback called it drift. `fileEntry.PrevAfter` fixed it.

## Change the code on purpose

When a change alters a promise on purpose, change the promise in `invariants_test.go` and in the table above in the same commit, and cite the ticket.

Then show the check can still fail. `scripts/mutants.py` breaks one line at a time (through `go test -overlay`) and expects the named promise to fail:

- `caught` is the wanted line for every mutant.
- `STALE` means the mutated line is gone from the code. Read the change and point the mutant at the new line.
- `MISSED` means the check passed on broken code. The check lost its teeth. Fix the check before anything else.
- `MOVED` means another promise caught it first. Confirm that is right, then update the table in the script.

Add a mutant when you add a guard that a careless edit could remove.

Move the sync forward only after the check passes at depth 4, every mutant is caught, and you have read every change to a covered file:

```bash
shasum -a 256 internal/backup/run.go internal/backup/rollback.go internal/backup/journal.go internal/backup/fsutil.go > .grok/skills/verify-backup-journal/covered.sha256
```
