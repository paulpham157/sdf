# Owner confirm

`sdf decision confirm --id ID` appends an event for that same id. `sdf verify --decision ID` then prints `decision: active` for that hypothesis when no trust line is `green`. A hypothesis that was not confirmed stays inactive. A retracted id stays inactive, and a superseded id stays inactive.

## Sub-features

- `confirm-before` prints `decision: inactive` and exits 1 for a hypothesis, before confirm.
- `confirm-after` runs `sdf decision confirm --id` on that hypothesis, then prints `decision: active` and exits 0. The tree is clean, so no trust line is `green`.
- `confirm-unconfirmed` confirms one hypothesis and prints `decision: inactive` and exits 1 for a second hypothesis that was not confirmed.
- `confirm-closed` retracts one id and supersedes another, confirms both, and prints `decision: inactive` and exits 1 for each.
- `confirm-doc` prints the `docs/verify.md` line that says an owner confirm makes that same hypothesis id active for `sdf verify`, and that a retracted or superseded id stays inactive. The grep exits 0.

## How to get to it (user POV)

- Add a hypothesis with `sdf decision add --id ID --status hypothesis`.
- Run `sdf verify --decision ID`. A hypothesis prints `decision: inactive` and exits 1.
- Run `sdf decision confirm --id ID` on that same id. It prints nothing.
- Run `sdf verify --decision ID` again. On a clean tree the line is `decision: active` and the exit is 0.
- An id you did not confirm still prints `decision: inactive`.
- `sdf decision retract --id ID` leaves that id inactive. `sdf decision link --relation supersedes` leaves the superseded id inactive. Confirm on either id leaves the verify line inactive.

## Driving it with drive-confirm

Preconditions:

- `$VERIFY_SDF_BIN` is the binary this run built.
- `$VERIFY_SDF_EVIDENCE` exists.
- `decision confirm --help` mentions `--id`.
- `verify --help` mentions `--decision`.
- The drive creates its own git module and its own `--db`. It sets `HOME` to a temp directory and unsets `SDF_DB`. It does not read `~/.sdf`.

- **One feature.** Run `.grok/skills/verify-sdf/scripts/drive-confirm.sh <feature>` with a name from Sub-features. The script exits 0 only when that feature's checks pass. `result.txt` is `pass`.
- **Commands.** `command.txt` lists every argv in order. `exit-code.txt` has one status per line in the same order. `stdout.txt` puts a `$ ` line before each command's output.
- **Verify line.** For `confirm-before`, `confirm-after`, `confirm-unconfirmed`, and `confirm-closed`, the verify block prints the `decision:` line that sub-feature names, and that command's status in `exit-code.txt` is the exit that sub-feature names.
- **Doc line.** `confirm-doc` runs `grep -n -F -e 'An owner confirm' docs/verify.md` from the repo root. `stdout.txt` is that line.

## Gotchas

- Confirm prints nothing on success. The decision line is the next verify.
- A clean tree has a `decision:` line and no `trust:` line. The verify commands use a clean tree, so no trust line is `green`.
- `confirm-after` and `confirm-before` each build a fresh store. The id in both is `guess`.
- `confirm-unconfirmed` confirms `guess` and verifies `open`.
- `confirm-closed` retracts `old` and records that `newer` supersedes `aged`, then confirms both and verifies both.
- `confirm-doc` reads `docs/verify.md`. It does not run `sdf verify`.
- The script deletes its temp module on exit, including on failure. The proof that remains is the evidence directory.
- Do not point this drive at the sdf checkout. A dirty product tree would be faulted.
