Closes #591

## Summary

`sdf serve --forward` and `sdf start --forward` run a loopback forwarder. Agents keep exporting to `127.0.0.1:4318` without a token, and the forwarder delivers redacted batches to `sdf-server` with the user's stored credential.

```text
agent --OTLP/HTTP--> forwarder (127.0.0.1:4318)
  receiver guards and limits
  selective storage rules
  secret scan, home paths -> ~ for an off-machine server
  sdf.redactor.* envelope, sdf.event_id for untimed logs and metrics
  write to ~/.sdf/spool, then answer 200
    one sender --Bearer + egress rules--> sdf-server
      network error, timeout, 408, 429, 5xx: retry with backoff (max 60s)
      401, 403: pause until the credential changes or a restart
      other 3xx, 4xx: drop with one log line
```

Without `--forward`, `sdf` stores locally as before. `sdf hook emit` now also removes per-user `sdf_<kind>_<id>_<secret>` tokens.

## Evidence

- **Before:** `sdf serve --forward` exits 2 with `unrecognized arguments: --forward` (`before.txt`).
  **After:** `sdf start --forward` queues three batches while `sdf-server` is down (`mode=forward`, `queued=3`). They survive `sdf restart` and `sdf stop`/`sdf start`, drain once the server is up, and are stored with `actor_id=alice`. `sdf summary` matches direct ingest (`cli-drive.txt`).

`forwarder-tests.log` is the black-box suite that drives the built `sdf` and `sdf-server` binaries. `seam-tests.log` injects redactor faults and checks the backoff cap in-process.

### Done Criteria

