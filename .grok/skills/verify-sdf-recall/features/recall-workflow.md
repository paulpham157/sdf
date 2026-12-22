# Recall workflow

`.github/workflows/recall-live.yml` matches the base revision. This drive records the diff and the exit code. It does not edit the file.

## Sub-features

- `workflow-same` is an empty diff and exit 0 from `git diff --exit-code <base> HEAD -- .github/workflows/recall-live.yml`.

## How to get to it (user POV)

- Diff `.github/workflows/recall-live.yml` between the base revision and the current commit.

## Driving it with drive-recall

Preconditions:

- `VERIFY_SDF_RECALL_BASE` is the base revision.
- `$VERIFY_SDF_RECALL_EVIDENCE` exists.
- The working tree's `HEAD` is the commit under test.

- **Command.** Run `.grok/skills/verify-sdf-recall/scripts/drive-recall.sh recall-workflow`. The script exits 0 and `result.txt` is `pass`.
- **Diff.** `stdout.txt` is empty. `exit-code.txt` is `0`.
- **Argv.** `command.txt` names `recall-live.yml` and the base revision.

## Gotchas

- An empty diff is the proof the file is unchanged, including when the file still mentions a vendor host. This feature does not rewrite that file.
