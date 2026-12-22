# Recall tests

`CGO_ENABLED=0 go test ./internal/decision/recall/...` exits 0. The recall, judge, and live packages each print `ok`.

## Sub-features

- `recall-ok` exits 0.
- `packages-ok` prints `ok` for `internal/decision/recall`, `internal/decision/recall/judge`, and `internal/decision/recall/live`.

## How to get to it (user POV)

- From the repo root, run `CGO_ENABLED=0 go test ./internal/decision/recall/...` with `HOME` set to a temp directory.

## Driving it with drive-recall

Preconditions:

- `$VERIFY_SDF_RECALL_EVIDENCE` exists.
- The working directory is the repo root.

- **Command.** Run `.grok/skills/verify-sdf-recall/scripts/drive-recall.sh recall-tests`. The script exits 0 and `result.txt` is `pass`.
- **Exit.** `exit-code.txt` is `0`.
- **Packages.** `stdout.txt` contains an `ok` line for the recall package, the judge package, and the live package.

## Gotchas

- The script unsets `SDF_RECALL_API_KEY`, `TOKENROUTER_API_KEY`, and the judge base URL variables for the test process. It sets `HOME` to a temp directory.
- A failure in another package, outside `./internal/decision/recall/...`, is not this feature.
