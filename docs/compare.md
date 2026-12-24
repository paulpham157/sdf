# Session labels and compare

`sdf label` stores a small set of short analysis tags on a session that is
already in the store. `sdf compare` groups those labelled sessions so you
can see whether a harness change helped. `sdf reverts` reads git history of
commits linked to labelled sessions. These tags are not ticket progress and
they are not coordinator state. Coordinator state stays on GitHub.

Grok ignores `OTEL_RESOURCE_ATTRIBUTES`, so the labels do not ride on the
OTLP resource. A command that names the session id works for every agent
and in a sandbox.

## Label a session

```bash
sdf label --session ID [--variant TEXT] [--harness TEXT] [--parent-run ID] [--phase TEXT] [--trial N] [--task ID] [--stop-reason TEXT] [--gate TEXT] [--db PATH]
```

`--session` is required. The session id must already appear on a stored
record. An unknown id exits 1 and stderr contains `unknown reference` and
the id, the same check `sdf decision link` uses for a session.

Each text value is at most 64 characters. A longer value exits 1 and names
the key and 64. An unknown flag, including `--prompt` or `--tool`, exits 2
with `unrecognized arguments`. Success prints nothing.

The store keeps one row per session in `session_labels`. A later `sdf label`
for the same session replaces that row. The row holds only the label
values. It does not hold prompt text or tool text.

| Flag | Meaning |
| --- | --- |
| `--variant` | Which setup the session ran |
| `--harness` | Fingerprint of skills, prompt, or workflow version |
| `--parent-run` | Id that groups phases of one multi-session ticket |
| `--phase` | Phase name inside that parent run |
| `--trial` | Repeat index of the same task |
| `--task` | Task id the session ran |
| `--stop-reason` | Why the session stopped |
| `--gate` | Gate result, such as `pass` or `fail` |

`--db`, `SDF_DB`, and `serve.json` pick the store the same way as
`sdf summary`. The default is `~/.sdf/data/sdf-telemetry.sqlite`.

## Compare labelled sessions

```bash
sdf compare [--db PATH] [--json] [--prices bundled|PATH] [--repo PATH] [--github]
```

The command only reads. `--json` prints schema `sdf.compare/v1` with three
lists:

- `variants`: each variant, session count, summed computed cost, merge
  outcome, and a 95% Wilson interval of `gate=pass` over the labelled
  sessions of that variant
- `tasks`: each task and variant, the repeat count, and a 95% Wilson
  interval of `gate=pass` over those labelled sessions
- `parent_runs`: each parent run id, session count, and summed computed
  cost

Costs use the same computed price as `sdf summary`. `--prices bundled`
selects the bundled table. `cost_usd` is the same decimal string one priced
session prints, or the sum of those strings.

`merge_outcome` is `unknown` until `--github`. With `--github`, compare
asks GitHub whether linked pull requests merged, the same lookup
`sdf summary --github` uses. `--repo PATH` names the checkout used to link
sessions to commits. `sdf compare --repo` does not scan git history for
reverts.

Text output lists the same groups. Two labelled sessions with different
variants appear side by side with cost and merge outcome. Repeats of one
task show the count and the 95% Wilson interval, with each bound rounded
to 6 decimal places:

```
tasks
ticket-567 with-skill count=2 wilson95_low=0.094531 wilson95_high=0.905469
```

## Reverts

```bash
sdf reverts --repo PATH [--db PATH] [--json]
```

`--repo` is required. The command reads git history of commits linked to
labelled sessions. It does not run on ingest and it does not run as part of
`sdf compare`. `--json` prints schema `sdf.reverts/v1`. Each commit has
`sha`, `session_id`, `reverted`, and `within_30_days`. A commit is reverted
when a later commit message contains `This reverts commit` and that SHA.
`within_30_days` is true when that revert landed within 30 days of the
original commit.

## What this is not

Importing benchmark results, launching or scoring evaluation runs, and
storing ticket progress or phase state are out of scope. `sdf label` does
not record which phase a ticket is on. `--phase` and `--parent-run` are
analysis tags on a finished session.
