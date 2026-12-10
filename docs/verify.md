# Verify

`sdf verify` checks the working tree before you push. It warns. It does not run `git push`, and it does not change the pre-push hook.

```bash
sdf verify --decision use-sqlite
sdf verify --decision use-sqlite --db /path/to/sdf-telemetry.sqlite
```

`--decision` is required for an active result. The store is the one `sdf decision` already uses: `sdf-telemetry.sqlite` in the current directory, or `--db PATH`. The read does not create that file and does not start the daemon.

## What it prints

Stdout is one decision line, then one trust line per changed path. Paths are relative to the repository and sorted.

| Line | Meaning |
| --- | --- |
| `decision: active` | The id is a stored decision whose status is `decision` and whose effective status is `active`. |
| `decision: missing` | The flag was omitted, or the id is not stored. |
| `decision: inactive` | The id is stored, and it is a hypothesis, retracted, or superseded. |
| `trust: <path>: red` | Removing the changed lines in that production Go file made `go test` of its package exit non-zero. |
| `trust: <path>: green` | Those tests still exited 0. |
| `trust: <path>: unscored` | The path is not a production Go file, or the fault did not compile. |

A hypothesis is inactive even when its effective status is active. Approve and deny logs are not decisions. The command does not compare the diff to the decision sentence.

Changed paths are the diff against `HEAD`, including staged and unstaged edits, plus untracked files. Each production `.go` file is faulted alone: the added lines are removed, the package tests run, and the file is restored before the next file and when the command fails. A package with no test files is green when that fault compiles and `go test` exits 0.

## Exit code

Exit 0 only when the decision line is `decision: active` and no trust line is `green`. Unscored paths do not fail the command. A tree with no scored file can still exit 0 when the decision is active.

Exit 1 when the decision is missing or inactive, or any trust line is `green`.

Exit 2 is a usage error. `sdf verify SHA --task ID` is rejected. The message says the command checks the working tree and names `--decision`. The task runner is not called.

## What this is not

The label exam on pull requests is not this command. `.github/workflows/sdf-verify.yml` is removed. The action under `.github/actions/sdf-verify` is not run by this repository's CI. If GitHub still requires a check named `sdf verify`, drop that required check in the repository settings. The pre-push decision check is unchanged.
