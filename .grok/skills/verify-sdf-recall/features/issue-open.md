# Issue 284

The commits from the base revision through `HEAD`, and the changelog diff in that range, do not contain a closing keyword for `#284`. `CHANGELOG.md` has a line that says this change does not close `#284`.

## Sub-features

- `no-closing-keyword` finds no `close`, `fix`, or `resolve` keyword aimed at `#284` in the commit messages or the changelog diff. A line that says `does not close` is not that keyword.
- `changelog-open` keeps a changelog line with `does not close` and `284`.

## How to get to it (user POV)

- Read `git log <base>..HEAD` and the `[Unreleased]` changelog entry for this change.

## Driving it with drive-recall

Preconditions:

- `VERIFY_SDF_RECALL_BASE` is the base revision.
- `$VERIFY_SDF_RECALL_EVIDENCE` exists.

- **Command.** Run `.grok/skills/verify-sdf-recall/scripts/drive-recall.sh issue-open`. The script exits 0 and `result.txt` is `pass`.
- **Scan.** `scan.txt` starts with `no closing keyword for #284` and contains `does not close`.
- **Exit.** `exit-code.txt` is `0`.

## Gotchas

- This drive reads git and `CHANGELOG.md`. It does not query GitHub and it does not edit an issue.
- The changelog link `[#284](...)` is not a closing keyword. The scan skips a line that says `does not close`.
