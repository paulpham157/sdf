# Verify

`sdf verify` checks the working tree before you push. It warns. It does not run `git push`, and it does not change the pre-push hook.

```bash
sdf verify --decision use-sqlite
sdf verify --decision use-sqlite --db /path/to/sdf-telemetry.sqlite
```

`--decision` is required for an active result. The store is the one `sdf decision` already uses: `~/.sdf/data/sdf-telemetry.sqlite` by default, the same file `sdf serve` writes. `SDF_DB` or `--db PATH` selects another file. When `~/.sdf/config/serve.json` sets `db`, that path is the default. The read does not create the file and does not start the daemon.

## What it prints

Stdout is one decision line, then one trust line per changed path. Paths are relative to the repository root, use forward slashes, and are sorted. Running from a subdirectory reports the same paths. A path is printed with Go quoting when it contains a control character or the text `: `.

| Line | Meaning |
| --- | --- |
| `decision: active` | The id is a stored decision whose status is `decision` and whose effective status is `active`. |
| `decision: missing` | The flag was omitted, or the id is not stored. |
| `decision: inactive` | The id is stored, and it is an unconfirmed hypothesis, retracted, or superseded. |
| `trust: <path>: red` | The package tests passed, and a test failed after the fault. |
| `trust: <path>: green` | The tests exited 0 after the fault, including when the working tree already failed. |
| `trust: <path>: unscored` | The path is not a production Go file, is a symlink, resolves outside the repository, or the run did not yield a test result. A Go file that build constraints exclude on the platform the command runs on is unscored. A changed `_test.go` in a package that also changes a production Go file stays unscored. A changed `_test.go` in a package whose production Go files are unchanged is unscored when restoring those tests to `HEAD` still lets `go test` exit 0. |

A hypothesis is inactive even when its effective status is active. An owner confirm, `sdf decision confirm --id ID`, makes that same hypothesis id active for `sdf verify` when no trust line is `green`. A retracted or superseded id stays inactive. Approve and deny logs are not decisions. The command does not compare the diff to the decision sentence.

Changed paths are the diff against `HEAD`, including staged and unstaged edits, plus untracked files. Working files are never modified; scoring uses a temporary overlay. A tracked production `.go` file is faulted by removing the added lines. A new file is faulted by removing the whole file, leaving its package clause. If the package fails on the working tree and the faulted file passes, the path is green. If it fails both before and after the fault, the path is unscored. A tracked edit that only deletes lines is unscored. Symlinks and paths that resolve outside the repository root are unscored and are not read. A Go file that build constraints exclude on the platform the command runs on is unscored. A package with no test files is green when the fault still lets `go test` exit 0.

When every production `.go` file in a package is unchanged and a `_test.go` file is changed or is a new untracked test, the package is scored on those tests. The working tree must pass `go test`. Restoring every changed test in that package to its `HEAD` bytes, and omitting a new untracked test from the overlay, must make `go test` fail. Each of those test files is then green. When the restored copy still passes, each of those files is unscored. A package that also changes a production `.go` file keeps the production score above. Its test files stay unscored. A test that fails after the production lines are removed stays red on the production file.

## Exit code

Exit 0 only when the decision line is `decision: active` and no trust line is `green`. Unscored paths do not fail the command. A tree with no scored file can still exit 0 when the decision is active.

Exit 1 when the decision is missing or inactive, any trust line is `green`, or the command is interrupted (`sdf verify: interrupted` on stderr).

Exit 2 is a usage error. `sdf verify SHA --task ID` is rejected. The message says the command checks the working tree and names `--decision`.

## What this is not

The label exam on pull requests is not this command. `.github/workflows/sdf-verify.yml` is removed. The action under `.github/actions/sdf-verify` is not run by this repository's CI. If GitHub still requires a check named `sdf verify`, drop that required check in the repository settings. The pre-push decision check is unchanged.
