---
name: verify-sdf
description: "Drive the sdf CLI the way a user does and keep the proof. Use for sdf init grok internal spans, other sdf init checks, or any time a change must be shown on the built binary rather than a unit test."
---

# Verify sdf

sdf is a local CLI. This skill builds `./cmd/sdf` once, then runs `sdf init grok` in a throwaway `HOME` and `GROK_HOME`. It does not start `sdf serve`. A down receiver can make `sdf init grok --check` exit 1. That exit is the probe, not the internal-span line.

Evidence lives in `~/.cache/verify-sdf/runs/<stamp>/`. Cleanup deletes only the temp home the drive created.

## Launch

From the repo root:

```bash
stamp=$(date +%Y%m%dT%H%M%S)
export VERIFY_SDF_EVIDENCE="$HOME/.cache/verify-sdf/runs/$stamp"
mkdir -p "$VERIFY_SDF_EVIDENCE"
export VERIFY_SDF_BIN="$VERIFY_SDF_EVIDENCE/sdf"
CGO_ENABLED=0 go build -o "$VERIFY_SDF_BIN" ./cmd/sdf
```

Ready means `$VERIFY_SDF_BIN` exists and `init --help` exits 0. There is no server port and no migration.

Teardown is in Cleanup. Do not `go build -o ./sdf` into the repo root for a proof run. That path is the developer binary, and a shared `./sdf` mixes runs.

## Doctor

Run this before a drive when a command looks wrong. It only reads.

```bash
test -x "$VERIFY_SDF_BIN"
"$VERIFY_SDF_BIN" init --help | grep -F grok
```

Both must succeed. `init --help` prints `grok` in the usage line. If the binary is missing, repeat Launch. Do not point `VERIFY_SDF_BIN` at a binary this run did not build.

## Drive

The drive is `.grok/skills/verify-sdf/scripts/drive-init-grok.sh`. It is one shot per feature. Each shot uses its own temp directory for `HOME` and `GROK_HOME`, unsets `GROK_INTERNAL_OTLP_TRACES_ENDPOINT` and `GROK_INTERNAL_OTLP_HEADERS`, and writes stdout, stderr, the sdf exit code, and `result.txt` under `$VERIFY_SDF_EVIDENCE/<feature>/`.

```bash
.grok/skills/verify-sdf/scripts/drive-init-grok.sh <feature>
```

`<feature>` is one of `loopback-print`, `non-loopback-warning`, `check-unset`, `write-omits-variables`. The script exits 0 only when that feature's observable checks pass. `check-unset` does not fail because the receiver probe exited 1.

Read `features/README.md` and the feature file before driving. Drive the feature the file names. Do not call a Go test and call that the proof.

## Evidence

Each feature directory contains:

- `command.txt`, the argv
- `stdout.txt` and `stderr.txt`
- `exit-code.txt`, the sdf process status
- `result.txt`, `pass` or the first failed check

A proof shows the command and the resulting state. For a print, that is the stdout lines. For a write, that is stdout plus the file bytes not containing `GROK_INTERNAL_OTLP`. For `--check`, that is the report line and the absence of the header value on that line.

Mocks are not used. The script builds nothing itself. Launch already produced the binary. `sdf init` without `--write` must leave `config.toml` absent. The script checks that path.

## Cleanup

`drive-init-grok.sh` deletes its temp directory when it exits, including on failure. Do not `kill` by process name. The drive does not leave a server.

To drop a run's binary but keep the proof:

```bash
rm -f "$VERIFY_SDF_EVIDENCE/sdf"
```

Leave `stdout.txt`, `stderr.txt`, `exit-code.txt`, `command.txt`, and `result.txt` in place. A cleanup that deletes those files failed.

## Helpers

`.grok/skills/verify-sdf/scripts/drive-init-grok.sh` is the only helper. Invoke it with `VERIFY_SDF_BIN` and `VERIFY_SDF_EVIDENCE` set, as in Drive.
