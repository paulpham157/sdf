Closes #550

## Summary

`sdf hook emit` can now send to a configured remote server over HTTPS, and session events travel as OTLP logs.

```text
sdf hook emit
  egress.Load        /etc/sdf/client.json > SDF_SERVER_URL > ~/.sdf/config/client.json
  egress.New         https, TLS 1.2+, custom CA, SPKI pin, no redirects, dial-time address check
  redact             error: send nothing, exit 0
  egress.RewriteHome home paths become ~ (remote only)
  hookSessionLog     session -> OTLP sdf.session log on /v1/logs
  POST               stall, 5xx: spool; 400/401/403/415: one stderr line, drop
```

With no configured server, delivery stays on loopback `127.0.0.1` and `[::1]`. `sdf check` warns about a project `.pi/settings.json` that sets a server URL.

## Evidence

- **Before:** `SDF_SERVER_URL` is ignored and the payload goes to loopback. `sdf hook emit session` posts flat JSON to `/v1/sessions`. (`00-before.txt`)
  **After:** The redacted payload reaches the non-loopback TLS stub, and session events go to `/v1/logs` as `sdf.session` logs.

| Done criterion | Status | Evidence |
| --- | --- | --- |
| With `SDF_SERVER_URL` set to an https URL, `sdf hook emit git-commit` delivers the redacted payload to a TLS stub on a non-loopback address, even when `--url` is loopback. | shown | `01-deliver.txt` |
| The server URL is read from `server_url` in `~/.sdf/config/client.json`, `SDF_SERVER_URL`, and a machine-wide managed file, in rising priority. | shown | `02-priority.txt` |
| A non-loopback http URL, a non-loopback `--url` with no configured server, TLS below 1.2, and an untrusted certificate each deliver nothing. | shown | `03-refuse.txt` |
| A custom CA (`ca_file` or `SDF_CA_FILE`) and an optional base64 SHA-256 SPKI pin (`spki_pin` or `SDF_SPKI_PIN`) work, and a wrong pin delivers nothing. | shown | `04-ca-pin.txt` |
| A CI check fails when non-test Go code sets `InsecureSkipVerify`. | shown | `05-insecure-skip-verify.txt` |
| A 3xx response is not followed, and a host resolving to a loopback or link-local address or `169.254.169.254` is refused at dial time. | shown | `06-redirect-ssrf.txt` |
| A server URL in a repo file is ignored, and `sdf check` reports a project `.pi/settings.json` that tries to set it. | shown | `07-repo-file.txt` |
| A redactor error sends nothing off the machine and exits 0. | shown | `08-redactor-error.txt` |
| A stalled or 503 server returns within about 1 second with exit 0 and spools the redacted payload. | shown | `09-spool.txt` |
| Status 400, 401, 403, or 415 prints one stderr line and drops the payload without spooling it. | shown | `10-client-errors.txt` |
| A payload sent or spooled for a non-loopback server has every home path, including repo and cwd fields, rewritten to start with `~`, while a loopback send keeps full paths. | shown | `11-home-paths.txt` |
| `sdf hook emit session` posts an OTLP/JSON `sdf.session` log with `event_time_unix_nano` and a deterministic `sdf.event_id` to `/v1/logs`, also for an installed hook that passes `/v1/sessions`. | shown | `12-session-otlp.txt` |
| The receiver stores that log with the same name, tool, session id, reason, and cwd as `/v1/sessions`, stores no duplicate on replay, and still accepts `/v1/sessions`. | shown | `13-receiver.txt` |
| Plain HTTP to `127.0.0.1` and `[::1]` with no configured server still works, and `go test ./...` passes. | shown | `14-loopback.txt`, `14-go-test.txt`, `14-go-test-sandbox-node-wrapper.txt` |
| The hardened client lives in `internal/egress`, and `docs/receiver.md` and `CHANGELOG.md` describe the change. | shown | `15-package-docs.txt` |

- The redactor error was injected, because no CLI input makes the production redactor fail.
- `sdf.event_id` is a hash of the event and its emit time, so it is reproducible from those inputs and stays fixed across spool replays.
- `go test ./...` passes with the real `node` binary on `PATH`. The sandbox's `node` wrapper breaks `TestJSHooksSendTheReceiverToken` on the base commit too.

## Merge Danger

**Door:** two-way

Remote delivery is opt-in and `POST /v1/sessions` still works.

**Blast Radius:** hooks

Every session hook now uses `/v1/logs`. A remote server receives `~` paths, so it cannot match them to absolute local checkouts.
