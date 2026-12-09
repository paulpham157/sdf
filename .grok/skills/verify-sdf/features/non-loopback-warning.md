# Non-loopback warning

`sdf init grok --host example.com` prints the traces URL for that host and one warning that internal spans also send identity headers. It still creates no config file.

## Sub-features

- `remote-url` prints `http://example.com:4318/v1/traces` inside the traces export.
- `remote-warning` prints the `x-userid` warning before that export.
- `remote-no-write` leaves `config.toml` absent.

## How to get to it (user POV)

- Run `sdf init grok --host example.com`.

## Driving it with drive-init-grok

Preconditions:

- `$VERIFY_SDF_BIN` is the binary this run built.
- `$VERIFY_SDF_EVIDENCE` exists.

- **Print.** Run `.grok/skills/verify-sdf/scripts/drive-init-grok.sh non-loopback-warning`. The script exits `0` and `result.txt` is `pass`.
- **Warning and URL.** `stdout.txt` contains `warning: internal spans also send x-userid, x-teamid, and x-grok-client-version.` and `export GROK_INTERNAL_OTLP_TRACES_ENDPOINT='http://example.com:4318/v1/traces'`.
- **No file.** `exit-code.txt` is `0`.

## Gotchas

- `localhost`, `::1`, and any address in `127.0.0.0/8` are loopback. They belong to loopback print, and they must not show this warning.
- `example.com` is a name the endpoint check accepts. A host with a space fails before any line is printed. That failure is not this feature.
