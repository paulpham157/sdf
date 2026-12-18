---
name: verify-sdf-recall
description: "Drive sdf-recall the way a user does and keep the proof. Use for sdf-recall --judge with no base URL, an empty judge base URL, the SDF_RECALL_API_KEY default, a localhost Chat Completions judge, docs/recall.md judge setup, or the recall-live workflow file."
---

# Verify sdf-recall

`sdf-recall` is a separate command from `sdf`. This skill builds `./cmd/sdf-recall` once, then runs that binary. It does not start `sdf serve`, and it does not open `~/.sdf`. A judge call in this skill goes to a loopback server the drive starts. The drive does not use `api.tokenrouter.com`.

Evidence lives in `$VERIFY_SDF_RECALL_EVIDENCE`, which defaults to a new directory under `~/.cache/verify-sdf-recall/runs/<stamp>/` when Launch sets it. Cleanup deletes the temp home and the loopback server. It leaves the proof files.

## Launch

From the repo root:

```bash
stamp=$(date +%Y%m%dT%H%M%S)
export VERIFY_SDF_RECALL_EVIDENCE="${VERIFY_SDF_RECALL_EVIDENCE:-$HOME/.cache/verify-sdf-recall/runs/$stamp}"
mkdir -p "$VERIFY_SDF_RECALL_EVIDENCE"
export VERIFY_SDF_RECALL_BIN="$VERIFY_SDF_RECALL_EVIDENCE/sdf-recall"
CGO_ENABLED=0 go build -o "$VERIFY_SDF_RECALL_BIN" ./cmd/sdf-recall
```

Ready means `$VERIFY_SDF_RECALL_BIN` exists and Doctor passes. There is no server port and no migration. The loopback judge starts inside a drive and stops when that drive exits.

A prove run may point `VERIFY_SDF_RECALL_EVIDENCE` at a temp directory. `VERIFY_SDF_RECALL_BASE` is the git revision a workflow or issue drive compares against.

Teardown is in Cleanup. Build into `$VERIFY_SDF_RECALL_BIN`, not `./sdf-recall` in the repo root.

## Doctor

Run this before a drive when a command looks wrong. It only reads. Use a temp `HOME`.

```bash
test -x "$VERIFY_SDF_RECALL_BIN"
home=$(mktemp -d)
env -i HOME="$home" TMPDIR="$home" PATH="/usr/bin:/bin" \
  "$VERIFY_SDF_RECALL_BIN" --help >"$VERIFY_SDF_RECALL_EVIDENCE/doctor-stdout.txt" 2>"$VERIFY_SDF_RECALL_EVIDENCE/doctor-stderr.txt"
echo $? >"$VERIFY_SDF_RECALL_EVIDENCE/doctor-exit.txt"
rm -rf "$home"
```

The exit status is 2. `doctor-stderr.txt` contains `usage: sdf-recall` and `--judge-base-url`. If the binary is missing, repeat Launch.

## Drive

The drive is `.grok/skills/verify-sdf-recall/scripts/drive-recall.sh`. One feature per invocation. Each command feature uses a temp `HOME` and a temp working directory, and passes an `env -i` environment so the parent shell's `SDF_RECALL_*` and `TOKENROUTER_API_KEY` do not leak in. The judge key is a value the script generates for that process. Proof files store `<REDACTED>` in its place.

```bash
VERIFY_SDF_RECALL_BIN="$VERIFY_SDF_RECALL_BIN" \
VERIFY_SDF_RECALL_EVIDENCE="$VERIFY_SDF_RECALL_EVIDENCE" \
VERIFY_SDF_RECALL_BASE="$VERIFY_SDF_RECALL_BASE" \
  .grok/skills/verify-sdf-recall/scripts/drive-recall.sh <feature>
```

`<feature>` is one of `judge-skip`, `judge-no-fallback`, `judge-call`, `judge-key-env`, `recall-doc`, `recall-workflow`, `recall-tests`, `issue-open`. `recall-workflow` and `issue-open` need `VERIFY_SDF_RECALL_BASE`. The script exits 0 only when that feature's checks pass. `result.txt` is `pass` or the first failed check.

Read `features/README.md` and the feature file before driving. Drive the feature the file names.

A skip feature runs the binary under `sandbox-exec` with network denied. Before the command, the script requests a loopback port from outside the sandbox and again from inside it. The outside request gets HTTP 200. The inside request fails. The command then runs in that same sandbox. A pass is the skip line and exit 0 while that sandbox is denying connections.

`judge-call` allows outbound network only to the loopback judge port. A second loopback port stays denied. The command is `sdf-recall --judge-cases` with `--judge-base-url http://127.0.0.1:<port>/v1`, `--judge-model model-under-test`, and `SDF_RECALL_API_KEY` set. That is the localhost form of a Chat Completions judge. The script records one `POST /v1/chat/completions`.

## Evidence

Each feature directory contains:

- `command.txt`, the argv
- `stdout.txt` and `stderr.txt`
- `exit-code.txt`
- `result.txt`, `pass` or the first failed check
- `head.txt`, `git rev-parse HEAD` when the drive ran

Command features also contain `env.txt` (`SDF_RECALL_API_KEY` is `<REDACTED>` or `unset`) and `user-command.txt` (the `go run ./cmd/sdf-recall` form). Sandbox features contain `sandbox.txt` and the curl probe files. `judge-call` contains `requests.txt`.

The built binary is the `main` package `go run ./cmd/sdf-recall` compiles. Launch builds it so the connection check is the recall process, separate from the Go tool's module lookup.

## Cleanup

Each drive deletes its temp directory and stops the loopback server it started, including on failure. Kill the pid the drive printed into its own process list. Do not `kill` by process name.

To drop a run's binary but keep the proof:

```bash
rm -f "$VERIFY_SDF_RECALL_EVIDENCE/sdf-recall"
```

Leave the feature files in place. A cleanup that deletes `stdout.txt`, `stderr.txt`, `exit-code.txt`, `command.txt`, or `result.txt` failed.

## Helpers

`.grok/skills/verify-sdf-recall/scripts/drive-recall.sh` drives one feature. `.grok/skills/verify-sdf-recall/scripts/drive-judge-server.py` is the loopback server that script starts. Invoke the shell script with the variables in Drive.

When this map drifts from the command, use `/maintain-verification-skill`.
