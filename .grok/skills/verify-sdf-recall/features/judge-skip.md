# Judge skip

`sdf-recall --judge` with no base URL and no key prints a skip line and exits 0. The process runs in a sandbox that has already failed a connection to an open loopback port.

## Sub-features

- `skip-line` prints `sdf-recall: skipped, judge base URL and SDF_RECALL_API_KEY are unset`.
- `skip-exit` exits 0.
- `skip-offline` completes that skip after a sandboxed connection to the probe port has failed.
- `skip-host` leaves `tokenrouter.com` out of stdout and stderr.

## How to get to it (user POV)

- Run `go run ./cmd/sdf-recall --judge` in a shell where the judge base URL and `SDF_RECALL_API_KEY` are unset.

## Driving it with drive-recall

Preconditions:

- `$VERIFY_SDF_RECALL_BIN` is the binary this run built.
- `$VERIFY_SDF_RECALL_EVIDENCE` exists.
- `sandbox-exec` and `curl` are on the machine.

- **Command.** Run `.grok/skills/verify-sdf-recall/scripts/drive-recall.sh judge-skip`. The script exits 0 and `result.txt` is `pass`.
- **Line.** `stderr.txt` contains `sdf-recall: skipped, judge base URL and SDF_RECALL_API_KEY are unset`.
- **Exit.** `exit-code.txt` is `0`.
- **Network.** `network-open-http.txt` is `200`. `network-denied-exit.txt` is not `0`. `sandbox.txt` is `(deny network*)` with no allow rule.
- **Host.** `stdout.txt` and `stderr.txt` do not contain `tokenrouter.com`.

## Gotchas

- `user-command.txt` is `go run ./cmd/sdf-recall --judge`. The process whose exit code is stored is `$VERIFY_SDF_RECALL_BIN`, the binary Launch built from that package.
- The script's curl probe is how the run shows the sandbox is denying connections. The recall process is the next command in that sandbox.
- `--judge` with an empty base returns before the live agent run. The drive uses a temp working directory so a relative `sdf-recall-out` is not created in the repo.
