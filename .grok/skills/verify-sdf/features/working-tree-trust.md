# Working tree trust

`sdf verify --decision ID` reads one decision from the same store as `sdf decision` and scores each changed file in the working tree. It warns. It does not push.

## Sub-features

- `trust-missing` prints `decision: missing` and exits 1 when the id is not stored.
- `trust-inactive` prints `decision: inactive` and exits 1 for a hypothesis.
- `trust-red` prints `decision: active` and `trust: p/answer.go: red`, then exits 0, when removing the changed production lines makes the package test fail.
- `trust-green` prints `decision: active` and `trust: p/answer.go: green`, then exits 1, when the package test still passes after that removal.
- `trust-unscored-text` prints `trust: README: unscored` and exits 0 for a non-Go change tied to an active decision.
- `trust-unscored-compile` prints `trust: p/answer.go: unscored` and exits 0 when the fault does not compile.
- `trust-reject-old` rejects `sdf verify SHA --task ID` with exit 2. Stdout is empty. Stderr names the working tree and `--decision`.

## How to get to it (user POV)

- From a git working tree, run `sdf verify --decision <id>`. The default store is `~/.sdf/data/sdf-telemetry.sqlite`. Pass `--db PATH` or set `SDF_DB` when the store is not that file. When `~/.sdf/config/serve.json` sets `db`, that path is the default.
- An active id is a stored decision whose status is `decision` and whose effective status is `active`.
- The command prints one `decision:` line, then one `trust:` line per changed path.

## Driving it with drive-verify-trust

Preconditions:

- `$VERIFY_SDF_BIN` is the binary this run built.
- `$VERIFY_SDF_EVIDENCE` exists.
- `verify --help` mentions `--decision`.
- The drive creates its own git module and its own `--db`. It does not read `~/.sdf`.

- **One feature.** Run `.grok/skills/verify-sdf/scripts/drive-verify-trust.sh <feature>` with a feature name from Sub-features. The script exits 0 only when that feature's checks pass. `result.txt` is `pass`.
- **Stdout.** `stdout.txt` is exactly the lines named in that sub-feature. `trust-reject-old` leaves `stdout.txt` empty.
- **Exit.** `exit-code.txt` is 0, 1, or 2 as that sub-feature says.
- **Tree.** For `trust-red`, `trust-green`, `trust-unscored-text`, and `trust-unscored-compile`, `tree.txt` lists the same sha256 before and after the command.

## Gotchas

- A clean tree has a `decision:` line and no `trust:` line. `trust-missing` and `trust-inactive` use a clean tree.
- `trust-red` commits a test that expects 1, then inserts `n = 1` in the working tree. The fault removes that inserted line. The test then fails. The test file itself is not a diff.
- `trust-green` only appends `Unused`. The test still expects 0.
- `trust-unscored-compile` replaces `return n` with `return n + 0`. Removing that added line leaves a function with no return. `[build failed]` is unscored, not red.
- The script deletes its temp module on exit, including on failure. The proof that remains is the evidence directory.
- Do not point this drive at the sdf checkout. A dirty product tree would be faulted.
