# Receiver

`./sdf serve` (foreground) and `sdf start` (daemon mode on macOS, Linux, and Windows) listen
for OTLP/HTTP on `http://127.0.0.1:4318` and write
`~/.sdf/data/sdf-telemetry.sqlite` by default. They do not listen for gRPC
and they do not serve the UI or `/api`. The foreground `sdf-server` binary
listens for that same OTLP/HTTP port, for OTLP/gRPC on `127.0.0.1:4317`, and
serves the UI at `http://127.0.0.1:4320/`. 4318 is the OTLP/HTTP default.
4317 is the OTLP/gRPC default. pi-otel exports there unless you change it,
and that default reaches `sdf-server`, not `sdf serve`. `sdf init pi` writes
http/json on 4318 for `sdf serve`. Authentication is off by default on
`sdf`; keep the bind address on localhost. On `sdf` override with `--host`,
`--port` (HTTP), and `--db`.
`--grpc-port` and `--ui-addr` on `sdf serve` or `sdf start` exit 2 and name
`sdf-server`. `sdf-server` accepts `--host`, `--port`, `--grpc-port`,
`--ui-addr`, `--db`, `--tls-cert`, and `--tls-key`. It always requires a
per-user token; see [sdf-server authentication](#sdf-server-authentication).
On `sdf`, `--otlp-token`, `--otlp-token-file`, `SDF_OTLP_TOKEN`, or
`SDF_OTLP_TOKEN_FILE` is optional bearer authentication, described below.

### SDF home and daemon mode

`sdf install` creates `~/.sdf/{bin,config,log,data}`, copies this binary to
`~/.sdf/bin/sdf`, migrates known artifacts from `~/.config/sdf` (including
`git-template` and an `otlp-token` file when present), and rewrites
`init.templateDir` when it still points at the legacy template path. It does
not start the daemon and does not edit shell rc files.

`sdf start` self-daemonizes (setsid on macOS and Linux; a detached process on
Windows), claims `~/.sdf/sdf.pid` with an exclusive
create before spawning so a concurrent second start fails, and reads
`~/.sdf/config/serve.json` when present. Flags override the file;
`--write-config` writes the effective settings back at mode `0600` and omits a
raw `--otlp-token` value (use `--otlp-token-file` / `otlp_token_file` to
persist a path). The previous `serve.json` is copied into a backup set first
(see [Backups and rollback](#backups-and-rollback)). `sdf stop` signals only a live process whose cmdline looks
like this binary's `__daemon` child; a reused foreign PID is refused.
Process output goes to `~/.sdf/log/sdf.log`, with lines that contain
`error`, `fatal`, or `warning:` also appended to `~/.sdf/log/sdf-error.log`.
Each HTTP request line (method, path, and status only; no prompt or body)
goes to `sdf.log` through the same writer. A request line such as
`"POST" "/v1/logs" 500` does not itself contain those words, so it stays in
`sdf.log`. A line that does, including a store error, is copied to the error
log as well. Both files rotate in-process at about
50 MiB and keep 10 backups. `sdf stop`, `sdf status`, and `sdf restart` manage
that daemon. On Windows, `sdf start`, `sdf status`, `sdf stop`, and
`sdf restart` run that same daemon.
`sdf start`, `sdf stop`, and `sdf restart` each hold an exclusive lock on
`~/.sdf/sdf.pid.lock` (mode `0600`, never removed) from their first read of
`sdf.pid` until they return, and `sdf restart` holds it across its stop and
its start. Two of them run one after the other, so one never removes a pid
file that another has just written: concurrent starts spawn one daemon, and a
stop racing a start cannot leave a running daemon without `sdf.pid`. A command
waits up to 30 seconds for the lock and then exits 1 with `another sdf start,
stop or restart is still running`. The daemon itself does not hold the lock,
and the kernel drops it when a command exits, even when it is killed.
`sdf status` reads without the lock. `sdf stop` with no `~/.sdf` reports that
the daemon is not running and creates nothing. Optional OS logrotate and newsyslog samples are in
[examples/sdf.logrotate](examples/sdf.logrotate) and
[examples/sdf.newsyslog.conf](examples/sdf.newsyslog.conf).

[![sdf serve: agent exporters, session hooks, and git hooks each POST to HTTP :4318 on their own (OTLP, JSON /v1/sessions, and /v1/logs); agents may also use gRPC :4317 on sdf-server; an optional bearer token applies to both listeners; both paths run record.Redact inside Store.Insert before the row is written to local SQLite; the UI and read-only commands read that store.](diagrams/02-receiver.png)](diagrams/02-receiver.png)

Source: [02-receiver.excalidraw](diagrams/02-receiver.excalidraw) (open in [Excalidraw](https://excalidraw.com); PNG from `npm run render` under `docs/diagrams`).

The HTTP receiver stores a body only for `Content-Type: application/json`
or `application/x-protobuf`. The type match is case-insensitive, and
parameters such as `charset` are allowed. Any other type, including a
missing `Content-Type`, `text/plain`, `multipart/form-data`, and
`application/x-www-form-urlencoded`, is HTTP 415 and is not written.
`POST /v1/sessions` accepts only `application/json` under that rule.
A request that includes an `Origin` header is HTTP 403 and is not written,
on every bind. Agent exporters, curl, and the git and session hooks do not
send `Origin`. A browser does, including a `no-cors` post of a
CORS-safelisted type, which is why the header is refused instead of
answered with CORS.

When the HTTP listener is bound to a loopback address, `Host` must be
`localhost`, `127.0.0.1`, or `[::1]`. The port may be omitted; a port that
is present has to be the bound port. Any other host is HTTP 403 and is not
written. That stops a page that rebinds its own name onto 127.0.0.1.
`--host` set to a non-loopback address does not apply this list. A remote
exporter sends whatever address it was given, and that bind is already an
exposure; `Origin` and the media-type check still apply. gRPC on 4317 is
`sdf-server`, and that listener has no `Host` check. Browsers do not speak
that protocol.

`sdf-server` serves a read-only UI at `http://127.0.0.1:4320/` unless
you pass `--no-ui`. `--ui-addr` moves the UI. `--host` does not: the page
stays on localhost when the receivers are bound wider. `--prices`, `--repo`,
`--github`, and `--budget` match `sdf summary` and apply to the page. `--budget`
names one local ceiling file; without it the page has no budget. `sdf serve`
and `sdf start` do not serve this page.

`GET /health` on the OTLP/HTTP port (`http://127.0.0.1:4318/health`)
returns `{"status":"ok"}`. The UI port does not serve it. HTTP exports are
`POST /v1/traces`, `POST /v1/metrics`, and `POST /v1/logs`. The body may use `Content-Length` or
`Transfer-Encoding: chunked`. pi-otel HTTP posts
are chunked and omit `Content-Length`. When both headers are present, chunked
encoding wins. `Content-Encoding: gzip` is inflated after the body is
framed, and the decompressed size is capped at the per-request body limit
(8,000,000 bytes unless `--max-body-bytes` says otherwise). At most one
non-identity coding is accepted. `identity, gzip` and `gzip, identity`
are that one gzip layer. A second gzip, or any other coding, is HTTP 415.
gRPC clients call the OTLP `TraceService`,
`MetricsService`, and `LogsService` `Export` RPCs, and may gzip the message.

### Resource limits

Each listener has its own connection cap. `sdf` has the OTLP/HTTP listener.
`sdf-server` has that listener, the OTLP/gRPC listener, and the UI. The numbers below are the defaults. They are large enough for several
local agents and small enough that a client cannot open connections, or
hold request bytes, without bound. A flag overrides the matching
environment variable. Leaving both unset uses the default. `0` and a
negative value are rejected at startup; they do not turn the limit off.
A per-address or per-token cap higher than the connection cap is lowered
to the connection cap. The in-flight budget must be at least one maximum
body, so one accepted request always fits when nothing else is in flight.

| Limit | Flag | Environment | Default |
| --- | --- | --- | --- |
| Connections on one listener | `--max-conns` | `SDF_MAX_CONNS` | 128 |
| Connections from one address | `--max-conns-per-ip` | `SDF_MAX_CONNS_PER_IP` | 64 (not applied on a loopback bind) |
| Authenticated requests in flight | `--max-conns-per-token` | `SDF_MAX_CONNS_PER_TOKEN` | 64 |
| One request body, including after gzip | `--max-body-bytes` | `SDF_MAX_BODY_BYTES` | 8000000 |
| Bytes buffered at once | `--max-inflight-bytes` | `SDF_MAX_INFLIGHT_BYTES` | 67108864 |
| Time to send headers | `--read-header-timeout` | `SDF_READ_HEADER_TIMEOUT` | 5s |
| Time to send an HTTP body or a gRPC message | `--read-timeout` | `SDF_READ_TIMEOUT` | 30s |
| Keep-alive idle time | `--idle-timeout` | `SDF_IDLE_TIMEOUT` | 90s |

Durations use Go's notation (`5s`, `1m30s`). The same connection numbers
and the three timeouts apply to the UI. The UI's write timeout stays 3
minutes so a `--github` refresh can finish. The byte caps apply to OTLP
bodies only.

An idle keep-alive connection counts toward the connection cap until it
closes or the idle timeout fires. The same connection also closes after
1000 requests or 10 minutes, whichever comes first. The per-token cap
counts authenticated requests that have not finished yet, and only when a
token is configured. `--max-conns-per-token` is that in-flight request
cap. It does not count idle connections. `GET /health` does not take a
token slot. When a token is set, a response that is not an authenticated
write (`GET /health`, a 404, a 401, a 403) sends `Connection: close`, so
an unauthenticated client cannot hold a slot by polling inside the idle
timeout. A connection that sends nothing still holds its slot until the
header timeout (default 5s, `--read-header-timeout`). That is one slot
per silent connection.

On a loopback `--host`, the OTLP/HTTP listener (`sdf` and `sdf-server`)
and the OTLP/gRPC listener (`sdf-server`) do not
apply the per-address cap unless `--max-conns-per-ip` or
`SDF_MAX_CONNS_PER_IP` is set. A value that is only whitespace is unset.
Only the exact bind strings `127.0.0.1`, `localhost`, and `::1` are
exempt. `LOCALHOST`, `localhost.`, a leading space, `127.0.0.2`,
`127.1`, `[::1]`, and `::ffff:127.0.0.1` keep the cap, as do `0.0.0.0`
and `::`. The total cap of 128 still applies to each of those listeners.
One keep-alive connection per agent fills it at 128 agents. Any local
process can hold all 128 slots. `GET /health` and exporters then get
HTTP 503 with `Retry-After: 1`. This is not new. The old per-address cap
of 64 was already one shared bucket for `127.0.0.1`, so a local process
that held 64 connections already blocked every loopback client. A token
still applies the per-token cap to authenticated requests in flight.
Idle connections do not hold a token slot. A non-loopback `--host`,
including `0.0.0.0`, keeps the per-address cap of 64 even when the peer
is `127.0.0.1`. The choice follows the bind host, not the peer. Setting
the flag or the variable on loopback applies that cap too, including an
explicit `64`, and a value above `--max-conns` is still lowered to
`--max-conns`. The UI is its own listener and still applies the
per-address cap.

The per-address key is the full remote IP from the connection, not from
a header. An IPv6 client that changes address inside one /64 is counted
as a new address. The receiver does not read `X-Forwarded-For`. Behind a
reverse proxy every connection is the proxy's address.

What is rejected, and with which status:

- A body larger than `--max-body-bytes`, including after gzip, is HTTP
  **413** with no `Retry-After`. The same payload will not succeed if it
  is retried. gRPC reports `RESOURCE_EXHAUSTED` with no retry hint, which
  OTLP treats as not retryable.
- The listener connection cap is HTTP **503** with `Retry-After: 1`.
  One address over its own cap is HTTP **429** with `Retry-After: 1`.
  Both are retryable. A gRPC connection past the cap is closed with no
  bytes written. The client sees a broken connection and retries.
- A forbidden Host or Origin (403) and a missing or wrong bearer token
  (401) are answered without reserving in-flight bytes and without
  allocating the `Content-Length`. The connection is closed.
- The in-flight byte cap, and the per-token request cap, are HTTP **503**
  (`inflight limit`) or **429** (`too many requests`), each with
  `Retry-After: 1`. On gRPC both are `RESOURCE_EXHAUSTED` with `RetryInfo`
  of one second, which is the retryable form of that code.
- The write queue holds prepared exports for the single writer. When it
  is full the export is not queued: HTTP **429** (`write queue full`) with
  `Retry-After: 1` and `Connection: close`, and gRPC `RESOURCE_EXHAUSTED`
  with `RetryInfo` and the message `write queue full`. The in-flight byte
  reservation for that export is released with the refusal. An export that
  was queued keeps its reservation until the commit finishes.
- Headers that do not finish in time, or a connection that sends nothing,
  are closed with no response. OTLP says a client retries when the server
  disconnects. A body that stalls after the headers is HTTP **503** with
  `Retry-After: 1`. A gRPC message that has not fully arrived within
  `--read-timeout` is `DEADLINE_EXCEEDED`, which is retryable. The call
  keeps its byte reservation until that deadline or until the message
  arrives. The first byte of a later HTTP request starts the header
  timer; until that byte, the idle timeout applies.

gRPC also caps streams on one connection (32), header metadata (1 MiB),
the HTTP/2 handshake (`--read-header-timeout`), and how long a connection
may live (idle from `--idle-timeout`, and 30 minutes even if it stays
busy). A client that pings more often than every 10 seconds is
disconnected. Pings with no active RPC are allowed. An admitted gRPC call
reserves `--max-body-bytes` from a gRPC share of the in-flight budget.
That share is half the budget, and always enough for one maximum body.
When `--max-inflight-bytes` equals `--max-body-bytes`, one body is the
whole budget, so the gRPC share is the whole budget and HTTP is not left
a separate remainder. A larger budget leaves HTTP the other half. The
reservation stays until the message has fully arrived. `--read-timeout`
cancels a call that has not arrived by then with `DEADLINE_EXCEEDED` and
releases the reservation, including a header-only stream. The timer is
stopped once the message is in hand, before the SQLite commit, and the
reservation shrinks to the encoded size. That shrunk reservation and the
per-token slot are released when the handler returns, before gRPC writes
the status, so the next call is not rejected for budget or a token slot
the previous call has already finished with. A client cancel after the
handler has started keeps that reservation and the token slot until the
handler returns, including while the decoded request is being written. A
call that never reaches the handler releases once its stream context has
ended, and the next admission does not wait on that cleanup goroutine. A
message larger than the body cap is `RESOURCE_EXHAUSTED` with no retry hint.
Without a token, any local process can open these streams and hold a full
body reservation on each one until that deadline. On a loopback bind the
per-address cap is not applied unless it was set. The total connection cap
bounds how many connections the listener will hold. It does not separate
one local process from another. The gRPC share of the budget bounds how
many bytes those streams can reserve at once, and that share can stay full.
Set a token. With a token, an unauthenticated client reserves nothing.
On shutdown, gRPC gets about
6 seconds: 2 seconds to finish, then streams still reading are cancelled
and a commit already in progress gets another 2 seconds to write its
status, and whatever is still open is closed.
HTTP reserves the `Content-Length` (or each chunk, and both the compressed
and the inflated bytes while gzip is expanding).

Bytes used after a payload has been decoded into records are outside this
budget. That limit is recorded in `dev-docs/gaps.md`.

None of these responses is a partial success. A stored export is answered
only after the SQLite commit, with HTTP 200 and `partial_success` left
unset (JSON `{}`, or an empty protobuf). The caller goroutine redacts and
marshals the rows, then waits on one writer. That writer groups exports
already sitting on its queue into one `BEGIN IMMEDIATE` transaction. It
does not wait an idle interval for more. Git existence checks for an
auto-linked commit run before that transaction, outside the store lock,
once for the gathered exports, under one 5 second and 32 call budget. The
transaction performs SQL only. A per-export replay after a statement error
reuses those results and does not call git again, so the drain stays one
`busy_timeout` per commit rather than one timeout per git call. Every row
in that transaction shares one `received_at`, the time the writer starts
the commit. A
request that does not fit a cap is not queued and is not acknowledged
early. A commit that cannot take the write lock is HTTP **503** with
`Retry-After: 1`, and gRPC `UNAVAILABLE` with `RetryInfo`. A lock, a full
database, an I/O error, or a database that is read-only, corrupt, out of
memory, or cannot be opened fails that batch once and is returned to every
caller in it. It is not tried again for each export. SQLite's
`busy_timeout` on that attempt is 5 seconds. A statement error that is
one bad row is still retried per export, and those retries fail on the
statement rather than waiting out another lock. On shutdown the listeners
stop, handlers already committing are allowed to finish, and the writer
then drains its queue before `Shutdown` returns, so the database is closed
after those commits. The drain is those commits, one timeout each when
the lock is held, not one timeout per export inside a batch. An in-flight
gRPC handler that passed admission before the writer closes is in that
drain when it is already queued. A handler that submits with no writer
falls back to a direct commit on that goroutine. That direct commit is
one transaction and, when the lock is held, can take one more
`busy_timeout` (5 seconds) on its own. On shutdown, gRPC is given
about 6 seconds. Streams still reading after the first 2 seconds are
cancelled, a commit already in progress gets another 2 seconds to write
its status, and whatever is still open is then closed, so a header-only
stream cannot hold the process until the connection age.

Rows are one span, one metric point, or one log record. A span also stores
`status_code` (`UNSET`, `OK`, or `ERROR`) and `status_message`. Databases
written before those columns existed still open; the columns are added on
open, and a missing code is `UNSET`. Inspect them with SQLite:

```bash
sqlite3 sdf-telemetry.sqlite \
  "select signal, session_id, name from records order by id desc limit 20"
```

### WAL mode and backups

`sdf serve` opens the database in SQLite WAL mode with a 5-second busy
timeout, so `sdf summary` and other readers can run while the receiver
writes. A file still in rollback-journal mode is switched to WAL on that
open. When several processes do that together, the switch retries a locked
`PRAGMA journal_mode=WAL` for 5 seconds. A reserved lock makes that
pragma return `database is locked` at once. A shared lock makes it wait,
and the wait is SQLite's busy timeout so cancelling it does not replace
the SQLite error. If the lock is still held when the 5 seconds end, the
open fails with `database is locked`. An open that finds the file already
in WAL mode leaves it there.
`sdf summary` only reads: it opens the file read-only
(`mode=ro`, same busy timeout) and never creates it, applies the schema,
adds columns, or changes its journal mode. A missing `--db` file in an
existing directory reports an empty store and leaves no file behind; a
missing directory is an error. A rollback-journal database keeps its
journal mode and gets no sidecar files. Reading a WAL database needs its
`-shm` file; when the directory is writable SQLite creates `-shm` (and an
empty `-wal`) beside it, and a reader leaves them there. In a read-only
directory without `-shm`, `sdf summary` falls back to SQLite's
`immutable=1` read when there is no `-wal` file, since every committed
write is then in the main file. `immutable=1` takes no locks and assumes
nothing writes the file, so it is only a fallback after the normal
read-only open fails, never the first choice. If a `-wal` file is there,
it can hold writes the main file lacks, and `sdf summary` reports that
instead of reading stale data: make the directory writable, or open the
file once with `sdf serve` to checkpoint it. In WAL mode
SQLite keeps two
sidecar files next to the database, `sdf-telemetry.sqlite-wal` and
`sdf-telemetry.sqlite-shm`; recent writes may live only in the `-wal` file
until a checkpoint, so do not copy or delete the main file alone. Back up
with SQLite's online backup instead:

```bash
sqlite3 sdf-telemetry.sqlite ".backup sdf-telemetry.backup.sqlite"
```

WAL needs shared memory between processes on one host, so keep the
database on a local disk, not a network filesystem (NFS, SMB).

### Durability of ingested rows

The telemetry writer opened through `store.Open` sets `PRAGMA synchronous=NORMAL`
on its connection after the file is in WAL mode. `sdf serve`, `sdf decision add`,
`sdf decision link`, `sdf decision retract`, and the recall harness write
through that open. The pool is one connection. When it is replaced, the new
connection sets `NORMAL` again if that connection is in WAL mode. The pragma
is per connection. It is not stored in the file, and a reader (`sdf summary`,
any read-only open) keeps SQLite's default `FULL`. An in-memory store and a
file that stays in rollback-journal mode also keep `FULL`: outside WAL,
`NORMAL` can leave a database inconsistent after a power loss. The ledger is
a different file and stays at `synchronous=FULL`; see
[Journal mode](ledger.md#journal-mode-and-what-a-read-may-touch).

Under WAL, `NORMAL` does not fsync the WAL on every commit. SQLite still
syncs the WAL before a checkpoint and the database file after one. From
SQLite's synchronous rules:

- An application crash is safe. A transaction SQLite has committed is
  durable across a crash of sdf, in WAL mode, at any synchronous setting.
- A power loss or an operating-system crash can lose the most recently
  committed transactions. Those transactions can roll back the next time
  the file is opened. The database is not corrupted: WAL mode with
  `synchronous=NORMAL` stays consistent.

## Content storage

Selective storage is the only mode. sdf applies it before anything is
stored, for every agent, whatever the agent's own settings say
(`logPrompts`, `includeSensitiveSpanAttributes`, `OTEL_LOG_*`,
`OTEL_INSTRUMENTATION_GENAI_CAPTURE_CONTENT`, `telemetry.traces`). Those
settings decide what an agent sends. This decides what sdf keeps
(`record.Redact`).

Kept on every record: names, ids, session id, model, tokens, cost,
durations, success, outcome, exit code, tool name, `tool_use_id`, and
decision and permission fields.

Kept text, each value capped and passed through the secret-token check
(a match is stored as `<REDACTED>`):

- User prompt text, capped at 16 KB.
- Assistant response text, capped at 16 KB.
- Tool file path from structured arguments (`file_path`, `path`,
  `filePath`, `target_file`, `notebook_path`), capped at 2 KB, with
  `$HOME` written as `~`.
- Shell command text, once per `tool_use_id` on the result row, capped at
  2 KB.
- For a failed tool call only, the last 4 KB of its output or error text.
- Error class and message on logs and spans, capped at 2 KB.
- Grok reasoning text and Claude Code thinking text stored by the
  session reader, capped at 16 KB. The `reasoning` key is exempt from
  the content drop.

Dropped text:

- Output of read, search, glob, and list tools.
- Edit and write payloads (`old_string`, `new_string`, `content`). Only
  the path and byte sizes stay.
- Output of a successful tool call.
- Command and argument copies on `tool_decision` rows, and the duplicate
  `tool_input`, `tool_parameters`, and `full_command` keys on result rows.

Every dropped value leaves `<key>_bytes` and a `sdf.redacted` list, so
size analysis still works. A `git_commit_id` inside `tool_parameters` is
copied to `sdf.git_commit_id` first, so commit links still work.
`sdf.git.commit` hook events keep `vcs.ref.head.revision`. Span events
and metric exemplars are never stored. Content under a key sdf does not
know is stored; see [known gaps](https://github.com/paulpham157/sdf/blob/main/dev-docs/gaps.md).

`--store-content`, `SDF_STORE_CONTENT`, and the `store_content` key of
`serve.json` are removed. Passing the flag or setting the variable fails
at startup with exit 2 and one line saying selective storage is always on.

`sdf init <agent>` turns that agent's own export gates on by default,
because the receiver can only keep text the agent sends. For Grok this
includes `OTEL_LOG_TOOL_DETAILS=1` so file paths arrive. The gates are
Grok's four `otel_log_*` keys, Codex `log_user_prompt`, Qwen `logPrompts`,
and Claude Code's `OTEL_LOG_USER_PROMPTS`, `OTEL_LOG_TOOL_DETAILS`, and
`OTEL_LOG_TOOL_CONTENT`, each `1`. `--content` is removed. Restart the
agent after `--write`. Pi has no content gate in `sdf init`.

Rows written by an older sdf are not changed when the database is opened;
sdf never scrubs on its own. A new database is stamped (`PRAGMA
user_version = 1`) as written under these rules. A database that already
had rows and no stamp was written by an older sdf, and `sdf serve` prints
one warning line at start while that is so. To apply the selective rules
to it, stop `sdf serve` on that file and run:

```bash
sdf redact --db sdf-telemetry.sqlite --dry-run   # count the rows that would change
sdf redact --db sdf-telemetry.sqlite
```

`sdf redact` writes a backup next to the store first, then applies the
same rules to every stored row, including rows kept with the old raw
mode (their `sdf.content` mark goes too), including a log name that is a
copy of its body. It also deletes every local path-write row in that
same transaction, so the overlapping-write warning is gone after it
finishes. Reasoning rows stay: the `reasoning` key is exempt from the
selective-storage content drop. It reads the rows in batches inside one
transaction (a crash leaves the file as it was), rewrites the rows that
changed with `secure_delete` on, runs `VACUUM` so the old text does not stay
in free pages, stamps the file, and prints rows changed and bytes before
and after. `sdf serve` switches the telemetry database to WAL
mode; `sdf redact` checkpoints and truncates that WAL after `VACUUM` so the
old text does not remain in a sidecar file. A file still in rollback-journal
mode is handled too (the checkpoints are no-ops). It needs free disk of about
twice the file's size while it runs (the journal and `VACUUM`'s copy).
Bytes before is the checkpointed store size, including WAL. Running it
again changes nothing: a second run that finds no row to scrub leaves
the store and the first `.bak` in place.

- `--dry-run` opens the file read-only and writes nothing: no schema,
  migration, stamp, or lock file.
- The file must exist and have sdf's `records` table; any other file is
  refused.
- `sdf serve` holds `PATH.lock` (shared) while it runs, and `sdf redact`
  takes it exclusively, so redact refuses while a serve uses the file and
  a serve will not start while redact runs. An sdf older than this does
  not take the lock, so stop it by hand.
- The stamp only means the rows were written by an sdf with these rules
  (or scrubbed). An older sdf opened on a stamped file writes content into
  it with no warning; run `sdf redact` again after one has.
- Copies of the file elsewhere (backups, Time Machine) are not touched. The
  backup journal never holds the database.

## Local session writes

The [forwarder](#forwarder) (`--forward`) does not read session files.

`sdf serve`, `sdf start`, and `sdf-server` always read local session files
on this machine. They store one row per tool write: the agent, the session
id, the repo, the branch, the path, and the time. The row does not hold
prompt text, response text, tool stdout, a diff, or the command string.
They also store Grok reasoning blocks from `session.sqlite` and Claude
Code `thinking` blocks from those `.jsonl` transcripts, described below.

`--read-sessions`, `--read-sessions=VALUE`, `SDF_READ_SESSIONS`, and the
`read_sessions` key in `~/.sdf/config/serve.json` are still accepted. They
have no effect: reading stays on, including when the value is false. Each
start that sees one of them prints one deprecation line. `sdf start` does
not write `--read-sessions` into the daemon arguments. Usage text does not
list the option.

The reader stores one cursor per session file in the SDF database: the
path, the size, the mtime, the `.jsonl` byte offset or the `session.sqlite`
rowid, the reasoning order, and the WAL stats. A restart loads those
cursors and skips a file whose size and mtime have not changed, without
re-opening SQLite or re-reading the `.jsonl` file.

On startup, a session file that has no saved cursor is bookmarked at its
current end (`offset` equals size for `.jsonl`, `rowid` equals
`MAX(rowid)` for `session.sqlite`). Historical lines and rows already in
that file are not stored. A `session.sqlite` bookmark also records the
count of non-empty historical reasoning blocks as `order`, so a later
live block keeps its place in the session. A Claude Code `.jsonl`
bookmark records the count of non-empty historical `thinking` blocks
the same way, and stops after the last complete line so a line that is
still being written stays unread. A complete line longer than 8 MB is
skipped, and later complete lines are still bookmarked. A Claude Code
transcript or a `session.sqlite` that cannot be read at start, including
one held under `BEGIN EXCLUSIVE`, is not bookmarked as if it were read.
An unreadable Claude Code transcript is held for a later poll, and the
other session files are bookmarked before the first poll. The bookmark is
retried, and after the file can be read the saved cursor is at the
then-current end with no historical rows stored. A file that appears after
serve has started is read from the start. `sdf import-sessions [--db PATH]` backfills
historical Claude Code and Grok sessions on demand. The command is
idempotent: a second run stores no duplicate `path_writes` or
`sdf.session.reasoning` rows. It updates the saved cursors so a later
serve does not re-read what was imported. A transcript that cannot be
read is reported, the other session files are still stored, and the
command exits 1. The unread file gets no cursor, so a later import
reads it again.

While serve is running, a transcript that appears or grows is read on a
short poll, so a restart is not required. A later poll reads only the new
bytes. A file that did not grow is not opened. A file that shrank is read
from the start. A line counts once it ends with a newline, so a line that
is still being written waits until the next poll. A complete line longer
than 8 MB is skipped, and later complete lines are still read. A
transcript that cannot be read is skipped for that poll, the other
session files are still read, and the failed file keeps its cursor so a
later poll retries it. Stopping serve returns without reading the rest of
the current file. A missing transcript directory stores nothing and is not
an error.

Claude Code is `~/.claude/projects/**/*.jsonl`. The project directory is the
working directory with each `/` replaced by `-`, including the leading `/`.
sdf walks that name from `/` and keeps the longest directory that exists,
so a directory named `sdf-core` stays `sdf-core`. When the next piece
matches no directory, the remaining `-` characters are `/`. That directory
is the repo. The session id is the record's `sessionId` when it is a
string, otherwise the file name without `.jsonl`.

Grok Build is `~/.grok/agent-host/projects/**/agent-transcripts/**/*.jsonl`.
The project slug drops the leading `/` and replaces each `/` with `-`. sdf
walks that name the same way, so a hyphen in a directory name stays a
hyphen when that directory exists. That directory is the repo. The session
id is the session directory name. For tool writes, sdf does not read
`prompt_history.jsonl` or `chat_history.jsonl`. A Grok line has no
JSON timestamp. The write time is the nearest preceding user `<timestamp>`
in that file, a wall clock such as `Saturday, Dec 12, 2026, 10:00 PM (UTC+7)`,
parsed to an absolute time. The user text is not stored. The clock is kept
for the next poll, so a line added later in that file still uses it. A
bookmark or a restart recovers that preceding user timestamp from the
lines already passed, so the next write does not store time 0. A
missing or unparsed stamp stores the write with no time. Claude Code keeps the JSON
`timestamp` field on its own record.

A path counts when an assistant `tool_use` input already carries it as a
structured string (`file_path`, `path`, `filePath`, `target_file`, or
`notebook_path`) on a write, edit, create, or delete. Grok Build names that
edit `StrReplace`. A read-only tool that only names a file does not. sdf
does not recover a path from a shell command, a diff, or stdout. The branch
is stored when the record already has `branch`, `gitBranch`, or
`git_branch`. Otherwise the branch is empty. sdf does not run git to find
one.

Before a row is stored, the whole row is dropped when the agent, session
id, repo, branch, or path matches a token or key shape: `sk-` plus a token
body, `ghp_`, `github_pat_`, or an AWS access key id (`AKIA` plus 16
uppercase letters or digits). The value is not stored and is not logged.
A normal path such as `receiver.go` or `/tmp/proj/internal/cli/serve.go` is
kept.

`sdf summary` (text and `--json`) and the UI overview warn once when two
different session ids wrote the same path in the same repo and both
timestamps are at most one hour apart. A write with no timestamp is stored
and does not pair. The warning names the repo, the path, and the session
ids. `sdf redact` deletes the rows. `sdf audit` does not print the warning.
Commit and push are unchanged.

## Grok reasoning and Claude Code thinking

Grok Build has no OTel gate that sends reasoning. The
`agent-transcripts/*.jsonl` files hold only `text` and `tool_use` blocks.
The reader opens `~/.grok/agent-host/sessions/<session id>/session.sqlite`
read-only, beside `meta.json`. It reads `cursorDiskKV` in rowid order.
A key `agentKv:blob:<sha256>` whose value is JSON with a `content` list
can hold blocks of type `reasoning`. About two thirds of values are not
JSON, and some are empty: those are skipped. A block whose text is empty
or only whitespace is skipped.

Each non-empty block becomes one log named `sdf.session.reasoning`, with
`session.id`, the block's order inside the session, and an attribute
`reasoning` that holds the text. The text is capped at 16 KB and passed
through the secret-token check; a match is stored as `<REDACTED>`. The
row's dedup key comes from the block hash, so a re-read stores nothing
twice. The `reasoning` key is exempt from the selective-storage content
drop, because this reader is the only writer of it. Other keys keep the
selective-storage rules.

The text is what the provider returns to the agent. For Grok it reads
like a summary with a bold heading, not a guaranteed raw chain of
thought. Many blocks are empty. The stored block carries extra fields
(`signature`, `providerOptions`) that sdf does not keep.
`session.sqlite` is an internal format and can change between Grok
versions, so the reader skips what it cannot parse and never fails the
receiver. A locked, truncated, or unknown `session.sqlite` is skipped
with one log line.

`sdf ingest-session --path DIR` reads a copied session folder, so a
workflow can feed a sandbox's `session.sqlite` after copying it and
before cleanup. The command is idempotent.

`sdf import-sessions [--db PATH]` reads every historical Claude Code
`.jsonl` transcript and every Grok `session.sqlite` under the home
directory, stores the path writes and reasoning blocks, and updates the
saved session-reader cursors. A second run stores nothing new. A
transcript that cannot be read is reported, the other session files are
still stored, and the command exits 1.

Claude Code has no OTel gate that sends thinking. The reader already
opens `~/.claude/projects/**/*.jsonl` for tool-write paths. Each
assistant record can hold content blocks whose keys are `type`,
`thinking`, and `signature`. `type` is `thinking`. `thinking` is the
text. `signature` is present and is not stored. A block whose
`thinking` value is empty or only whitespace is skipped. A line the
reader cannot parse is skipped, and the receiver keeps running.

Each non-empty `thinking` block becomes one log named
`sdf.session.reasoning`, with `session.id` (the record `sessionId`, or
the file name without `.jsonl`), the block's order among non-empty
thinking blocks in that session, and an attribute `reasoning` that
holds the text. The text is capped at 16 KB on a UTF-8 boundary and
passed through the secret-token check; a match is stored as
`<REDACTED>`. The row's dedup key comes from the session, the file,
the line offset, and the block index, so a re-read stores nothing
twice. The `reasoning` key stays exempt from the selective-storage
content drop. Prompt text, assistant text, tool output, and other
Claude Code message content are not stored as part of this reader.

Live reading follows the cursor rules above: a file already bookmarked
stores only thinking blocks written after the bookmark.
`sdf import-sessions` backfills historical Claude Code thinking blocks
and stays idempotent.

## sdf-server authentication

`sdf-server` always requires a per-user token. It refuses to start unless
the pepper `~/.sdf/config/auth-pepper` exists and its store holds at least
one active token. Create the first token on the server host, as the same
OS user that runs `sdf-server`:

```bash
sdf token create --kind a --user alice
sdf-server
```

### Upgrading an existing sdf-server

1. Stop `sdf-server` and install the new `sdf` and `sdf-server` binaries.
2. Run `sdf token create --kind a --user NAME`, adding `--db PATH` when the
   server uses a non-default store. Existing telemetry and decisions stay
   in the store without an `actor_id`.
3. Create tokens for each user, then start `sdf-server`. Drop
   `--otlp-token`, `--otlp-token-file`, `SDF_OTLP_TOKEN`, and
   `SDF_OTLP_TOKEN_FILE` from its launch setup. `sdf-server` ignores them
   and prints a warning.
4. Configure the client as described below with a kind `u` or `a` token,
   then run `sdf start --forward` and keep agents pointed at that
   [forwarder](#forwarder). If `sdf-server` runs on the same machine, give
   it another `--port`.
5. If the server binds beyond loopback, add `--tls-cert` and `--tls-key`.
6. Sign in to the UI with a token that has `query:read`.

To keep a single-user receiver without per-user tokens, use `sdf serve` or
`sdf start`. Their behavior is unchanged.

### Tokens and scopes

| Kind | Scopes |
| --- | --- |
| `u` | `ingest:write` |
| `q` | `query:read` |
| `r` | `query:read`, `ledger:moderate` |
| `a` | `admin:*` (every scope) |

`sdf token create --kind KIND --user NAME [--db PATH]` prints the token
once on stdout. `sdf token list` shows ids, kinds, users, and dates.
`sdf token revoke --id ID` takes effect on the next request, including for
UI sessions opened with that token. `--db` defaults to `SDF_DB`, else
`~/.sdf/data/sdf-telemetry.sqlite`. `--user` is 1 to 128 bytes without
spaces or control characters.

A token looks like `sdf_<kind>_<id>_<secret><checksum>`: a 16-character
id, a random secret, and a CRC32 checksum. The store keeps only an
HMAC-SHA256 of the secret, keyed by the pepper (mode 0600). Back up the
pepper with the store. If it is lost, the next `sdf token create` makes a
new pepper and revokes every earlier token.

Clients send `Authorization: Bearer <token>` (gRPC metadata key
`authorization`). A missing, malformed, unknown, or revoked token is HTTP
401 or gRPC `Unauthenticated`. A valid token without the needed scope is
HTTP 403 or gRPC `PermissionDenied`. Only `GET /health` is open on the
OTLP/HTTP port. Requests carrying an `Origin` header or gRPC `origin`
metadata are refused. Telemetry rows, decisions, and edges written through
the server record the token's user as `actor_id`.

### TLS

`--tls-cert PATH --tls-key PATH` serves OTLP/HTTP, OTLP/gRPC, and the UI
over TLS 1.2 or later with a PEM certificate and key. `sdf-server` refuses
a non-loopback `--host` or `--ui-addr` without them.

### Decision and summary API

The OTLP/HTTP port also serves this API. POST bodies are
`application/json`.

| Route | Scope | Notes |
| --- | --- | --- |
| `POST /v1/traces`, `/v1/metrics`, `/v1/logs`, `/v1/sessions` | `ingest:write` | gRPC export needs the same scope |
| `GET /v1/summary` | `query:read` | `session`, `all_spans`; JSON, or text with `Accept: text/plain` |
| `GET /v1/brief` | `query:read` | `max_items` (15), `max_bytes` (2048); `-1` is unlimited |
| `GET /v1/decisions` | `query:read` | the decision graph |
| `POST /v1/decisions` | `ledger:moderate` | `id`, `statement`, `status`, and the optional decision fields |
| `POST /v1/decisions/edges` | `ledger:moderate` | `relation`, `from`, `to` |
| `POST /v1/decisions/retractions` | `ledger:moderate` | `id`, `reason`, `retracted_by` |

An empty `decided_by` defaults to the actor when the actor is a valid
login. `decided_by` stays what the client claimed. `GET /v1/decisions` and
`GET /v1/brief` also return `actor_id`, the token holder that wrote the
decision, and the text output of `decision list` and `decision brief`
shows it as `bob (actor alice)`. Decisions stored before auth have no
`actor_id`. A `dedup_key` on a decision or edge makes a repeat a no-op and lets
the request keep its `recorded_at`. The server cannot inspect a client's
checkout, so a commit linked through the API stays unverified.

### Remote client

```bash
sdf init --server https://sdf.example.com:4318
mkdir -p ~/.config/sdf
(umask 077; cat > ~/.config/sdf/credentials)   # paste the token, then Ctrl-D
sdf summary
```

`sdf summary`, `sdf decision add|link|list|brief`, and `sdf sync push` use
the server named by `--server URL` (before or after the command), else
`server_url` in the managed file, else `SDF_SERVER_URL`, else `server_url`
in `~/.sdf/config/client.json`. With none of them, or with an explicit
`--db` and no `--server`, `summary` and `decision` use the local store.

The URL must be `https` unless the host is `127.0.0.1`, `[::1]`, or
`localhost`. Plain `http://localhost` is rewritten to `http://127.0.0.1`.
`ca_file` (`SDF_CA_FILE`) and `spki_pin` (`SDF_SPKI_PIN`) apply as in
[Remote server for hooks](#remote-server-for-hooks). `--server` keeps that
trust only when it names the configured server. Unlike hooks, the remote
client honors proxy variables for `https` and does not refuse addresses at
dial time.

`sdf init --server URL` takes no other arguments. It keeps `ca_file` and
`spki_pin` in `client.json` when the file names the same server or none,
and drops them for another server. A file that cannot be parsed is
replaced.

The credential is the first of:

1. the file named by `SDF_TOKEN_FILE`
2. the OS keychain entry for service `sdf` (`security find-generic-password -s sdf`
   on macOS; `secret-tool lookup service sdf` on Linux with a D-Bus session)
3. `~/.config/sdf/credentials`

A credential file holds one token and must have mode 0600 or stricter.

`sdf hook emit` sends to the configured server with the same credential,
which needs `ingest:write`. Session events go to `/v1/logs`. One credential covers hooks, reads, and
decision writes only with kind `a`. Otherwise give each use its own
`SDF_TOKEN_FILE`. Agent exporters reach `sdf-server` through the
[forwarder](#forwarder), which uses the same credential.

A remote `sdf summary` uses the `--prices`, `--repo`, `--github`, and
`--budget` given to `sdf-server` and rejects those flags on the client.

### Forwarder

Agents reach `sdf-server` through the forwarder. Configure the
[remote client](#remote-client), then start it:

```bash
sdf start --forward --write-config   # or sdf serve --forward in the foreground
sdf init claude-code
```

The forwarder listens on the usual loopback address, `127.0.0.1:4318` by
default, so agents keep the setup `sdf init` prints and need no token.
`sdf stop`, `sdf status`, and `sdf restart` manage it. `sdf status` also
prints `mode=forward`, the server URL, and the number of queued batches.
`--write-config` saves `"forward": true` in `serve.json`; pass
`--forward=false` to start the local receiver again. Without `--forward`,
`sdf serve` and `sdf start` store locally even when a server is configured.

`--forward` refuses to start when no server is configured, the credential
is missing or invalid, `--host` is not `127.0.0.1` or `::1`, or the server
is the forwarder's own address. In forward mode nothing is written to the
local store, local session files are not read, and `--otlp-token` and
`SDF_OTLP_TOKEN` are ignored. Any local process can send to the forwarder,
and `sdf-server` records those batches under the credential's owner.

The forwarder accepts `POST /v1/traces`, `/v1/metrics`, and `/v1/logs` as
OTLP JSON or protobuf, plain or gzip, with the receiver's `Host` and
`Origin` checks and [resource limits](#resource-limits). Other paths,
including `/v1/sessions`, are not forwarded.

Every batch is redacted before it is written or sent:

- The [content storage](#content-storage) rules apply, so the server
  receives only what local storage would keep.
- The value scanner of `sdf hook emit` replaces secrets in every remaining
  string, including per-user `sdf_<kind>_<id>_<secret>` tokens.
- For a server off this machine, home paths become `~`.
- Fields the store does not keep are dropped: bytes values, unknown
  protobuf fields, scope, span event, and span link attributes, and
  exemplars. A session id found only on the scope is kept as `session.id`.
- Each resource gets `sdf.redactor.version`, `sdf.redactor.ruleset_sha256`,
  `sdf.redactor.policy`, and `sdf.redactor.counts` (rule ids and counts).
  Values an agent sent for those keys are replaced.
- A redaction that fails or takes longer than 30 seconds answers 500 and
  queues nothing.

The redacted batch is written to `~/.sdf/spool` (directories `0700`, files
`0600`) before the forwarder answers 200. A failed write answers 503. The
spool shares its 256 MiB cap, 7-day expiry, and drop-oldest rule with hook
payloads. Queued batches survive a restart and go only to the server they
were queued for. Logs and metrics without a timestamp get a stable
`sdf.event_id`, so a replay is stored once.

One sender delivers batches oldest first, with the stored credential as
the only bearer token and no header from the agent. The transport rules of
[Remote server for hooks](#remote-server-for-hooks) apply. Network errors,
timeouts (30 seconds), 408, 429, and 5xx are retried with backoff up to 60
seconds, honoring `Retry-After` within that cap. On 401 or 403 the batch
stays queued and delivery pauses until the credential changes or the
forwarder restarts. Any other 3xx or 4xx drops the batch with one log line.

### Sync

`sdf sync push [--server URL] [--db PATH]` copies decisions, edges, and
retractions from the local store to the server. It needs
`ledger:moderate`. Each decision and edge has a stable `dedup_key`, so
running it again stores nothing new. It prints
`pushed N, already present N, failed N` and exits 1 when any item failed.
The local store is only read, and telemetry is not copied.

### UI sign-in

The UI asks for a token with `query:read`. `POST /login` accepts
`{"token": "..."}`, a form field `token`, or a bearer header, and sets an
`HttpOnly`, `SameSite=Strict` `sdf_session` cookie and an `sdf_csrf`
cookie. Sessions live in memory for 12 hours and end when `sdf-server`
restarts. Writes and `POST /logout` from a session must send the CSRF value
in `X-CSRF-Token`. Writes need `ledger:moderate`. Scripts can send a bearer
token to `/api` directly.

## Optional token authentication

This section applies to `sdf serve` and `sdf start`. `sdf-server` ignores
these settings and uses per-user tokens.

`--otlp-token TOKEN`, `--otlp-token-file PATH`, `SDF_OTLP_TOKEN`, or
`SDF_OTLP_TOKEN_FILE` turns on a shared bearer token. The two flags are
mutually exclusive, as are the two environment variables. A flag beats the
environment. The token is read once at startup.

`--otlp-token` or `SDF_OTLP_TOKEN` with a blank value is the same as unset:
the receiver stays open, which is the default. A token file is trimmed of
leading and trailing whitespace. An empty or unreadable file is a startup
error; it does not disable authentication. On Unix, a group- or
world-readable token file prints a warning.

When a token is set, these requests must send `Authorization: Bearer <token>`:

- `POST /v1/traces`, `POST /v1/metrics`, `POST /v1/logs`, and `POST /v1/sessions`

A missing or wrong token is HTTP 401. The comparison
is constant-time. The token is not written to the request log. On a
loopback bind the per-address cap is not applied unless it was set. The
total connection cap bounds how many connections the listener will hold.
It does not separate one local process from another. On `sdf-server`, an
unauthenticated gRPC stream is rejected before it reserves bytes.
`GET /health`
does not require the token, so `sdf init --check` still works. A valid token
does not bypass the media-type, `Origin`, or loopback `Host` checks above.
Those still return 415 or 403 and write nothing.

`sdf init --check` also posts an empty body with no `Content-Type` to
`/v1/logs`, sending the token the hooks would send (`SDF_OTLP_TOKEN`, else
the file named by `SDF_OTLP_TOKEN_FILE`; nothing when both are set, and,
as with the hooks, nothing to a host that is not loopback). The
token is checked before the media type, so a write that would pass gets 415
and nothing is stored. A 401 is reported as `token required` (no token set
here) or `token refused` (a different token), and `--check` exits 1. Any
other answer, including a redirect (which is not followed, so the token is
never sent on), is reported as `unexpected answer` and also exits 1.

Point an OpenTelemetry exporter at the receiver with:

```bash
export OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer%20$SDF_OTLP_TOKEN"
```

The space after `Bearer` is written as `%20`, as the OpenTelemetry
specification requires for `OTEL_EXPORTER_OTLP_HEADERS`. The same header
works for HTTP and gRPC exporters that honor that variable. Agent-specific
settings are in [docs/agents.md](agents.md#optional-receiver-token).

### Hooks and the token

The session hooks (`sdf init claude-code`, `codex`, `grok`, and `pi` with
`--write`) and the git hooks (`sdf init --git-hooks`) post by running
`sdf hook emit`. Qwen's session file has no session post. The command reads
the token when it runs, from the same variables `sdf serve` reads:
`SDF_OTLP_TOKEN`, else the file named by `SDF_OTLP_TOKEN_FILE`, with
whitespace trimmed from the ends (a space inside the token is kept; CRLF
line ends are fine). The command uses the first non-blank line, so a token
file with a second non-blank line differs from `sdf serve`, which trims the
whole file; a file with only blanks counts as no token. With both variables set
the command sends no token and prints
`sdf: SDF_OTLP_TOKEN and SDF_OTLP_TOKEN_FILE are both set (sdf serve refuses that too); not sending a token`
to stderr, then exits 0. `sdf serve` still refuses to start in that case.
A blank `SDF_OTLP_TOKEN` counts as unset, as it does for `sdf serve`. With a token the command adds `Authorization: Bearer <token>`;
without one it posts as before, so an open receiver needs nothing. The
token is never written into a hook file, a settings file, or a repository's
`.git/hooks`, and it is not an argument of `sdf hook emit`. The hook file
does not read the variables. The command does.

Before the command posts a payload, it runs a value scanner. When the
scanner matches nothing, a git payload for a loopback receiver is posted
unchanged, with no envelope. When a rule matches, the command also runs the record redactor
and posts one JSON object. It keeps the original keys, replaces the
matched secret with `[redacted]`, and adds `sdf.redactor` (`version`,
`ruleset_sha256`, `policy`, `counts`). The scanner removes provider keys,
`sdf_` tokens (per-user `sdf_<kind>_<id>_<secret>` tokens among them), JWTs, PEM blocks, a token after `Authorization:` or
`Bearer`, and URL userinfo or secret query parameters. A key or token
must start on a word boundary, be long enough, and contain a digit, so a
branch such as `feature/task-queue-bugfix` or the words "bearer
authentication" stay as written. The scanner does not rewrite paths, and
it never changes the receiver's link attributes (`sdf.git.repo`, `cwd`,
`sdf.session.cwd`), so commits stay linked to their checkout. The scanner reads
values, not key names: a value under `password` or `DB_PASSWORD` that has
no token shape, a `Basic` credential without a digit, and an email address
are posted as they are.

With no [configured server](#remote-server-for-hooks), the command posts
only over plain HTTP and only to the literal hosts
`127.0.0.1` and `[::1]`. Any other URL (`localhost`, `127.0.0.2`, a name,
and any `https` URL, loopback included) sends nothing, event or token, and
the command exits 0. A redirect is not followed. `--url` alone cannot send
hook data or the token to another machine. `sdf init AGENT --host` makes
that work for you: `localhost` and any `127.0.0.0/8` address are written into
the session hooks as `127.0.0.1`, as the git hooks already do. Any other
host is still written into the session hook, but the hook sends nothing
there unless a server is configured, and `sdf init` says so. The git hooks post only to `127.0.0.1`
or `[::1]` in any case. `sdf serve` refuses a non-loopback `Host`, so such
a hook could not be accepted anyway.

Only a 2xx response counts as sent. A down receiver, a refused connection,
a request cut off before it was fully written, or a 408, 429, or 5xx keeps those
already-redacted bytes in `~/.sdf/spool` and exits 0. Every other status (any
3xx, since a redirect is not followed, and every other 4xx) is dropped
and does not create the spool directory. The spool has one queue
directory per hook kind and URL, so a file is only sent by a later emit
with the same kind and URL. Session and git payloads both go to `/v1/logs`
but keep separate queues, each for its own port, with that emit's token.
A loopback request that was fully written but got no answer within the budget may
already be stored, so it counts as sent and is not kept: a payload is
never delivered twice, and a receiver that dropped it loses that one
payload. A queue whose URL changes (a new port or query string) is not
sent again and expires after 7 days.
Directories are mode `0700` and each file is mode `0600`. Each file is written
to a temp file, synced, and renamed into place. Only regular `payload-*`
files are read. A symlink or any other name is skipped and left alone,
a symlinked `~/.sdf/spool` is refused, and a file over 1 MiB is removed
unread. File names start with the write time in nanoseconds, so files
are sent and evicted in write order. The spool holds about 256 MiB, and
over that the oldest file is dropped. A file whose mtime is older than 7
days is removed whenever `sdf hook emit` lists the spool, which every emit
does. When `HOME` is not an absolute path, nothing is kept.

Each run has one 1 second budget. A later `sdf hook emit` first sends up
to 16 files from its own queue, oldest first, in at most half the budget,
then posts the new payload in the rest. A spooled file's post starts only
when at least 0.25 seconds of that half are left. The remaining files
wait for the next emit, so with more than 16 queued the new payload can
arrive before older ones. Each file is claimed by renaming it before it is posted, so
emits that run at the same time never post the same file twice. A 2xx
deletes the file. A dropped status, or a file that cannot be read, deletes
it and the drain goes on, so one bad file does not block the queue. A
kept status puts the file back and stops the drain. When a claim or a
delete fails, the drain stops, so no file is posted again. A claim left by
an emit that died goes back into the queue after a minute and is sent by
that same emit. Each payload
is tried once per run. A successful post of a new payload leaves no new
file. With no configured server, an `https` or non-loopback `--url` sends nothing and
does not spool. A redactor failure sends nothing, creates nothing under
the home directory, and exits 0. `sdf rollback` does not restore
`~/.sdf/spool`.

Checked live on 2026-11-23 with a signed-in `grok` 1.0.92 and a receiver
started with `--otlp-token-file`: with `SDF_OTLP_TOKEN_FILE` exported where
`grok` started, the Grok session hook's open and close, the git hook's
commit event, and Grok's logs, metrics, and internal spans (the last two with
the token in `OTEL_EXPORTER_OTLP_HEADERS` and `GROK_INTERNAL_OTLP_HEADERS`)
were all accepted, and the commit linked as `hook`. The same hooks without
the variable got 401 and stored nothing. The Claude Code hook was run by
hand the same way; under Grok (`GROK_HOOK_EVENT` set) it sent nothing.

A hook only sees the environment of the agent, or of `git`, that runs it.
One way to share the token with `sdf serve`:

```bash
umask 077; mkdir -p ~/.sdf/config
head -c 32 /dev/urandom | base64 > ~/.sdf/config/otlp-token
# in the shell profile, so sdf serve, the agents, and git all see it
export SDF_OTLP_TOKEN_FILE=~/.sdf/config/otlp-token
sdf serve
```

`sdf init --write` still does not add the exporter header to an agent's
telemetry settings; set `OTEL_EXPORTER_OTLP_HEADERS` (or the agent's own
setting) as described in [docs/agents.md](agents.md#optional-receiver-token).
`--write` also does not set `SDF_OTLP_TOKEN` or `SDF_OTLP_TOKEN_FILE`, and
it does not write either value into a file.

Each reader finds that file in different ways. Foreground `sdf serve` opens
it only when `SDF_OTLP_TOKEN_FILE` or `--otlp-token-file` names it, because
it never reads `~/.sdf/config/serve.json`. `sdf start` (and `sdf restart`)
also uses `otlp_token_file` in `serve.json`. The session hooks and the git
hooks read only the environment, `SDF_OTLP_TOKEN` or `SDF_OTLP_TOKEN_FILE`,
never the flag or `serve.json`. Grok Build's printed exporter lines do not
open the file either. `sdf init grok` prints

```bash
export OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer $SDF_OTLP_TOKEN"
export GROK_INTERNAL_OTLP_HEADERS="Authorization=Bearer ${SDF_OTLP_TOKEN:- }"
```

and does not write those lines, with or without `--write`. Both are shell
text. They expand `SDF_OTLP_TOKEN` and do not open `SDF_OTLP_TOKEN_FILE`.
With only the file set, the hook reads the file and can authenticate. The
log and metric line is then `Authorization=Bearer ` with an empty token,
and the span line's `${SDF_OTLP_TOKEN:- }` supplies one space. The receiver
trims the header, so both are no bearer. A receiver that requires a token
answers 401 and stores nothing.

The profile export above stays for `sdf serve`, git, and the other agents.
In the shell that launches `grok`, unset `SDF_OTLP_TOKEN_FILE` and export
`SDF_OTLP_TOKEN` from the same file. With both set, the hook sends no
token. Start the daemon from that file with the flag. `--otlp-token-file`
is accepted even when that shell already has `SDF_OTLP_TOKEN`. Without the
flag, a shell that has both variables makes `sdf serve` refuse to start.
`sdf restart` stops a running daemon first and then makes the same
refusal, so the collector is left down. Reuse the file from the block
above.

```bash
sdf restart --otlp-token-file ~/.sdf/config/otlp-token --write-config
```

`--write-config` stores the path in `~/.sdf/config/serve.json` and does not
store the token. The next `sdf start` keeps the path. In the shell that
launches `grok`:

```bash
unset SDF_OTLP_TOKEN_FILE
export SDF_OTLP_TOKEN="$(awk 'NF{sub(/^[[:space:]]+/,"");sub(/[[:space:]]+$/,"");print;exit}' ~/.sdf/config/otlp-token)"
export GROK_INTERNAL_OTLP_TRACES_ENDPOINT='http://127.0.0.1:4318/v1/traces'
export GROK_INTERNAL_OTLP_HEADERS="Authorization=Bearer ${SDF_OTLP_TOKEN:- }"
export OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer $SDF_OTLP_TOKEN"
```

A Grok process started outside that shell, including one a GUI launches,
does not see these variables.

A token only detects callers that do not have it. `--otlp-token-file`
keeps the token out of the process listing, but a world-readable file, a
settings file, or an agent log can still expose it. Keep the bind address
on localhost unless you trust the network.

### Session events as OTLP logs

`sdf hook emit session` reads the hook's JSON (`tool`, `session_id`,
`edge`, `reason`, and optional `cwd`) and posts it to `/v1/logs` as one
OTLP/JSON log named `sdf.session`. A `--url` ending in `/v1/sessions`, as
installed hooks pass, is mapped to `/v1/logs` on the same receiver. The
log carries `service.name` (the tool), `session.id`, `sdf.session.edge`,
`sdf.session.reason`, `sdf.session.cwd`, `event_time_unix_nano` (the emit
time), and `sdf.event_id`. The id is a hash of the event and its time. It
is fixed when the event is emitted, so a spooled log keeps it and the
receiver stores a replay once. An event that `POST /v1/sessions` would
reject is not sent. The receiver stores the log as `sdf.session.open` or
`sdf.session.close`, the same as `POST /v1/sessions`, which still accepts
the flat JSON.

### Remote server for hooks

`sdf hook emit` can send to a server on another machine. A configured
server replaces `--url`, including a loopback one, and every payload goes
to its `/v1/logs` path (appended unless the URL already ends with it).
The client is in `internal/egress`.

| Setting | File key | Environment |
| --- | --- | --- |
| Server URL | `server_url` | `SDF_SERVER_URL` |
| Custom CA (absolute path to a PEM file) | `ca_file` | `SDF_CA_FILE` |
| SPKI pin (base64 SHA-256 of the leaf certificate's public key) | `spki_pin` | `SDF_SPKI_PIN` |

Each setting is read from these sources, highest priority first:

1. The machine-wide managed file `/etc/sdf/client.json`
   (`C:\ProgramData\sdf\client.json` on Windows, where `sdf start` runs
   the local receiver). There, the folder and the file must be owned by
   SYSTEM, Administrators, or TrustedInstaller and must not be links. Any
   other owner is an error, because ordinary users can create folders in
   `C:\ProgramData`.
2. The environment.
3. `~/.sdf/config/client.json`.

When a higher source sets a different server URL, `ca_file` and
`spki_pin` from lower sources are dropped. Put the trust for that server
in the same source or a higher one. Repeating the same URL keeps it.

```json
{"server_url": "https://sdf.example.com", "ca_file": "/etc/sdf/ca.pem"}
```

A server URL in a repository file is ignored. `sdf check` warns when a
project `.pi/settings.json` tries to set one. A config file that cannot be
read or parsed, or a refused URL, sends nothing, prints one line to
stderr, and exits 0.

- A server off this machine needs `https` and TLS 1.2 or newer. The
  certificate is always verified. A custom CA replaces the system roots,
  and a pin must match as well. CI fails when non-test Go code uses
  `InsecureSkipVerify`. Plain `http` is accepted only for `127.0.0.1`,
  `[::1]`, and `localhost`, which is mapped to `127.0.0.1` without a DNS
  lookup.
- Redirects are not followed and proxy variables are ignored. A host that
  resolves to a loopback, link-local (including `169.254.169.254`),
  unspecified, or multicast address is refused when the connection is
  dialed.
- The stored credential of the [remote client](#remote-client)
  (`SDF_TOKEN_FILE`, the OS keychain, or `~/.config/sdf/credentials`) is
  sent as the bearer token. An invalid one, such as a missing
  `SDF_TOKEN_FILE` target, a readable-by-others file, or an empty file,
  sends nothing, prints one line to stderr, and exits 0. Only when no
  credential is stored do `SDF_OTLP_TOKEN` and `SDF_OTLP_TOKEN_FILE`
  apply. Without a configured server the stored credential is never sent.
- The same redactor applies. A redactor error sends and spools nothing.
- Before a payload is sent or spooled for a remote server, the home
  directory in every string, `sdf.git.repo` and `cwd` included, is
  rewritten to `~`. A payload that is not JSON is not sent. Loopback sends
  keep full paths.
- The 1 second budget and the spool apply. A stalled server, a failed
  connection or handshake, 408, 429, and 5xx spool the payload. Any other
  non-2xx status, such as 400, 401, 403, or 415, prints one line to stderr
  and drops the payload.

## The UI

`sdf-server` prints `UI listening on http://127.0.0.1:4320/` (the default).
Open that URL on the same machine. `sdf serve` does not print that line.

The UI checks `Host` before every route, including the HTML, the
stylesheets (`/tokens.css` and `/app.css`), the script, and the favicons.
`localhost`, `127.0.0.1`, and `[::1]` are allowed. A non-loopback
`--ui-addr` also allows that configured host. The port may be omitted; if
it is present it has to be the bound port. Anything else is HTTP 403 and
the handler does not run, so a rebound name cannot read `/api/summary` or
trigger the `--github` lookups. The listener limits header reads to 5s,
request reads to 30s, writes (including a GitHub lookup) to 3 minutes, and
idle connections to 90s.

The page has three views. Overview is the total across sessions and the
merged session cost, including that figure per agent, plus charts of
decision-link recall over time, unlinked commits and unlinked decisions
(the same gaps `sdf decision audit` reports), and sessions and computed
cost by UTC day. The charts are inline SVG with a data table under each
plot, and they are omitted when the store has no commits, decisions, or
dated sessions. Sessions lists one page of stored sessions, 20 by
default, newest first, with the agent, start time, duration, models,
input and output tokens, computed cost, the cost the agent reported, the
linked commit or pull request, and whether the link was exact, hook, trailer,
heuristic, or none. Filter the list by agent, or click a column to sort it. A session
opens onto the totals, the token buckets, a per-model note, tool-call counts,
the two costs side by side, and the outcome. A field the summary could not
establish says `unknown` and gives the reason (no published price, no working
directory or commit, merge status not requested).

Those numbers are the `sdf summary` report. The decision records and the budget are drawn on every view, the overview, the session list, and the session detail, and both are drawn even when the store has no sessions. The page does not price tokens
again. `GET /api/summary` on the UI port is the same document as
`sdf summary --json` for that database, including `--prices` and `--repo`.
The process keeps that summary for the current records snapshot and price
catalog. A repeat request does not read the records table again. The
snapshot is a generation counter, bumped once per insert and once per
content scrub that rewrites a row, together with the greatest record id.
The next request after an insert or a scrub reads the table and computes
the summary again. The bytes match that full computation. Git outcomes
and GitHub merge status are attached on every request, so a new commit
or a changed pull request shows up without a new telemetry row. One
report is kept, and it is replaced when the snapshot or the catalog
changes.
`GET /api/snapshot` is that report newest-first, plus the per-agent totals
and `activity_by_day` (session counts and computed cost by the UTC day
the session started). `sessions` is one page. `limit` defaults to 20 and
is at most 200. `offset` defaults to 0. Optional `agent`, `sort`, and
`dir` (`asc` or `desc`) filter and sort across the full store before
paging. The response names `total` for the matching sessions and does not
include the other pages. Totals, agents, and `activity_by_day` stay on
the whole report. `GET /api/session?id=<id>` returns one stored session
by id so direct detail links, reloads, and decision-graph links open
sessions outside the current page without loading other pages into the
list. The Sessions view asks for that page and offers the next and
previous page when more sessions are stored. `GET /api/recall/review`
uses the same `limit`, `offset`, `agent`, `sort`, and `dir`. It reads
the review file `SDF_RECALL_REVIEW` names (schema
`sdf.decision.recall.review/v1`) and returns only the review entries for
the session ids on that snapshot page, with each decision statement, each
commit link, and the choices `accept`, `override`, and `reject`. A
session outside the page is left out, including its turn text. `POST
/api/recall/review` requires `Content-Type: application/json` and
same-origin headers (`Origin` and `Sec-Fetch-Site`), serializes writes to
that file, and leaves every unset label `pending`. It does not insert a
decision or an edge, and it does not call GitHub. When `SDF_RECALL_REVIEW` is unset both
review routes are 404 and the rest of the page still loads. The
`activity_by_day` series holds at most 366 rows: the latest dated
day and the 365 days before it. A session that started earlier than that
window is left out of the series. A session with no start time, or a start
before 2020-01-01T00:00:00Z, is `undated_sessions`, not a day. A start at
that instant is dated. `GET /api/decisions` reads the decision records. It is empty when none have
been recorded, and recording one does not change the summary.
`GET /api/overview-charts` is the decision-link recall and unlinked-gap
series for the overview charts, reusing `sdf decision audit` on a
read-only connection so a long read does not hold the writer's mutex
(issue #272). Recall is the share of SDF-recorded commits that have an
`implements` edge to a stored decision. `SDF-Decision` trailers are not
in the store, so they are not counted (issue #281). Days are UTC
calendar dates; a quiet day between the first and last event is included
with zeros, and a day with no commits omits daily recall rather than
calling it zero. The summary, snapshot, decisions, and overview-charts
routes do not write. `POST /api/recall/review` updates only the review
file named above. No route writes or deletes the store. A response that cannot
be encoded is `500` with a JSON error, not an empty `200` (issue #267).

A known `0` is a published price of zero, such as a `:free` model whose
token buckets are all priced. It is not a stand-in for a missing price,
with one exception (issue #243). On an OpenRouter row whose id ends in
`:free` and whose prompt and completion are both `0`, cache-read tokens are
priced at `0` when the row has no `input_cache_read` price. The cost `note`
says so. See [summary.md](summary.md). If
any session in a total has an unknown computed cost, the total is unknown
too. The summary does not split one session's tokens across several models,
so the page does not either: several models stay unknown, with the session
total still shown as a session total.

`--github` asks whether a linked commit's pull request merged, on each
refresh, the same way `sdf summary --github` does. Without it, accepted
stays unknown because merge status was not requested. Merged session cost
uses that answer. It is unknown when a session has no known outcome. When
every outcome is known and nothing merged, the status is `none`, not zero.
A merged session with no price makes the status `partial` and keeps the sum
of the costs that are known. The number is not yet checked against a verdict.

The UI is on by default in `sdf-server`, so that binary and a browser are
all it takes. `--no-ui` leaves the OTLP ports only. It is a second listener,
embedded in the `sdf-server` binary (HTML, CSS, and script). The page does
not load fonts, scripts, or anything else from the network. `sdf` does not
embed that page.

`sdf-server --host 0.0.0.0 --tls-cert CERT --tls-key KEY` exposes the OTLP
receivers on every interface. Those payloads can include prompts and
filesystem paths when the agent is opted in. On that bind the HTTP receiver
still rejects an `Origin` and a non-OTLP media type. It does not filter
`Host`, because a remote exporter's `Host` is the address it was given. The
UI still binds to `127.0.0.1` in that case. `--ui-addr` beyond loopback
also requires TLS. Requests are limited to the bound host, `localhost`,
`127.0.0.1`, or `[::1]`, so with `0.0.0.0` a browser that opens the
machine's LAN address is refused until `--ui-addr` names that address.
Every UI data request also needs a token or a signed-in session.

An empty database shows an empty state that points at `sdf init`.

## Backups and rollback

sdf copies a user file before it changes that file. The copies are in the
backup journal, the directory `~/.sdf/backups` (mode `0700`, files `0600`).
Each command run that changes a file records one backup set there. A set
holds the files the command created, overwrote, or removed, and a copy of
each file as it was before. The command names its set on its last line:

```text
backup set 20261211-211601-01; undo with: sdf rollback 20261211-211601-01
```

When sdf cannot make the copy, for example because `~/.sdf/backups` is not
writable, the command exits non-zero and does not change that file. No flag
skips the backup. A command that changes no file records no set.

sdf writes the new file beside the old one and renames it into place, so a
write is whole or absent. sdf refuses a file that is read-only, and it needs
to create a file in that file's directory. A symlink stays a link, and the
file it points at is the one copied and written.

These commands record a backup set:

- `sdf init <agent> --write`: the agent's settings files, the session hook,
  and the `sdf-decisions` skill copy.
- `sdf init --git-hooks`, `--uninstall-git-hooks`, `--git-template`, and
  `--uninstall-git-template`: the hook files and the template files. With
  `--set-template-dir` or `--unset-template-dir`, also the global git config
  file that `git config --global` changes.
- `sdf install`: the global git config file, when install rewrites
  `init.templateDir`.
- `sdf start --write-config` and `sdf restart --write-config`:
  `~/.sdf/config/serve.json`. `sdf restart` writes that file before it
  stops the daemon, after it has refused a pid file it cannot read and a
  live process that is not sdf. A backup that cannot be made leaves the
  daemon running.
- `sdf prices refresh`: the price cache, or the `--out` file.
- `sdf rollback <id>`, `sdf rollback --last`, and
  `sdf init <agent> --rollback`: the files the rollback puts back.

The journal does not cover the telemetry database and its lock, `ledger.db`,
the logs, the PID file and its lock, the stop-hook marker, temp files, `~/.sdf/bin/sdf`,
the files `sdf install` moves from `~/.config/sdf`, and the recall cache and
exports.

```bash
sdf rollback                                # list the sets, newest first
sdf rollback --json
sdf rollback --last                         # roll back the newest set
sdf rollback 20261211-211601-01             # roll back one set
sdf rollback 20261211-211601-01 --force
sdf rollback --prune 20261211-211601-01
sdf rollback --prune --before 30d
```

`sdf rollback` with no flags prints each set's id, time, state, the size of
its copies, and its command, then one line per file with what the command
did to it. It never prints file contents. The state is `complete`, `open`,
or `rolled-back`. A set is `open` while its command has not finished.
While that command is still running, `sdf rollback --last`,
`sdf rollback <id>`, and `sdf rollback --prune` refuse the set and name
the command. When the command has stopped, the open set can still be
rolled back or pruned. `--json` prints the same list:

```json
{"sets": [{
  "id": "20261211-211601-01",
  "time": "2026-12-11T21:16:01Z",
  "command": "init grok --write",
  "state": "complete",
  "rollback_of": null,
  "bytes": 15,
  "files": [{
    "path": "/Users/you/.grok/config.toml",
    "action": "overwrote",
    "backup": "/Users/you/.sdf/backups/20261211-211601-01/files/0001-config.toml",
    "before_sha256": "2da3…",
    "after_sha256": "7ff2…"
  }]
}]}
```

`action` is `created`, `overwrote`, or `removed`. `backup` is empty for a
file the command created. `rollback_of` is the id of the set a rollback
undid, and `null` otherwise. The stored command line replaces the value of
`--otlp-token` with `[redacted]`. A URL argument keeps its scheme and
its host, and the rest of what was typed becomes `[redacted]`, as in
`http://127.0.0.1:18998/[redacted]`. A URL that is only a scheme and a
host is stored as typed. A value that contains `://` and is not a URL
with a host becomes `[redacted]`.

`sdf rollback <id>` puts back every file of the set, or none. A file the
command created is removed. A file it overwrote or removed gets its old
bytes and mode back. A directory the command created is removed when it is
empty, and undoing the rollback makes it again with the mode it had. A file
that is already as it was before is skipped. `--last` rolls
back the newest set that is not rolled back and is not itself a rollback.

sdf compares each file with the SHA-256 it recorded after the write. When a
file changed after sdf wrote it, the command names the file and its backup
copy, changes nothing, and exits 1. Copy the backup by hand, or pass
`--force`. With `--force`, the current bytes of each file go into the
rollback's own backup set before the file is put back, so the edit is not
lost. `--force` does not write through a symlink that took the place of a
file after sdf wrote it. The command names the link and changes nothing.
Move the link away, or copy the backup by hand.

A rollback is a backup set too. Its id is on the last line of the output,
and `sdf rollback <that id>` undoes the rollback. Rolling back a set that
is already rolled back exits 1 and names the rollback that did it.

Rolling back `~/.sdf/config/serve.json` does not restart the daemon. A
running daemon keeps its settings until you run `sdf restart`.

sdf never deletes a backup set on its own. `sdf rollback --prune <id>...`
deletes the named sets. `sdf rollback --prune --before TIME` deletes every
set older than `TIME`, which is an RFC3339 time, a duration such as `12h`,
or a number of days such as `30d`. Prune changes only `~/.sdf/backups`. A
pruned set cannot be rolled back. When you prune the rollback of a set, that
set can be rolled back again; files that are already as they were before
are skipped.

Exit codes are 0 for done, 1 for refused or failed, and 2 for a usage
error.

Limits:

- Two sdf commands that run at the same time each get their own set, but
  nothing stops both from changing one file. Roll back the newer set first.
- `--last`, a set id, and `--prune` refuse an `open` set while the command
  that owns it is still running, and they name that command. The set of a
  command that has stopped is rolled back or pruned as before.
- When two commands write into a directory that the first one created, and
  you roll back the first one before the second, the empty directory stays.
- A set stores absolute paths. It does not follow a file you move.
- The rename gives the file a new inode. Another hard link to the old file
  keeps the old bytes, and a rollback does not join the two again.
- A command that is killed during a write can leave a
  `.<name>.sdf-tmp-<random>` file beside the target. Delete it.
- A command that is killed while `git config --global` runs leaves a set
  that does not know whether git changed the file. Its rollback refuses
  that file until you pass `--force`.
- A path whose bytes are not valid UTF-8 is rolled back with its real
  bytes. `sdf rollback --json` prints it with replacement characters.
- sdf trusts `~/.sdf/backups`. Whoever can write there can choose what a
  rollback puts into your files.

An sdf older than this one wrote a `.sdf-bak` copy beside each file, and
`~/.sdf/init-created.json`. sdf no longer writes either. It leaves the ones
it finds, and `sdf init <agent> --rollback` still reads them (see below).

## One-step setup

`sdf init` prints the exporter settings for one agent. It does not change a
file unless you pass `--write`. Every file `--write` changes is backed up
first, in the one backup set of that command
([Backups and rollback](#backups-and-rollback)). One `sdf init --write` can
write more than one file (Grok writes `config.toml` then
`hooks/sdf-session.json`; Codex writes `config.toml` then `hooks.json`; Pi
writes `settings.json` then `extensions/sdf-session.js`). The files are
checked first, and that check is not a transaction: a later file can still
fail. When it does, sdf puts back the files this run already changed: a file
it created is removed, and a file it overwrote gets the bytes from the
backup set.

`sdf init <agent> --rollback` undoes that agent's newest `--write` that is
not rolled back, including one that changed only the `sdf-decisions` skill
copy. For Pi, that is the newest `--write` in the current project, or with
`--global` the newest global one. It rolls back the whole backup set of
that command, the `sdf-decisions` skill copy and git hooks the same command
installed included. A skill copy that another backup set still uses is left
in place; rolling back the last such set removes it, and refuses like any
other changed file when that copy changed since sdf wrote it. A file that changed since the write refuses the
command, changes nothing, and prints the `sdf rollback <id> --force` line
to use. The rollback is itself a backup set.

When the journal holds no such set, `--rollback` falls back to
what an older sdf left. It restores a file from the one plain `.sdf-bak` of
that write. It deletes a file init created only while that file is still
the bytes init wrote and `~/.sdf/init-created.json` records that init
created it. A matching file with no `.sdf-bak` and no record is refused. A
timestamped or numbered `.sdf-bak` beside that file means the pre-write
copy cannot be identified. The command names every file it cannot restore
or delete, then exits with an error and changes nothing. A symlink is
followed: the link stays, and the file it points at is removed or restored.
A restored file keeps the mode it had before the write. User hooks in a
merged `hooks.json` come back with the whole pre-write file; they are not
removed from the current file. This fallback is recorded in a backup set
as well, and it does not touch git hooks.

`--rollback` does not combine with `--write` or `--check`. It does not
delete the telemetry database or stop the daemon.

The new bytes are written to a temp file and renamed into place,
keeping the file mode. A read-only file is refused and left alone. No
backup set is recorded when the write is refused, when the bytes would not
change, or when `--write` is absent. A symlink is written through; a link to a file
that does not exist yet creates it, but sdf creates missing directories for
it only inside the agent's config directory or `$HOME` (a link to
`/elsewhere/missing/config.toml` is refused). A link whose text goes through
a directory that does not exist and then `..` is refused: the kernel does
not follow it, and sdf names the link and the missing directory and does
not write. A file, or a link that does not lead to a directory, in place of
that directory is refused the same way and named as such. A symlink loop is refused
with a message saying so. Without `--write`, the JSON agents print only the
keys sdf would set, not the rest of the file. A file that is not valid JSON is
left untouched. An existing Codex `[otel]` table keeps its other keys.
`sdf init codex` sets `log_user_prompt = true` in that table.

```bash
sdf init claude-code
sdf init claude-code --write
sdf init codex --write
sdf init qwen --write
sdf init pi --write
sdf init pi --write --global
sdf init pi --install
sdf init grok
sdf init grok --write
sdf init grok --rollback
sdf init --git-template --set-template-dir
sdf init --check
```

`--check` GETs `http://127.0.0.1:4318/health` and opens a TCP connection to
`127.0.0.1:4317`. The TCP connect does not speak gRPC. Either listener
counts as reachable. With an agent name it also prints whether that agent's
config or environment already points at this receiver. `--check` together
with `--write` prints that again after the write, from the files just
written. The receiver probe still runs once, before the write. `--host`
and `--port` match `sdf serve`. `--grpc-port` is the port `sdf init` writes
into an agent config and the port `sdf-server` listens on. `sdf serve`
does not accept `--grpc-port`.
`--host` must be a host name (a fully qualified name may end in one dot,
`example.com.`; `localhost.` is written as `localhost`), a dotted-decimal
IPv4 address (short, hex, and octal forms such as `127.1`, `0x7f.0.0.1`, or
`0177.0.0.1` are refused), or an IPv6 address (bare or in brackets). The
unspecified address is refused in every spelling (`0.0.0.0`, `::`,
`::ffff:0.0.0.0`, `::ffff:0:0`, `::0.0.0.0`): `sdf serve` can bind it, but an
agent cannot send to it, so the error suggests `--host 127.0.0.1` (or `::1`,
or this machine's address). The ports must be plain decimal 1-65535
(`--port 0`, `08`, and `+4318` are refused); anything else is refused, with
exit code 2, before `--check` probes anything or a file is written.
`--host 127.0.0.1:4318` (or `127.0.0.1:`, `[::1]:4318`,
`::ffff:127.0.0.1:4318`) is refused with a hint you can paste, such as
`pass --host 127.0.0.1 --port 4318`. The hint only names a host and port
init accepts: an unspecified host becomes `127.0.0.1`, an IPv4 address
written as IPv6 becomes the IPv4 address, a host that is refused on its own
(`[::%lo]:4318`, `127.1:4318`) is said to be refused, and a port outside
1-65535 (`0`, `00`, `65536`) is not echoed. A bare IPv6 address whose last
group reads as a port (`fe80::1:4318`) is refused with both readings; write
it in brackets (`[fe80::1:4318]`) to mean the address. When the bracketed
reading is refused too (`[::1:4318]` is `::0.1.67.24`), only the port
reading is offered. An IPv4 address written as IPv6 (`::ffff:127.0.0.1`, or
the deprecated `::127.0.0.1`) is refused with a hint to pass the IPv4
address, or `::1` for IPv6 loopback. `--git-hooks` takes
`::1` with or without brackets. Those values end up in files other programs run
(the Claude Code and Codex session hooks are shell commands), and the URL
is single-quoted.

`sdf init qwen` (alias `qwen-code`) merges `enabled: true`, `otlpEndpoint`
(the HTTP receiver), `otlpProtocol: "http"`, and `logPrompts: true` into
the `telemetry` object of `$QWEN_HOME/settings.json` or
`~/.qwen/settings.json`. Qwen Code's own default for `logPrompts` is true.
`sdf init qwen` sets `logPrompts` to true, including when the `telemetry`
object already exists. It still turns
`includeSensitiveSpanAttributes` off when it finds that key on. A workspace or system file can
still turn them back on (see below); the receiver applies selective storage
before storing anything, whatever the settings ([content storage](#content-storage)). Key order, indentation, a UTF-8
BOM, big integers, and `&`, `<`, `>` in strings are kept; other keys are not
touched. The dry run prints only the telemetry keys sdf manages, not the
rest of the file or other telemetry keys, which may hold secrets (MCP
server env, `otlpHeaders`). A file with comments (Qwen Code accepts them)
or that is not a JSON object is left untouched, and so is an existing empty
file (Qwen Code cannot load one either; put `{}` in it), and the `QWEN_TELEMETRY_*`
variables are printed instead; with `--write` that is an error (non-zero
exit). `telemetry.outfile`
and per-signal `otlp*Endpoint` keys are kept and reported, because they
override the endpoint. The write runs the same precheck as the other
agents: it refuses a file with no write bit (0400, 0444, 0000, even as
root), a file the user cannot write, an unwritable directory, and, as root,
a symlink that resolves outside the settings directory and `$HOME` (for
anyone else that link is written through with a warning). It
goes through a temp file in the same directory (fsync, rename), keeps the
mode and, where the process may, the owner. The rename gives the file a new
inode, so a hard link keeps the old content and extended attributes or ACLs
are not copied. A symlink is followed with `readlink`. It must end at a
`.json` file, compared exactly (a link to `~/.bashrc` or `Settings.JSON` is refused). A link to a file that does
not exist yet (stow-style) creates it: inside the settings directory,
missing parent directories are created with mode 0700; outside it, only
when the target's directory already exists, so sdf never creates
directories elsewhere. The old file is copied into the command's backup set
first.

What wins, from Qwen Code's `resolveTelemetrySettings` and `mergeSettings`:
CLI flags (`--telemetry`, `--telemetry-otlp-endpoint`,
`--telemetry-otlp-protocol`, `--telemetry-log-prompts`,
`--telemetry-outfile`), then `QWEN_TELEMETRY_*` (and
`OTEL_EXPORTER_OTLP_ENDPOINT` for the endpoint; `QWEN_TELEMETRY_OTLP_*` and
`OTEL_EXPORTER_OTLP_*` per-signal endpoints), then the merged settings:
system (`/etc/qwen-code/settings.json`, or `QWEN_CODE_SYSTEM_SETTINGS_PATH`)
over the workspace `<cwd>/.qwen/settings.json` over the user file over
system defaults (`system-defaults.json` beside the system file, or
`QWEN_CODE_SYSTEM_DEFAULTS_PATH`). The workspace file is ignored when
`security.folderTrust.enabled` is true and the folder is not trusted (folder
trust is off by default). `sdf init --check qwen` reads every layer, shows
which one sets each key, applies the environment, says whether Qwen Code
points at this receiver over HTTP, and warns when `logPrompts` is on.
There is no session hook for Qwen Code, so its window is inferred from the
records.

`sdf init grok` prints the Grok Build variables as `export`
lines, the receiver-token header, and the same settings as a `[telemetry]`
table. Set the variables in the shell that launches grok. On a signed-in
grok 1.0.92 the table alone exported. One later run, a custom model with no
xAI login, exported 18 logs and 62 metrics and no traces once
`GROK_EXTERNAL_OTEL`, `OTEL_LOGS_EXPORTER`, and `OTEL_METRICS_EXPORTER` were
set. `--check` warns that the table alone may not be enough when those
variables are unset. The table is: `otel_enabled = true`, `otel_metrics_exporter = "otlp"`,
`otel_logs_exporter = "otlp"`, `otel_protocol = "http/protobuf"`, and
`otel_endpoint` (the HTTP receiver), plus the four content gates turned
on: `otel_log_user_prompts`, `otel_log_assistant_responses`,
`otel_log_tool_details`, and `otel_log_tool_content` all `= true` (an
`OTEL_LOG_*` environment variable still wins). `otel_log_tool_details`
is on so file paths arrive. `--write` appends that table to
`$GROK_HOME/config.toml` (default `~/.grok/config.toml`) when the file has
no `[telemetry]` table, and writes `hooks/sdf-session.json` in that
directory. Both files are checked before either is written, as for the
other agents, so a read-only `config.toml` or an unwritable `hooks/`
directory leaves both unchanged and records no backup set. That check is
not a transaction. If `config.toml` is written and `hooks/sdf-session.json`
then fails, the `config.toml` this run created is removed, and one this run
overwrote is restored from the backup set. An existing
`[telemetry]` table is left unchanged; add the printed keys to it by hand.
`sdf init grok` sets the four content gates to `true` in that table
(comments and unrelated keys stay) and prints that grok has to be started
again. A fresh init writes them true.
The file is parsed as TOML, so a `[ telemetry ]` header with spaces, an
inline `telemetry = {...}`, dotted `telemetry.x = ...` keys, and a quoted
`"telemetry"` key all count as an existing table (appending a second one
would make Grok fail to parse the file). A `config.toml` that is not valid
TOML is refused and left unchanged. A project `.grok/config.toml` cannot set
`otel_*`. Grok reads the environment over the file, so an
`OTEL_EXPORTER_OTLP_ENDPOINT` exported for another tool also redirects Grok.
`OTEL_LOG_USER_PROMPTS`, `OTEL_LOG_ASSISTANT_RESPONSES`,
`OTEL_LOG_TOOL_DETAILS`, and `OTEL_LOG_TOOL_CONTENT` set in the shell that
runs `sdf init` are reported when Grok would read them as on (`1`, `true`,
`yes`, or `on`, any case, as Grok's `env_bool` parses them; `0`, `false`,
`no`, `off`, and unknown values leave the file's value in effect), because
each one overrides the key. Three put content on the stream;
`OTEL_LOG_TOOL_DETAILS` is a metadata gate (a 4 KB `tool_parameters`
preview, full file paths, verbatim MCP/skill/plugin names, no bodies).
Grok's own defaults for all four are off. Grok has no config-file key for headers; a receiver token goes in
`OTEL_EXPORTER_OTLP_HEADERS` (see
[docs/agents.md](agents.md#optional-receiver-token)). The keys and paths are
from grok-build `user-guide/24-monitoring-usage.md` ("Config file"),
`xai-grok-telemetry/src/config.rs` (`TelemetryConfig`), and
`xai-dirs/src/lib.rs` (`GROK_HOME`) at grok-build `2bdd1d6`, read
2026-11-23.

`--write` also installs a session hook for that agent. The hook posts an
[`sdf.session` log](#session-events-as-otlp-logs) to `POST /v1/logs` when a session opens and, where the agent has such an
event, when it closes. The collector stores each as a log named
`sdf.session.open` or `sdf.session.close` and uses those as the session's
window instead of inferring one from the records. A session with no close
stays open. An agent with no hook keeps the inferred window. For Claude Code
(`~/.claude/settings.json`) and Codex (`hooks.json`), sdf adds its hook to the
`SessionStart` and `SessionEnd` arrays and keeps every other entry, matcher,
and event; an sdf hook already there, including one an older sdf wrote with
another host or port, is updated in place, so a rerun changes nothing. Only
the exact command text an sdf build has written counts as sdf's hook; a user's
own hook that also posts to `/v1/sessions` is never rewritten. An event whose
value is not an array, `null` included, is refused and the file is left as it
was. The hook exits
without effect when the collector is not running, so it never blocks the
agent. Codex posts only for the root thread, because a descendant's hook
reports the shared session id while its spans carry the thread id. Pi reads the session id from
the session manager rather than from the file name pi-otel exports. Grok
posts both edges and reads `GROK_SESSION_ID`, then `sessionId`.

For Claude Code and Codex, `--write` also appends a SessionStart hook that
runs `sdf decision brief` with no flags, a 2 second timeout, and fail-open
exit. Claude Code and Codex inject the brief from stdout. The hook reads the same store as `sdf serve`:
`~/.sdf/data/sdf-telemetry.sqlite` by default. `SDF_DB` or `--db` selects
another file. When `~/.sdf/config/serve.json` sets `db`, that path is the
default. A `sdf-telemetry.sqlite` in the session working
directory is not used unless one of those names it. Point the daemon at that same
store, or the hook injects nothing.
Grok Build does not get that SessionStart stdout hook. `sdf init grok
--write` adds a PreToolUse hook that injects the same brief as
`hookSpecificOutput.additionalContext` (2 second timeout, fail-open) after
the first tool call finishes. The hook changes to the session directory on
the event before it reads the store. A denied or rejected first call tries
again. Compact delivers the brief again. Resume does not, because the
resumed history still holds it. A session that never calls a tool does not
see the brief. Pi, Qwen Code, and Cursor do not get a brief hook;
run the command or use the skill. See
[Decisions at session start](agents.md#decisions-at-session-start).

For Grok Build, `--write` writes `$GROK_HOME/hooks/sdf-session.json` (default
`~/.grok/hooks/`). sdf owns that file: a different one is replaced, and the
old one is copied into the command's backup set first. Grok loads every `*.json` in that directory
as a user hook file, which is trusted (a project `.grok/hooks/` file is not,
until that folder is trusted), in the same
`{"hooks": {"SessionStart": [...]}}` shape. The hook reads the session id
from `GROK_SESSION_ID`, which Grok sets on every hook process
(`xai-grok-hooks/src/runner/command.rs`), then from `sessionId` or its
snake_case alias `session_id` on stdin. Stdin also carries `source` on
`SessionStart` and `reason` on `SessionEnd`. `SessionStart` does not fire for a subagent's
own session, and a child's `SessionEnd` carries `subagentType`, so the hook
posts nothing for it. The hook also sends the working directory as `cwd`:
the envelope's `workspaceRoot`, which Grok sets to the git toplevel of the
session directory (or that directory outside a checkout), else its `cwd`
(`xai-grok-shell/src/session/acp_session_impl/spawn.rs`,
`find_git_root_from_path(session_info.cwd)`; `session/acp_session/hooks.rs`,
`make_hook_envelope`). The value is passed on as the escaped JSON string it
already is, so spaces, quotes, and backslashes in the path survive. The
collector stores it as `sdf.session.cwd` on the open and close logs (one
line, at most 4096 bytes; anything else is a 400), and the summary uses it
as the session's working directory (see
[docs/outcomes.md](outcomes.md#linking-a-session-to-a-commit)). Only the
Grok hook sends `cwd`; the other agents' hooks are unchanged. Grok
substitutes `$VAR` in a hook command from its own
environment when it loads the file, and refuses a command with a `$VAR` it
cannot resolve unless the command assigns it; the sdf command uses
`sdf_`-prefixed local names, `${PATH:-}`, and `${GROK_SESSION_ID:-}` for
that reason. The token stays in the process environment. The hook command
does not name `SDF_OTLP_TOKEN` or `SDF_OTLP_TOKEN_FILE`.
`SessionEnd` hooks get 1.5 seconds by default. `sdf hook emit` stops the
post at 1 second.
Sources: grok-build `user-guide/10-hooks.md` ("Hook Locations", "Hook Events"),
`docs/custom-hooks.md` ("Variable Substitution"), and
`xai-grok-hooks/src/event.rs` (`HookEventEnvelope`, `HookPayload`) at
`2bdd1d6`, read 2026-11-23. Checked live with `grok` 1.0.92 on 2026-11-23
(see [docs/agents.md](agents.md#grok-build)). That live check covers the
open and close hook.

The same file also has one PreToolUse hook (2 second timeout) that runs
`sdf decision brief` with no flags. It changes to the first `cwd` on the
event, the directory the session was started in, and reads
`sdf-telemetry.sqlite` there. It prints that stdout unchanged as
`hookSpecificOutput.additionalContext`. The session id is `GROK_SESSION_ID`,
else the first `sessionId` or `session_id` on the event. A non-empty brief
writes a pending file under the temp directory, not in the project and not
in the sqlite store. PostToolUse writes the done marker only when that
pending file exists. A tool denied by another hook, or rejected at the
approval prompt, has no PostToolUse, so the next tool call prints the brief
again. An empty brief from an existing store writes the done marker
immediately. When the session directory has no store, the hook writes
neither file, so a later tool call reads a store created there. A missing
`sdf` writes neither file. A missing session id delivers on every tool call and
writes no file. PostCompact removes both files for that session id. A
resume (`SessionStart` with `source` `load`) keeps them, because the
restored history still holds the brief. A session with no tool call does
not see the brief. A host
trial of unified `grok` 2.0.20 on 2026-12-11 showed that this PreToolUse
channel reaches the model beside the tool result, and that a SessionStart
`systemMessage` or plain stdout does not.

Grok also runs the hooks in `~/.claude/settings.json` by default (Claude
Code compatibility). The Claude Code hook sdf writes therefore starts with
`[ -z "${GROK_HOOK_EVENT:-}" ] || exit 0`: Grok sets `GROK_HOOK_EVENT` on
every hook process, Claude Code does not, and without the check a Grok
session would also post a `claude-code` open and close. Rerunning
`sdf init claude-code --write` updates an older sdf hook in place.

The settings are the ones in [docs/agents.md](agents.md). Claude Code's variables are
from the [monitoring doc](https://code.claude.com/docs/en/monitoring-usage)
and are written to `~/.claude/settings.json`, not to a repository settings
file. Codex's `[otel]` table is from the
[config reference](https://developers.openai.com/codex/config-reference) and
is written to `$CODEX_HOME/config.toml`. Pi needs `pi install npm:pi-otel`
(the extension checked here is 0.3.0). `--install` is what runs that command.
`--write` updates `.pi/settings.json` in the current directory. `--write
--global` updates `~/.pi/agent/settings.json` instead and leaves the project
file alone. pi-otel 0.3.0 reads the project file first, then the global file.
Environment overrides both. Either write copies an existing file into the
command's backup set first and leaves a file that is not valid JSON
untouched. The
protocol in that file is `http/json`. pi-otel's own default is gRPC on port
4317, which `sdf-server` accepts. `sdf serve` does not. `sdf init --check pi` reports whether
the process environment, the project file, and the global file point at this
receiver.

## Git hooks

[![Git hooks from sdf init --git-hooks: post-commit, post-rewrite, prepare-commit-msg, and pre-push.](diagrams/10-git-hooks.png)](diagrams/10-git-hooks.png)

Source: [10-git-hooks.tldr](diagrams/10-git-hooks.tldr) (open in [tldraw](https://www.tldraw.com); the official file extension is `.tldr`).

Pi, Codex, Grok Build, and Qwen Code do not export a commit SHA, and
Claude Code exports one only with `OTEL_LOG_TOOL_DETAILS=1`. `sdf init --git-hooks`
installs `post-commit`, `post-rewrite`, `prepare-commit-msg`, and `pre-push`
(the [pre-push decision check](#pre-push-decision-check)) into the
hooks directory Git actually runs (`git rev-parse --git-path hooks`). On
Git 2.43 that directory is shared by linked worktrees, so one install covers
them. The event records the toplevel of the worktree that committed.

Run `sdf serve` first. In the checkout the agent will commit in:

```bash
sdf init --git-hooks --db /path/to/sdf-telemetry.sqlite
```

`--host`, `--port` match `sdf serve`. `--db` is the store `sdf serve`
writes (the path it prints after `db=`); only the pre-push check reads it. The hook posts only to
`http://127.0.0.1:<port>/v1/logs` (or `[::1]`). Any other host is rejected.
`http_proxy` is ignored. Re-running with the same port leaves an existing
install in place. `sdf init --uninstall-git-hooks` removes the sdf scripts
and puts back a hook they had chained.

An existing hook is not lost. An executable script is saved as
`<name>.sdf-previous`, with its bytes and mode, and run first. The
uninstall writes it back. A symlink, or a file that is not
executable, is left untouched and the command fails. `core.hooksPath` is
never changed. If it already points at husky, lefthook, or pre-commit, sdf
writes chain scripts under the common git dir's `sdf-hooks/` and prints the
lines to add. It does not edit those tools' files.

```bash
# husky: add to .husky/post-commit and .husky/post-rewrite
# Put these lines before any exit 0, or at the top of the file.
sh /path/to/.git/sdf-hooks/post-commit
# and to .husky/prepare-commit-msg
sh /path/to/.git/sdf-hooks/prepare-commit-msg "$@"
# and to .husky/pre-push (the script reads git's ref lines on stdin)
sh /path/to/.git/sdf-hooks/pre-push "$@"
```

Put each line before any `exit 0`, or at the top of the file. Lines after
`exit 0` never run, and the commit still succeeds. Lefthook gets the same
commands in `lefthook.yml`. pre-commit does not run `post-commit` unless you
add a hook that calls the script. A shell script that lefthook or pre-commit
calls has the same rule: the sdf line has to run before any `exit 0`. If
`.husky`, `lefthook.yml`, or `.pre-commit-config.yaml` is present but
`core.hooksPath` is unset, Git is not using them yet; the install says so.

`sdf init --git-hooks` changes one repository. To give every future clone and
`git init` the same hooks, install them into Git's template directory:

```bash
sdf init --git-template --set-template-dir
```

`--set-template-dir` creates `~/.sdf/git-template`, copies Git's default
template into it when the directory is empty (so new repositories still get
the stock sample hooks and `info/exclude`), installs the sdf hooks there, and
runs `git config --global init.templateDir` to that path. The command prints
the previous value, which is unset the first time. `sdf install` migrates a
legacy `~/.config/sdf/git-template` into `~/.sdf` and rewrites
`init.templateDir` when it still points at the old path.
`sdf init --git-template` alone does not change git config.

If `init.templateDir` is already set, `sdf init --git-template` installs into
that directory and does not change git config, including when
`--set-template-dir` is also passed. `GIT_TEMPLATE_DIR`, when set, is the
directory Git actually uses and overrides `init.templateDir`. The command
installs there and does not write git config. An existing hook is chained or
refused the same way as in a repository. A template you already have is not
replaced.

```bash
sdf init --uninstall-git-template
sdf init --uninstall-git-template --unset-template-dir
```

Uninstall removes the sdf hooks from the template directory in use.
`--unset-template-dir` unsets `init.templateDir` only when that value is
`~/.config/sdf/git-template`, and it prints the previous value. A template
you configured yourself is left in git config. The directory is left on disk.

Existing repositories are unchanged. Run `sdf init --git-hooks` in each one,
or re-run `git init` there. `git init` copies template hooks that are missing
and does not replace a hook that already exists. A new clone, and `git init`
of a new directory, pick the template up. `GIT_TEMPLATE_DIR` still overrides
the config value.

The hook is POSIX `sh`. It runs `sdf hook emit git-commit` and passes the
payload on stdin. A missing `sdf`, a refused connection, or a slow receiver
does not fail the commit. The command stops at 1 second and exits 0. The POST body is an
OTLP log named `sdf.git.commit` with the commit SHA, the checkout toplevel,
the branch name, the agent session id, and any `SDF-Decision` trailer
values. It does not include the subject, the body, other trailers, or the
diff. Trailer values are read with
`git log --format=%(trailers:key=SDF-Decision,valueonly)` (the same form
pre-push uses), never `git interpret-trailers --parse`, which would emit
every trailer including `Signed-off-by`. A malformed id is dropped, is not
sent, and does not fail the commit. `sdf summary` reads the subject from
the local git object after the link, the same way it does for a SHA the
agent exported.

When `sdf serve` receives that event, it appends a `commit implements
decision` edge for each valid `SDF-Decision` id, or, if no trailer ids were
sent and the commit's session already implements exactly one active
decision, for that decision. Unknown or retracted ids are rejected and
logged (SHA and id only) and never become ghost edges. The id is not stored
as a trailer record: only the implements edge is persisted. Each of those
edges records `exists`. The check runs only when that edge will be
written or a stored false can be upgraded. An unknown or retracted id is
rejected first and does not start git. One gathered commit spends at most
5 seconds in git, and that work finishes before the write lock is taken.
That clock starts when the first git lookup runs, after the
decision is known to exist and is not retracted. It is `git cat-file -t`
and `git rev-parse --verify <sha>^{commit}` in the checkout `sdf.git.repo`
names, with the id and the path as separate arguments. Each command is
limited to 2 seconds, and its pipe wait is reserved inside the time still
left on the 5 second clock. That checkout has to be on the same
machine as `sdf serve`. `sdf.git.repo` is a path the client chose, and
`exists` true only means this process found that full commit object in
that local directory. A missing checkout, a short SHA, a ref name, or an
object that exists only in another repository stores `exists` false. A
pair this ingest does not ask git about, because it is past 32 checks or
past those 5 seconds, is stored as not-checked rather than as a git miss.
Readers still report that row as unverified. It is not NULL. Git is
invoked with `GIT_NO_LAZY_FETCH=1` (added in git 2.44) and
`-c protocol.allow=never -c core.fsmonitor=false -c core.hooksPath=/dev/null`,
so a git that ignores the environment variable still cannot fetch or run
a hook from the checkout's config. `sdf decision audit` and
`sdf decision recall` call that false flag unverified. `exists` does not
mean the commit is authentic. A later event for the same edge that does
confirm the object upgrades a stored false or a not-checked row to true.
A stored true stays true. A 200 is not returned until that write has
committed. A repeated event for the same SHA does not create a duplicate
edge.

`prepare-commit-msg` appends an `SDF-Session: <id>` trailer only when a
session id is present. It does not write an `SDF-Decision` trailer.
`post-commit` and `post-rewrite` post `sdf.git.commit` for every commit,
including one with no session and no trailer. A commit made outside an
agent gets no `SDF-Session` trailer and the event has no session id, so
it is recorded and not attributed. If two agents' ids are set at once,
the commit is not attributed and the event is still posted, with no
session id. Hooks installed by an older sdf post a commit with no
session only when it carries a valid `SDF-Decision` trailer, and they
do not read the Claude Code or Qwen Code variables; re-run
`sdf init --git-hooks` to replace them in place.

The id has to be the one the agent's telemetry already uses:

| Agent | Variable | Stored session id |
| --- | --- | --- |
| Pi | `PI_SESSION_FILE` | File name with a trailing `.jsonl` removed. pi-otel 0.3.0 does `basename(file, ".jsonl")`. `PI_SESSION_ID` is only the short trailing id and is not used. An ephemeral session has no file, exports no session id, and is not linked. |
| Grok Build | `GROK_SESSION_ID` | `session.id`. The git hook sets `sdf.git.agent` and its resource `service.name` to `grok`. Re-run `sdf init --git-hooks` to replace a hook installed by an older sdf. sdf reads an older hook event as `grok` and does not rewrite stored rows. Grok adds `GROK_SESSION_ID` to its session environment, which its shell tool passes to each command (grok-build `xai-grok-shell/src/session/agent_rebuild.rs` and `xai-grok-tools/src/implementations/grok_build/bash/mod.rs` at `2bdd1d6`), and hooks receive the same variable (`user-guide/10-hooks.md`). Checked live with grok 1.0.92 on 2026-11-23: a commit made by Grok's shell tool carried an `SDF-Session` trailer equal to the exported `session.id`. A Pi or Codex process started from a Grok shell inherits `GROK_SESSION_ID`, so its commits have two ids and are not attributed. Checked live with grok 2.0.13 on 2026-12-07: its shell tool, run by the agent-host runtime, also sets `CURSOR_CONVERSATION_ID` to the same id (and `GROK_AGENT=1`). The hook does not read `CURSOR_CONVERSATION_ID`, so it is not counted as a second agent, and it attributes nothing on its own. |
| Claude Code | `CLAUDE_CODE_SESSION_ID` | `session.id`, with `service.name` `claude-code`. Claude Code (v2.1.132 and later) sets the variable in its Bash and PowerShell tool and hook subprocesses, and its [environment variable reference](https://code.claude.com/docs/en/env-vars) says the value matches the hook `session_id` and changes on `/clear`. That hook `session_id` is the id sdf's Claude Code session hook already posts for the telemetry's `session.id`. When Claude Code also exports the commit SHA (`OTEL_LOG_TOOL_DETAILS=1`), the session links as `exact` and the hook event is not used. Not run live here. |
| Qwen Code | `QWEN_CODE_SESSION_ID` | `session.id`, with `service.name` `qwen-code`. Qwen Code v0.28.4 sets `process.env.QWEN_CODE_SESSION_ID` to `Config.getSessionId()` (`packages/core/src/config/config.ts`, also on `/clear`) and passes it to its shell tool (`packages/core/src/services/shellContextEnv.ts`, from QwenLM/qwen-code#4649); `telemetry/loggers.ts` puts the same `getSessionId()` in `session.id`. A Qwen started from Claude Code's Bash tool inherits `CLAUDE_CODE_SESSION_ID`, so its commits have two ids and are not attributed. From the source, not run live here. |
| Codex | `CODEX_THREAD_ID` | `conversation.id`, the emitting thread. On Codex 0.167.0, `CODEX_SESSION_ID` equaled `CODEX_THREAD_ID` for a live `codex exec` (`SessionId::from(thread_id)` in `codex-rs/core/src/session/session.rs` on tag `rust-v0.167.0` sets them equal on a root thread). A subagent can set `CODEX_SESSION_ID` to the root id instead, so the hook reads `CODEX_THREAD_ID` and does not read `CODEX_SESSION_ID`. |

Pi was checked against pi-otel 0.3.0's source (`sessionIdRef = basename(file, ".jsonl")`) and the session file name `<timestamp>_<id>.jsonl`. The hook behavior below does not start an agent.

Try it without a model call. From the checkout, with `sdf serve` writing
its database in this directory:

```bash
sdf init --git-hooks
export CLAUDE_CODE_SESSION_ID=ses_example
git commit --allow-empty -m "try sdf git hook"
unset CLAUDE_CODE_SESSION_ID
sdf summary
```

Summary shows session `ses_example`, tool `claude-code`, match `hook`. That commit
is the whole session until Claude Code exports a trace with the same
`session.id`; the trace joins it. A later commit in this shell with the
variable unset is not linked to it. For Pi, set `PI_SESSION_FILE` to the
session JSONL path (the stem is what pi-otel exports) rather than only
`PI_SESSION_ID`. For Grok Build, set `GROK_SESSION_ID` to the `session.id`
the events carry; for Claude Code and Qwen Code, set `CLAUDE_CODE_SESSION_ID`
or `QWEN_CODE_SESSION_ID` the same way. For Codex, set `CODEX_THREAD_ID` to the thread id from
`conversation.id`. On Codex 0.167.0, `CODEX_SESSION_ID` equaled
`CODEX_THREAD_ID` for a live `codex exec`.

The hook's `service.name` matches the Codex process that committed, so one
session does not show two names. A parent command of `codex exec` (or
`codex-exec`) is `codex_exec`. On a live `codex exec` on 2026-11-11, the
hook event and Codex telemetry both used `service.name` `codex_exec`. If
`CODEX_INTERNAL_ORIGINATOR_OVERRIDE` is a short token of letters, digits,
`.`, `_`, and `-`, that token is the exec service name instead, which is
what Codex 0.167.0 uses for `codex exec`. A parent `codex`, `codex-tui`, or
`codex-app-server` is `codex-app-server`. If the parent chain is not Codex,
the hook uses `codex_exec`. The interactive name is from the 0.167.0 source
and was not re-checked against a live TUI.

Codex's default `workspace-write` sandbox mounts `.git` read-only.
`FileSystemSandboxPolicy::workspace_write` in Codex 0.167.0 adds `.git`
unless an explicit write rule already covers that path. The agent cannot
`git add` or `git commit`, the hooks never run, and no outcome is recorded.
That default was verified on 2026-11-11 (Asia/Bangkok) with Codex 0.167.0,
model `mistralai/mistral-nemo` via OpenRouter, and sdf built from `3f0a35a`.

The preferred option is the narrower one: keep `workspace-write` and list
the checkout `.git` in `sandbox_workspace_write.writable_roots`. That was
live-verified on the same Codex. The banner listed the `.git` path as
writable, the commit succeeded, and sdf linked it with match `hook`. The
`SDF-Session` trailer matched `CODEX_THREAD_ID` and `conversation.id`.
`CODEX_SESSION_ID` equaled `CODEX_THREAD_ID`. A human commit with no agent
session variables set stayed unlinked. The current hook still posts
`sdf.git.commit` for that commit, with no session id.

```bash
codex exec -C <repo> -s workspace-write \
  -c 'sandbox_workspace_write.writable_roots=["<repo>/.git"]'
```

The same setting in `config.toml`:

```toml
[sandbox_workspace_write]
writable_roots = ["<repo>/.git"]
```

A linked worktree also needs the common git dir on `writable_roots`
(`git rev-parse --git-common-dir`). That path was not live-tested.

`--sandbox danger-full-access` also committed and linked on that run. It
is broader than a `.git` writable root.

`post-rewrite` runs on `git commit --amend` and `git rebase`. The replacement
SHA is stored, and the previous SHA from that rewrite is not linked once the
new object is in the checkout. A GitHub squash merge does not run a local
hook. The `SDF-Session` trailer survives only when the squash commit message
keeps it. GitHub's default squash message is the pull request title, not the
commit trailers, so this does not happen unless the message is edited to
include the trailer (or the merge method keeps the commit messages). GitHub
then adds a blank line and `Co-authored-by`. Summary still matches the
`SDF-Session` line. When the hook SHA is gone and the line is still in a
local commit, summary links that commit with match `trailer`. A trailer for
one session is not given to another session by the time-window heuristic.

### Pre-push decision check

`pre-push` is the gate for decision records ([#286](https://github.com/paulpham157/sdf/issues/286)):
when you push, it warns about pushed commits that implement no decision, and
when a changed file name matches a path glob on an active decision
([#305](https://github.com/paulpham157/sdf/issues/305)). It runs
`sdf decision pre-push` with the hook's stdin and sends nothing to the
receiver. File names of pushed commits are read, never content.

```text
sdf: pre-push: 1 of 2 pushed commits recorded in SDF implement no decision:
  commit:a97b77f8b46b4338b03aebd2ae367acf23dee561
    session: grok-7f3c2a9e
    its session is linked to: decision:store-columns
    link it: sdf decision link --db /path/to/sdf-telemetry.sqlite --relation implements --from commit:a97b77f8b46b4338b03aebd2ae367acf23dee561 --to decision:store-columns
No decision yet? Record one first: sdf decision add --id ID --statement TEXT --status decision
A commit can also name its decision with an "SDF-Decision: ID" trailer.
The push continues (warn mode). Skip the check with git push --no-verify or SDF_PRE_PUSH=off.
```

**Which commits.** Git gives the hook one line per ref
(`local_ref local_sha remote_ref remote_sha`). For each, the check lists the
non-merge commits the push sends: `local_sha ^remote_sha` for an update; for
a new branch (`remote_sha` all zeros), or a `remote_sha` this clone does not
have, the commits not on any `refs/remotes/<remote>/*` branch (all
remote-tracking branches when the remote is a URL). A delete (`local_sha`
all zeros) sends nothing and is not checked. Merge commits are left
out before either check (`git log --no-merges`). At most the newest 1000
commits are checked. In strict `--mode block`, a push of more than that
exits 1. `warn` and `--trust-trailers` print the note and still exit 0.

**What counts as covered.** `warn` (the default) judges a pushed commit
SDF recorded (a stored `sdf.git.commit` or a Claude Code tool result
names the SHA) or that carries an `SDF-Decision: <id>` trailer. The hook
posts `sdf.git.commit` for every commit, including one with no session,
so warn names those commits once the current hook is installed. A commit
with no stored event and no trailer is not judged. A judged commit is
covered when an `implements` edge runs from `commit:SHA` to a recorded
decision that is not retracted (a superseded one still counts), or when
the trailer names such a decision. The `exists` flag is not read. A link
from the commit's session alone does not count, but the warning names
the session's active decisions as the likely `--to`. A trailer that names
no recorded decision, or a retracted one, is reported. The trailer is a
claim in the commit message.

`--mode block` judges every pushed commit. It does not treat a bare
`SDF-Decision` trailer as covered, and it does not skip a commit the hook
never saw. A commit is covered when an `sdf.git.commit` event names a
session id that also appears on some other stored row (a real session,
not that commit event alone), or when an `implements` edge has `exists`
true, points at a decision that is not retracted, and was stored by
`sdf decision link` after that command confirmed the commit in a checkout.
An auto-link `exists` flag, including one the hook stored from an
`SDF-Decision` trailer, does not cover without that real session. An edge
with `exists` false, unset, or with no recorded source does not cover on
its own. A forged `sdf.git.commit` posted to the unauthenticated receiver
does not cover when it has no real session, even if it names this checkout
and auto-link then stores `exists` true. Reusing a session id that is
already real does cover: the receiver does not authenticate that id.
Stderr names each uncovered SHA, prints `sdf decision link`, and the
command exits 1. Running that link in the checkout records the
confirmation and then covers the commit. `--trust-trailers` with
`--mode block` keeps the warn rules above, and exits 1 when one of those
judged commits is not covered. Because the hook now records every commit,
a human commit with no trailer is judged under warn and under
`--trust-trailers`. It does not change warn. Store, git, and timeout
failures still exit 0 with `--trust-trailers`.

**Modes.** `warn` (default) prints and exits 0. `block` makes the push
fail when a pushed commit is not covered by the block rules above. `off`
skips the check, including the path warning. Set the mode per repository
with `git config sdf.prePush block`, or per command with
`SDF_PRE_PUSH=block|warn|off`, which wins over git config.
`git push --no-verify` skips every pre-push hook.

**Limits.** Local pre-push is still advisory. It cannot stop
`git push --no-verify`. An unauthenticated receiver can still accept a
forged event that reuses a real session id already in the store, and
that event covers strict block. CI
([#406](https://github.com/paulpham157/sdf/issues/406)) is the
authoritative gate.

- In `warn`, and in `--mode block --trust-trailers`, an `SDF-Decision` trailer is a claim, and a commit with no stored event and no trailer is not examined. The current hook stores an event for every commit, so a human commit with no trailer is examined.
- In `--mode block` without `--trust-trailers`, a trailer alone is not covered, a commit the hook never saw is not covered, and an auto-link `exists` true written from that trailer is not covered without a real session. `exists` true means this process found that full commit object in the checkout the event or `sdf decision link` named. It is not authenticity.
- In strict `--mode block`, a missing, unreadable, or corrupt store, a git error, a check longer than 5 seconds, and a push of more than 1000 commits exit 1. `warn` and `--trust-trailers` still print a warning and exit 0. A missing `sdf` binary, before the command runs, still lets the push go on. A branch delete sends no commits and exits 0.
- `git push --no-verify` skips the pre-push hook.

**Paths on a decision.** `sdf decision add --path GLOB` (repeatable) and
`sdf decision scope --id ID --path GLOB` record path globs on a decision.
Globs are append-only: nothing updates or removes one; record another
decision to change the scope. A glob is a small case-sensitive gitignore
subset (`*`, `?`, `**`, a trailing `/` for a directory) with no `!`
negation. At most 32 globs, each at most 256 bytes, no leading `/`, no `.`
or `..` segment, no backslash. A trailing `/` matches paths inside that
directory, not a file whose name is the directory: `build/` matches
`build/out.o` and does not match a file named `build`. The check sees
file names only, so it cannot tell a directory from a file of the same
name. The check matches every active settled decision that has a glob
(`effective_status` active and `status` decision). A hypothesis,
a retraction, and a superseded decision are not matched, and a superseded
decision's globs are not inherited. A `refines` edge leaves both decisions
active, and each matches only its own globs. A commit already linked to
that decision (an `implements` edge from `commit:SHA`, or an `SDF-Decision`
trailer naming it) is not reported for it. A path match is a warning, exit
0, even when `sdf.prePush` is `block`. `git config sdf.prePushTouches off`
silences only that warning. `sdf decision touches` runs the same match for
a range or for NUL-separated paths and exits 3 when something matches,
and exits 1 when the store file is missing.

```text
sdf: pre-push: 2 pushed commits touch paths scoped by 1 active decision:
  decision:no-cgo (locked) "Do not add cgo to the store"
    internal/store/** matches internal/store/store.go (commit 1a2b3c4d), and 3 more
Touching is not a violation; link the commit if it follows the decision (SDF-Decision: no-cgo). The push continues. Silence: git config sdf.prePushTouches off.
```

Changed paths are capped at 20000 (then `only the first 20000 changed paths
were checked`), and each decision's warning shows at most 3 paths. A locked
brief constraint is labelled `locked`. The changed paths are not written to
the store and are not sent anywhere.

**Fail open.** A push never fails because SDF is unavailable, in any mode.
The check prints one line and the push continues when: no `sdf` binary is
found (the hook runs the binary that installed it, else `sdf` on `PATH`), an
older `sdf` lacks the command, no store is configured, the store file is
missing or unreadable, git cannot list the range, or the check takes more
than 5 seconds. A large or slow local store, including one written to
stall a reader, can use that whole budget; the hook then prints the skip
line and the push continues, so the path warning is not shown. The same
skip happens when one git listing is larger than 32 MiB. `sdf serve` itself does not need to be running: the check
opens the store read-only (`OpenReadOnly`, like `sdf decision audit`), so it
never writes, migrates, or creates it. `SDF_PRE_PUSH_DB` overrides the store
the hook was installed with. Without `--db` and without that variable, the
hook prints a one-line note on each push that has commits.

**Chaining.** An existing `pre-push` is chained like the other hooks: it is
saved as `pre-push.sdf-previous` and runs first with the same arguments
and stdin. When it exits non-zero, the hook exits with that status and the
sdf check does not run. Re-running `sdf init --git-hooks` with the same
options changes nothing; `sdf init --uninstall-git-hooks` puts the previous
hook back.

**Privacy.** `prepare-commit-msg` still writes only an `SDF-Session`
trailer. `post-commit` and `post-rewrite` read and send only
`SDF-Decision` trailer values, never the subject, the body, other
trailers, or the diff, using
`git log --format=%(trailers:key=SDF-Decision,valueonly)`. The pre-push
check reads that same trailer locally, and file names of pushed commits
only, never content, and sends nothing anywhere. Those file names are not
stored. Nothing writes an `SDF-Decision` trailer for you; a trailer is
public once pushed. The receiver stores only a `commit implements
decision` edge, not the raw message or other trailer text.