| # | Done Criterion | Result | Evidence | Tests |
|---|---|---|---|---|
| 1 | `sdf serve --forward` and `sdf start --forward` listen on the same loopback address and port as the local receiver. `sdf stop`, `sdf status`, and `sdf restart` manage that process, and `--write-config` keeps the setting. | shown | `cli-drive.txt`, `forwarder-tests.log` | `TestForwardLifecycle`, `TestForwardDefaultAndIPv6Address` |
| 2 | Without `--forward`, `sdf serve` and `sdf start` store locally as before, even when a server is configured. | shown | `forwarder-tests.log`, `cli-drive.txt` | `TestWithoutForwardStoresLocally` |
| 3 | `--forward` exits non-zero with a one-line reason when no server is configured, the credential is missing or invalid, the bind host is not `127.0.0.1` or `::1`, or the configured server is the forwarder's own address. | shown | `cli-drive.txt`, `forwarder-tests.log` | `TestForwardRefusesBadSetup` |
| 4 | `POST /v1/traces`, `/v1/metrics`, and `/v1/logs` accept OTLP JSON and protobuf, plain or gzip, and each reaches the same path on the server. Agents need no token. Other paths, including `/v1/sessions`, are not forwarded. | shown | `forwarder-tests.log`, `cli-drive.txt` | `TestForwardAcceptsEncodings` |
| 5 | The receiver's Host and Origin refusals and its body, gzip, and connection limits apply. An unparseable body gets 400 and an unsupported media type gets 415, and neither is forwarded. | shown | `forwarder-tests.log`, `cli-drive.txt` | `TestForwardKeepsReceiverGuards`, `TestForwardKeepsConnectionLimit` |
| 6 | Every batch goes through the same selective storage rules as local storage, whether or not it holds a secret. For a fixture, the attributes and bodies `sdf-server` stores through the forwarder match direct ingest, apart from the redactor envelope, stamped event ids, scanned secrets, and rewritten home paths. | shown | `forwarder-tests.log` | `TestForwardMatchesDirectIngest`, `TestForwardDropsUnkeptContent` |
| 7 | Provider keys, JWTs, PEM blocks, bearer values, URL secrets, and per-user `sdf_<kind>_<id>_<secret>` tokens placed in any remaining string field (resource, scope, record, span event, span link, and metric point attributes, span names, status messages, and kept prompts) do not reach the server or the spool. `sdf hook emit` also removes that token shape. | shown | `forwarder-tests.log` | `TestForwardRemovesSecrets`, `TestHookEmitRemovesUserToken` |
| 8 | A capture test finds no content that selective storage drops, such as successful tool output, in what the server receives or in the spool. OTLP fields the redactor cannot inspect, such as bytes values and unknown protobuf fields, are dropped. | shown | `forwarder-tests.log` | `TestForwardDropsUnkeptContent` |
| 9 | A redactor error, panic, or timeout answers 5xx, spools nothing, sends nothing, and leaves the forwarder running. | shown | `seam-tests.log` | `TestForwardSeams` |
| 10 | For an off-machine server, home paths in every remaining string are sent as `~`. A loopback server receives full paths. | shown | `forwarder-tests.log` | `TestForwardOffMachine/home_paths`, `TestForwardRewritesHomeInSpool`, `TestForwardKeepsHomeForLoopback` |
| 11 | Each forwarded resource carries `sdf.redactor.version`, `sdf.redactor.ruleset_sha256`, `sdf.redactor.policy`, and `sdf.redactor.counts` with rule ids and counts only. Client-supplied values for those keys are replaced. | shown | `forwarder-tests.log`, `cli-drive.txt` | `TestForwardRedactorEnvelope` |
| 12 | Session ids, trace and span ids, timestamps, model names, token counts, and `sdf.git_commit_id` survive, so that `sdf summary` for a fixture gives the same sessions, tokens, and cost through the forwarder as through direct ingest. | shown | `forwarder-tests.log`, `cli-drive.txt` | `TestForwardKeepsIdentityFields`, `TestForwardMatchesDirectIngest` |
| 13 | The server receives only the stored credential as a Bearer token. No inbound header, including `Authorization`, `Cookie`, and `x-userid`, is passed on. The token never appears in process arguments, logs, or spool files. | shown | `forwarder-tests.log` | `TestForwardCredentialAndHeaders` |
| 14 | Delivery uses the existing egress rules: server precedence, https with TLS 1.2 or newer off the machine, custom CA, SPKI pin, no redirects, and dial-time refusal of loopback, link-local, and metadata addresses. | shown | `forwarder-tests.log` | `TestForwardPrecedenceAndTrust`, `TestForwardOffMachine` |
| 15 | The forwarder answers 200 in the request's encoding only after the redacted batch is on disk under `~/.sdf/spool` (directories `0700`, files `0600` on Unix). If it cannot be written, the answer is 503. A stalled server does not delay that answer. | shown | `forwarder-tests.log`, `cli-drive.txt` | `TestForwardSpoolsBeforeAnswering`, `TestForwardSpoolWriteFailure`, `TestForwardAcceptsEncodings` |
| 16 | One sender delivers batches oldest first per signal and retries network errors, timeouts, 408, 429, and 5xx with backoff up to 60 seconds, honoring `Retry-After` within that cap. Recovery needs no new traffic. | shown | `forwarder-tests.log`, `seam-tests.log` | `TestForwardOrderAndSingleSender`, `TestForwardRetries`, `TestForwardHonorsRetryAfter`, `TestForwardSeams` |
| 17 | Batches queued before the forwarder is killed are delivered after it starts again. A batch as large as the receiver's body limit survives the spool. | shown | `forwarder-tests.log` | `TestForwardSurvivesKill`, `TestForwardLargeBatchSurvivesSpool` |
| 18 | The spool keeps its shared 256 MiB cap, 7-day expiry, and drop-oldest rule. A batch is delivered only to the server it was queued for, and existing hook queues still drain. | shown | `forwarder-tests.log` | `TestForwardSharesSpoolCap`, `TestForwardSpoolExpiry`, `TestForwardQueueIsBoundToItsServer`, `TestForwardLeavesHookQueuesDraining` |
| 19 | Replaying a delivered batch stores no duplicate on `sdf-server`, including logs and metrics that arrived without a timestamp. The forwarder stamps a stable `sdf.event_id` on those before spooling. | shown | `forwarder-tests.log` | `TestForwardReplayStoresOnce` |
| 20 | On 401 or 403 the batch stays queued, delivery pauses, and one log line says to replace the credential. Delivery resumes within 60 seconds of a credential change or after a restart. Other 3xx and 4xx drop the batch with one log line that holds no payload. | shown | `forwarder-tests.log` | `TestForwardPausesOnAuthFailure`, `TestForwardDropsRejectedBatches` |
| 21 | In forward mode nothing is written to the local SQLite store and local session transcripts are not read. | shown | `forwarder-tests.log`, `cli-drive.txt` | `TestForwardLeavesLocalStoreAndTranscripts` |
| 22 | `sdf status` for a forwarding daemon also prints the mode, the server URL, and the number of queued batches. | shown | `cli-drive.txt`, `forwarder-tests.log` | `TestForwardStatus` |
| 23 | End to end, a batch sent through the forwarder to a real `sdf-server` is stored with the `actor_id` of the token owner. | shown | `cli-drive.txt`, `forwarder-tests.log` | `TestForwardAttributesToTokenOwner` |
| 24 | With a server configured, `sdf init` output for agents points at the loopback forwarder and prints no team token or instruction to put one in an exporter header. | shown | `init.txt`, `forwarder-tests.log` | `TestInitPointsAtForwarder` |
| 25 | `docs/receiver.md` and `docs/agents.md` tell users to reach `sdf-server` through the forwarder and no longer tell them to put a per-user token in `OTEL_EXPORTER_OTLP_HEADERS`. `CHANGELOG.md` and `GLOSSARY.md` describe the forwarder. | shown | `docs.txt`, `forwarder-tests.log` | `TestDocsDescribeForwarder` |
| 26 | The `sdf` binary still embeds no UI or gRPC server, the change builds for Windows, and `gofmt`, lint, and `go test ./...` pass. | shown | `build-checks.txt`, `go-test.log`, `forwarder-tests.log` | `TestForwarderBuild` |

"Invalid credential" means what the existing client credential check rejects: a missing, empty, multi-token, or too widely readable file. A single-word value the server does not recognize is handled by the 401 pause.

## Merge Danger

**Door:** two-way

The mode is opt-in and adds no store migration. Batches left in `~/.sdf/spool` after a rollback are not delivered by an older `sdf`.

**Blast Radius:** ingest

The change touches shared code in `internal/otlp`, `internal/server`, the daemon commands, and the hook spool and scanner. In forward mode any local process can send telemetry that `sdf-server` records under the credential's owner.
