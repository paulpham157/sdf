# Localhost judge

A judge call scores one saved case when `--judge-base-url` is `http://127.0.0.1:<port>/v1`, `--judge-model` is set, and `SDF_RECALL_API_KEY` is set. The server is Chat Completions on that port. The sandbox allows outbound traffic only to that port.

## Sub-features

- `localhost-post` records one `POST /v1/chat/completions` with model `model-under-test` and `authorization=Bearer <REDACTED>`.
- `localhost-report` exits 0 and the JSON contains `rejection_recorded` and `model-under-test`.
- `localhost-only` lets a sandboxed curl reach the judge port and fails a sandboxed curl to a second loopback port.

## How to get to it (user POV)

- Put one saved case in a directory.
- Export `SDF_RECALL_API_KEY`.
- Run `go run ./cmd/sdf-recall --judge-cases <dir> --judge-base-url http://127.0.0.1:<port>/v1 --judge-model model-under-test --json`.

## Driving it with drive-recall

Preconditions:

- `$VERIFY_SDF_RECALL_BIN` is the binary this run built.
- `$VERIFY_SDF_RECALL_EVIDENCE` exists.
- Nothing in this feature points `--judge-base-url` at `api.tokenrouter.com`.

- **Command.** Run `.grok/skills/verify-sdf-recall/scripts/drive-recall.sh judge-call`. The script exits 0 and `result.txt` is `pass`.
- **Request.** `requests.txt` is `POST /v1/chat/completions model=model-under-test authorization=Bearer <REDACTED>`. `request-count.txt` is `1`.
- **Report.** `stdout.txt` contains `rejection_recorded` and `model-under-test`. `exit-code.txt` is `0`.
- **Network.** `network-allowed-http.txt` is `200`. `network-denied-exit.txt` is not `0`.
- **Key.** `env.txt` says `SDF_RECALL_API_KEY=<REDACTED>`.

## Gotchas

- The case is one `reject` paraphrase the drive writes under its temp directory. `--judge-cases` scores that file and does not start an agent CLI.
- The https form of `--judge-base-url` is the other URL shape the command accepts. This drive uses the localhost `http` form so the call stays on the port the sandbox allows.
- The Authorization value in `requests.txt` is already `<REDACTED>`. The server writes that word. It does not write the key.
