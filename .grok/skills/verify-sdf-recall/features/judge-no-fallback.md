# Empty base URL

`sdf-recall --judge` with `SDF_RECALL_API_KEY` set and no base URL prints a skip line and exits 0. The output does not name `api.tokenrouter.com`. The process runs in the same network-denied sandbox as the skip feature.

## Sub-features

- `empty-base-skip` prints `sdf-recall: skipped, judge base URL is unset`.
- `empty-base-exit` exits 0.
- `empty-base-offline` completes that skip after the sandboxed probe connection has failed.
- `empty-base-host` leaves `api.tokenrouter.com` and `tokenrouter.com` out of stdout and stderr.

## How to get to it (user POV)

- Export `SDF_RECALL_API_KEY` to a key you invented for this shell.
- Leave `--judge-base-url` and `SDF_RECALL_JUDGE_BASE_URL` unset.
- Run `go run ./cmd/sdf-recall --judge`.

## Driving it with drive-recall

Preconditions:

- `$VERIFY_SDF_RECALL_BIN` is the binary this run built.
- `$VERIFY_SDF_RECALL_EVIDENCE` exists.

- **Command.** Run `.grok/skills/verify-sdf-recall/scripts/drive-recall.sh judge-no-fallback`. The script exits 0 and `result.txt` is `pass`.
- **Line.** `stderr.txt` contains `sdf-recall: skipped, judge base URL is unset`.
- **Exit.** `exit-code.txt` is `0`.
- **Key.** `env.txt` says `SDF_RECALL_API_KEY=<REDACTED>`. The key value is not in `stdout.txt`, `stderr.txt`, or `command.txt`.
- **Network.** `network-open-http.txt` is `200`. `network-denied-exit.txt` is not `0`.
- **Host.** `stdout.txt` and `stderr.txt` do not contain `tokenrouter.com`.

## Gotchas

- The skip line for a set key does not repeat the variable name. The unset-key line is `judge-skip`.
- A fallback that dialed a host would fail inside this sandbox and the exit would not be 0, or stderr would name the host. The stored result is the skip line and exit 0.
