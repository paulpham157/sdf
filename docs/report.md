# Report

`sdf report` prints one task from the ledger, the criteria stored in that task record, the evidence for that task, and each verdict's payload hash. It only reads the ledger. It does not open the telemetry store, and it does not append. A verdict's cost prints with its basis, `computed` or `agent_reported`. A verdict with no cost prints `usd` and `basis` as `unknown`. Acceptance is the object stored on that verdict.

```bash
sdf report --task ID [--format md|json] [--ledger PATH]
```

`--format` defaults to `md`. `--ledger` is the same path `sdf audit` uses: the flag, then `$SDF_LEDGER`, then `$XDG_DATA_HOME/sdf/ledger.db`, then `~/.local/share/sdf/ledger.db`. A missing file is an empty ledger. The command creates nothing.

The task row is `sdf.task/v1` with that id. An attempt is the evidence and the verdict that share one verification id for that task. Evidence joins on `verification_id`. A verdict joins on its ledger id. Evidence with no `verification_id` is its own attempt, named by its ledger id. Attempts are in ledger seq order, and so is the evidence inside an attempt.

A task with no evidence and no verdict prints:

```text
no attempt is recorded for this task
```

An attempt with no verdict prints:

```text
attempt ID has no verdict
```

`ID` is the verification id. A key or a value that is not safe to print raw is quoted, so a newline or a terminal escape in a payload key cannot forge another line.

An evidence or verdict row that is not a JSON object, or whose `task_id` is not a string, cannot be tied to a task. The report names that seq in `messages` and leaves the row out. The task that was asked for is still printed.

The report prints a stored `task_hash`, and each hash inside a verdict's `evidence` array, as the ledger stored them. It does not compare `task_hash` with the task entry's payload hash, and it does not compare an evidence hash in the verdict with that evidence entry's payload hash. `sdf audit verify` checks each row's own hash. It does not check these cross-references either.

## What each value cites

Every scalar is the JSON value and the ledger seq it was read from. In JSON that is an object with `value` and `seq`. In markdown the line is `key: value (seq N)`. Object keys are sorted A to Z. The `ledger` object on a record is that entry's `seq`, `kind`, `id`, and payload `hash`. The verdict hash is `ledger.hash` on the verdict.

`messages` is status text, not a ledger field. It names a task with no attempt, an attempt with no verdict, and a row that could not be attributed. An empty list means every attempt has a verdict and every evidence and verdict row could be read.

Payload keys `cost`, `acceptance`, `agent_reported`, and `computed` are printed when the row stored them. Each scalar cites that row's ledger seq. A verdict with no `cost` key, or a `cost` of null, prints `usd: unknown` and `basis: unknown` at that verdict's seq. A cost object that omits `usd` or `basis` prints `unknown` for the missing field at the same seq. The report does not read another store to fill those fields. Decision edges are not ledger entries, so this report does not print one.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | The report was printed, including a task that has no attempt and an attempt that has no verdict |
| 1 | The task is not in the ledger, the chain is broken, or the task payload is not a JSON object |
| 2 | Usage: `--task` is missing, the id is not one the ledger accepts, or `--format` is not `md` or `json` |
| 3 | The ledger cannot be opened or read |
