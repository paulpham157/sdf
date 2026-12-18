# sdf-recall verification map

This directory is the maintained source for verifying `sdf-recall` judge setup on the built binary. Read this index, then use the matching feature file.

## Baseline preconditions

- Build `./cmd/sdf-recall` with `CGO_ENABLED=0` into `$VERIFY_SDF_RECALL_BIN`.
- Set `VERIFY_SDF_RECALL_EVIDENCE` to the run directory.
- Set `VERIFY_SDF_RECALL_BASE` before `recall-workflow` or `issue-open`.
- Each command runs with a temp `HOME` and a temp working directory. The parent `SDF_RECALL_*` variables are not passed through.
- The judge key is generated for that process. Proof files say `<REDACTED>`.
- A judge URL in this map is `http://127.0.0.1` on a port the drive opened. The drive does not call `api.tokenrouter.com`.

## Driving conventions

- One feature per `drive-recall.sh` invocation.
- Record `command.txt`, `stdout.txt`, `stderr.txt`, `exit-code.txt`, and `result.txt`.
- Leave those files in place during cleanup.

## Proof and skip reporting

- A skip proof is the stderr line, the exit code, and the sandbox probes: an open curl to the loopback port returns 200, and the same curl inside the sandbox fails.
- A judge-call proof is the JSON report plus `requests.txt` for the one Chat Completions POST.
- A unit test is not a substitute for a feature in this map. `recall-tests` is the recall package test command itself.
- Report an unrun feature as unrun.

## Feature entry contract

Each feature file has an H1, one paragraph, then four H2 sections: `Sub-features`, `How to get to it (user POV)`, `Driving it with drive-recall`, `Gotchas`.

## Features

- [Judge skip](./judge-skip.md) runs `--judge` with no base URL and no key, prints a skip line, and exits 0 while the network is denied.
- [Empty base URL](./judge-no-fallback.md) runs `--judge` with a key and no base URL, prints a skip line, and does not contact a host.
- [Localhost judge](./judge-call.md) scores one saved case through Chat Completions on `127.0.0.1`.
- [Judge key env](./judge-key-env.md) shows the default key variable is `SDF_RECALL_API_KEY`.
- [Recall doc](./recall-doc.md) reads the judge section of `docs/recall.md`.
- [Recall workflow](./recall-workflow.md) checks `.github/workflows/recall-live.yml` against a base revision.
- [Recall tests](./recall-tests.md) runs `CGO_ENABLED=0 go test ./internal/decision/recall/...`.
- [Issue 284](./issue-open.md) checks the commit range and `CHANGELOG.md` for a closing keyword on `#284`.
