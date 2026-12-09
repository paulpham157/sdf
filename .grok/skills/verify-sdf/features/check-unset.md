# Check unset

`sdf init grok --check` with neither internal variable set prints one line that says the endpoint does not match and the header is unset. The line does not contain the header value. A down receiver does not hide the line and does not have to make this feature fail.

## Sub-features

- `check-both-false` prints the verbatim default traces URL with `false` and `GROK_INTERNAL_OTLP_HEADERS set: false`.
- `check-no-value` keeps `Authorization`, `Bearer`, and `SDF_OTLP_TOKEN` off the report line that contains `GROK_INTERNAL_OTLP_HEADERS set`.

## How to get to it (user POV)

- Run `sdf init grok --check` in a shell where `GROK_INTERNAL_OTLP_TRACES_ENDPOINT` and `GROK_INTERNAL_OTLP_HEADERS` are unset.

## Driving it with drive-init-grok

Preconditions:

- `$VERIFY_SDF_BIN` is the binary this run built.
- `$VERIFY_SDF_EVIDENCE` exists.
- Nothing is required to listen on port 4318.

- **Report.** Run `.grok/skills/verify-sdf/scripts/drive-init-grok.sh check-unset`. The script exits `0` and `result.txt` is `pass`.
- **Line.** `stdout.txt` contains `internal spans: GROK_INTERNAL_OTLP_TRACES_ENDPOINT=http://127.0.0.1:4318/v1/traces: false; GROK_INTERNAL_OTLP_HEADERS set: false`.
- **Probe.** `exit-code.txt` may be `1` when the receiver is down. Do not treat that as a failed feature.

## Gotchas

- `--check` also prints the init text, including the header export template. The forbidden match is a single line that both looks like a token and contains `GROK_INTERNAL_OTLP_HEADERS set`.
- A trailing slash, or a URL without `/v1/traces`, is not this feature. Those stay `false`. The unit test covers them. This map entry is the unset process.
- The script unsets the two variables for the child. A value in the parent shell must not leak in.
