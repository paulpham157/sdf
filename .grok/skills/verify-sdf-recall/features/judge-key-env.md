# Judge key env

With a base URL set and `SDF_RECALL_API_KEY` unset, `sdf-recall` exits 2 and prints `sdf-recall: judge requires SDF_RECALL_API_KEY`. `TOKENROUTER_API_KEY` set in the same shell does not satisfy that check and is not named in the message.

## Sub-features

- `default-name` prints `sdf-recall: judge requires SDF_RECALL_API_KEY`.
- `default-exit` exits 2.
- `vendor-env-ignored` leaves `TOKENROUTER_API_KEY` out of stderr and sends no POST.

## How to get to it (user POV)

- Export `TOKENROUTER_API_KEY`. Leave `SDF_RECALL_API_KEY` unset. Leave `--judge-key-env` unset.
- Run `go run ./cmd/sdf-recall --judge-cases <dir> --judge-base-url http://127.0.0.1:<port>/v1 --judge-model model-under-test`.

## Driving it with drive-recall

Preconditions:

- `$VERIFY_SDF_RECALL_BIN` is the binary this run built.
- `$VERIFY_SDF_RECALL_EVIDENCE` exists.

- **Command.** Run `.grok/skills/verify-sdf-recall/scripts/drive-recall.sh judge-key-env`. The script exits 0 and `result.txt` is `pass`.
- **Line.** `stderr.txt` contains `sdf-recall: judge requires SDF_RECALL_API_KEY` and does not contain `TOKENROUTER_API_KEY`.
- **Exit.** `exit-code.txt` is `2`.
- **Env.** `env.txt` says `SDF_RECALL_API_KEY=unset` and `TOKENROUTER_API_KEY=<REDACTED>`.
- **Request.** `request-count.txt` is `0`.
- **Network.** `network-denied-exit.txt` is not `0`. The command runs in that sandbox, so the refusal happens with connections denied.

## Gotchas

- Exit 2 here is the feature's expected status. `result.txt` is still `pass` when that status is 2 and the line names `SDF_RECALL_API_KEY`.
- The skip line that names `SDF_RECALL_API_KEY` when both the base URL and the key are unset is `judge-skip`.
