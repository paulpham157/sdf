# Report

`sdf report` prints one task from the ledger, the criteria stored in that task record, the evidence for that task, and each verdict's payload hash. It only reads the ledger. It does not open the telemetry store, and it does not append. Cost and acceptance are not in this report.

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

`ID` is the verification id. A value that is not safe to print raw is quoted.

## What each value cites

Every scalar is the JSON value and the ledger seq it was read from. In JSON that is an object with `value` and `seq`. In markdown the line is `key: value (seq N)`. Object keys are sorted A to Z. The `ledger` object on a record is that entry's `seq`, `kind`, `id`, and payload `hash`. The verdict hash is `ledger.hash` on the verdict.

`messages` is the status text above. It is not a ledger field. An empty list means every attempt has a verdict.

Payload keys `cost`, `acceptance`, `agent_reported`, and `computed` are omitted, including when a stored row has them.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | The report was printed, including a task that has no attempt and an attempt that has no verdict |
| 1 | The task is not in the ledger, the chain is broken, or a task, evidence, or verdict payload is not a JSON object |
| 2 | Usage: `--task` is missing, the id is not one the ledger accepts, or `--format` is not `md` or `json` |
| 3 | The ledger cannot be opened or read |
