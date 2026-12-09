# Write omits variables

`sdf init grok --write --port 5318` still prints the internal-span lines for that port. `config.toml` and `hooks/sdf-session.json` do not contain `GROK_INTERNAL_OTLP`.

## Sub-features

- `write-prints` prints `http://127.0.0.1:5318/v1/traces` in the traces export.
- `write-files` creates the telemetry file and the session hook.
- `write-omits` leaves both files free of `GROK_INTERNAL_OTLP`.

## How to get to it (user POV)

- Run `sdf init grok --write --port 5318` against an empty `GROK_HOME`.

## Driving it with drive-init-grok

Preconditions:

- `$VERIFY_SDF_BIN` is the binary this run built.
- `$VERIFY_SDF_EVIDENCE` exists.
- The drive's `GROK_HOME` starts empty.

- **Write.** Run `.grok/skills/verify-sdf/scripts/drive-init-grok.sh write-omits-variables`. The script exits `0` and `result.txt` is `pass`.
- **Stdout.** `stdout.txt` contains `export GROK_INTERNAL_OTLP_TRACES_ENDPOINT='http://127.0.0.1:5318/v1/traces'`.
- **Files.** The script checks both written files before it deletes the temp home. `exit-code.txt` is `0`.

## Gotchas

- `grep` exits 2 when a path is missing. A check written as `if grep` then treats a missing file as success. This drive fails that case itself by requiring both files to exist.
- An existing `[telemetry]` table is left unchanged and still gets the printed lines. That case is in `internal/setup/grok_test.go`. This feature is the fresh write.
- The session hook URL is `/v1/sessions`. The traces export is `/v1/traces`. Both may appear in stdout. Only the files are forbidden from containing `GROK_INTERNAL_OTLP`.
