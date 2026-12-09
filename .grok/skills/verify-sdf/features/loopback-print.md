# Loopback print

`sdf init grok` with the default receiver prints the external-stream explanation, the internal-span exports, and no identity warning. It creates no Grok config file.

## Sub-features

- `loopback-sentences` prints the external-stream sentence before the internal-span sentence, both before the export lines.
- `loopback-exports` prints the default traces URL and the header line with the space default.
- `loopback-no-write` leaves `$GROK_HOME/config.toml` absent.
- `loopback-quiet` does not print `x-userid`.

## How to get to it (user POV)

- Run `sdf init grok` with no flags. The default host is `127.0.0.1` and the default port is `4318`.

## Driving it with drive-init-grok

Preconditions:

- `$VERIFY_SDF_BIN` is the binary this run built.
- `$VERIFY_SDF_EVIDENCE` exists.
- Doctor succeeded.

- **Print.** Run `.grok/skills/verify-sdf/scripts/drive-init-grok.sh loopback-print`. Exit code of the script is `0`. `result.txt` is `pass`.
- **Stdout.** `stdout.txt` contains `Grok Build's external stream exports metrics and logs, not traces.` and `Internal spans are a separate pipeline.` and `export GROK_INTERNAL_OTLP_TRACES_ENDPOINT='http://127.0.0.1:4318/v1/traces'` and `export GROK_INTERNAL_OTLP_HEADERS="Authorization=Bearer ${SDF_OTLP_TOKEN:- }"` and `Internal spans use these two variables, not the OTEL_EXPORTER_OTLP_* lines above.`
- **No warning.** `stdout.txt` does not contain `x-userid`.
- **No file.** The drive's temp `config.toml` was absent. `exit-code.txt` is `0`.

## Gotchas

- `sdf init grok` exits 0 here because it does not probe. A later `--check` is a different feature.
- The header line contains the characters `${SDF_OTLP_TOKEN:- }`. That is the text to paste. It is not an expanded token.
- `HOME` and `GROK_HOME` in the parent shell are not the drive's home. Read the script's temp directory only while the script runs. After it exits, that directory is gone. The proof is the evidence files.
