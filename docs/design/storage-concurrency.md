# Storage concurrency

Status: the loopback per-address exemption in the follow-up is in the
collector. SQLite is unchanged. The tables below are one run of
`bench/concurrency` on 2026-11-29, from before that exemption. Repeat a
run before treating a later machine as the same.

The question is what to do when one person runs many coding agents at
once (Claude Code, Codex, Qwen, Grok Build, Pi, and the others),
each of them calling `sdf decision add`, `sdf hook stop`, and
`sdf decision brief`, and each of them exporting OTLP to one
`sdf serve`. The store is one SQLite file in WAL mode. Related open
notes are [group commit](https://github.com/paulpham157/sdf/issues/274),
[a central deployment](https://github.com/paulpham157/sdf/issues/275),
and [a durable queue](https://github.com/paulpham157/sdf/issues/277).
The WAL switch retry in
[pull request 370](https://github.com/paulpham157/sdf/pull/370) is
already in the binary this harness built.

On this machine the database is not what fails first. A realistic pace
of two exports a second per agent was accepted through 64 agents, with
the server using a few hundredths of a core. That figure assumes the
harness shape: one keep-alive connection per agent (`MaxConnsPerHost`
1 on that agent's client). A real exporter may open several connections
and would have reached the per-address cap with fewer agents in that run.
At 128 agents under that same one-connection shape, about half of the
posts were HTTP 429 because every local client shares `127.0.0.1` and
the default cap was 64 connections from one address. Before the loopback
exemption that cap could be raised with `--max-conns-per-ip` or
`SDF_MAX_CONNS_PER_IP`. On a bind that is not loopback, it still can.
An explicit `--max-conns-per-ip` also applies on a loopback bind, and
it is clamped to `--max-conns`.
When a bearer
token is set, a separate cap applies:
`netlimit.DefaultMaxConnsPerToken` (64) on authenticated requests in
flight. Idle connections do not hold a token slot. This run set no
token, so that cap was not in the measurement. SQLite is idle in the
128-agent paced cell: the write-lock probe's median wait is 0.04ms, and
the server's CPU time is 0.14s across a 3s window. No cell in the
matrix returned `database is locked`, a client timeout, an HTTP 5xx, or
a brief that could not read the file.

Saturated ingest, where every agent posts as fast as the server will
take it, accepted about 5.6k exports a second in this run (about
45,000 rows a second). Repeats of the same harness moved headline rates
by about 15–25%, so read that as roughly 4.5k–7k exports a second on
this class of guest. The OTLP rows record accepted exports, latency,
HTTP status, and server CPU time. They do not record a commit rate or
how busy the writer was. Raw SQL on the same schema committed about
8.1k batches a second, one export per commit. Grouping 32 exports into
one commit raised that raw row throughput by about 2.2×. Group commit
is not shown to be the limit on this disk. `synchronous=FULL` against `NORMAL` is about 15–35% and
depends on the disk. This guest's single comparison was at the low end
of that range.

## Follow-up: loopback per-address cap

The per-address cap is no longer applied on a loopback bind unless
`--max-conns-per-ip` or `SDF_MAX_CONNS_PER_IP` is set. Only the exact
bind strings `127.0.0.1`, `localhost`, and `::1` are exempt.
`127.0.0.2`, `LOCALHOST`, `[::1]`, and `127.1` keep the cap. The bind
host decides. A peer of `127.0.0.1` does not exempt `0.0.0.0`. The key
is still `RemoteAddr`. `X-Forwarded-For` is not read. The per-token cap
is unchanged. The UI listener still applies the per-address cap. The
total cap stays 128 (`netlimit.DefaultMaxConns`) on each OTLP listener.
On that bind any local process can hold all 128 slots. `/health` and
exporters then get HTTP 503 with `Retry-After: 1`. This is not new. The
old per-address cap of 64 was already one shared bucket for
`127.0.0.1`, so a local process holding 64 already blocked every
loopback client. A configured token still applies the per-token cap to
authenticated requests.

One re-run on the same class of guest (4 vCPU, local ext4, go1.26.11,
3s, one keep-alive per agent, default flags, `--host 127.0.0.1`) after
that change:

| Agents | Offered/s | Accepted/s | p50 ms | p99 ms | HTTP 429 | HTTP 503 | Other | Server CPU s | Lock-wait p50 ms |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 128, before | 256 | 128.0 | 1.73 | 35.08 | 380 | 0 | 4 | 0.14 | 0.04 |
| 128, after | 256 | 262.2 | 6.29 | 55.92 | 0 | 0 | 0 | 0.25 | 0.04 |
| 160, after | 320 | 258.8 | 15.26 | 37.20 | 0 | 191 | 1 | 0.22 | 0.04 |

The before row is this guest, not the table in Paced agents (that run
had 383 HTTP 429). Its p50 of 1.73ms counts the 429s; success-only p50
there was 6.02ms. After, at 128 agents, every post was accepted, so p50
is the success latency (6.29ms). Accepted/s sits a little above the
offered 256, the same kind of overshoot the 64-agent cell showed. This
is one run. The earlier note that repeats move headline rates by about
15–25% still applies. Server CPU in the 3s window went from 0.14s to
0.25s with about twice as many accepted posts. Lock-wait p50 stayed
0.04ms. No `database is locked` and no HTTP 5xx other than the total-cap
503s.

At 160 agents the accepted rate stays near 256/s, which is 128
keep-alive slots at two exports a second. The extra agents got HTTP 503
`too many connections` with `Retry-After: 1` (191 responses). One
further failure was the client reporting that same 503, written at
accept before the request, as a transport error. There were zero HTTP
429s. SQLite was not the limit: lock-wait p50 was 0.04ms and server CPU
was 0.22s.

The total cap was not raised. A listener holding 128 keep-alives has no
free slot, so the next connection is that same 503. `GET /health` is a
connection on the HTTP listener, and it gets that 503 while the cap is
full. The response is already retryable (`Retry-After: 1`). The
128-agent paced cell itself does not open a 129th connection, and its
posts returned no 503. An operator who wants a spare slot, or more than
128 connections, sets `--max-conns`. Read deadlines and the in-flight
byte cap are unchanged.

## How the harness measures

```bash
go run ./bench/concurrency -duration 3s -out /tmp/sdf-concurrency.json
```

`make bench-concurrency` runs that default. The default agent counts
are 4, 8, 16, 32, 64, and 128. The binary is built with `CGO_ENABLED=0`.
Each cell uses a new database seeded with 32 decisions. The UI is off.
gRPC listens and receives nothing. `SDF_*` variables are removed from
the child environment so a token or a cap in the shell cannot change
the run.

Each OTLP request is one signal, eight records, `application/x-protobuf`,
on one keep-alive connection owned by that agent. The transport sets
`MaxConnsPerHost` to 1. The bodies are one shape: traces 2560 bytes,
logs 2976 bytes, metrics 999 bytes, with prompt text so the receiver
redacts before the insert. Agents rotate traces, logs, and metrics.
There is no sweep of batch size or connection count per agent.

`decision add` passes `--decided-by benchuser`, so the gh and git lookup
is not on that path. One extra sample omits the flag. `hook stop` is
given a session id so it opens the store. It still exits 0 when the
read fails, which is the command's fail-open behavior, so a locked hook
would not show up as a failed status. `brief` exits 0 and prints
`sdf decision brief unavailable` when the read fails; the harness counts
that line as unavailable. Neither happened in this run.

The lock probe is a separate connection that times `BEGIN IMMEDIATE`
and then rolls it back, at most once every 20ms. It is an extra writer.
The read probe is `SELECT COALESCE(MAX(id), 0) FROM records` on a
read-only connection. Percentiles use every finished attempt. A fast
429 pulls p50 down; where that happens, the success-only p50 is noted.
There were no timeouts to pull p99 up.

Cells:

| Cell | What it does |
| --- | --- |
| `otlp` | Agents post as fast as they can. Default caps: 128 connections. The loopback bind does not apply the per-address cap of 64. |
| `otlp-raised` | The same, with both caps set to 4096, so the cap is not the limit. |
| `cli` | No server. Each agent loops `brief`, `decision add`, and `hook stop` as fast as it can. The processes are the writers. |
| `mixed` | Saturated OTLP, and every agent runs one of each CLI command together at the start. |
| `paced` | One export per agent every 500ms (two a second), plus one of each CLI command during the window. |
| `micro` | No HTTP. Process startup, `store.Insert`, open cost, and raw grouped commits. |

The client waits 20ms after a 429 or 503. The receiver sends
`Retry-After: 1`. A real exporter waits that long. The harness waits
less so a 3s window still records repeated rejects. CLI and HTTP
timeouts are 7s. The store's `busy_timeout` is 5s.

This is one fresh file per cell, seeded with 32 decisions and no
telemetry rows, not a multi-gigabyte store. A saturated cell grew to
about 60–80MB in 3s. The warm insert below starts after 10,000 rows and
then writes tens of thousands more; it is not a year of telemetry.

## Limits of this measurement

These bounds are part of the result.

- One guest. The filesystem under the database was local ext4
  (`/dev/vdc`). NFS was not measured.
- One `sdf serve` process. The CLI cells are separate processes. There
  is no second receiver.
- One payload shape: eight records per request, protobuf bodies of 999,
  2560, and 2976 bytes. One keep-alive connection per agent.
- A 3 second window. Each cell starts from a fresh database with 32
  seeded decisions.
- The tables are one run, on 2026-11-29. Repeats of the same harness
  moved the headline rates by about 15–25%. The tables keep that run's
  figures. Prose that states a ceiling uses the range.
- In the paced cell each agent runs `brief`, `decision add`, and
  `hook stop` once. The paced CLI p99 is the extreme of one sample per
  agent. At four agents it is the maximum. It is not a tail estimated
  from a long series.
- No token was set, so `netlimit.DefaultMaxConnsPerToken` was not
  applied. The harness also removes `SDF_*` from the child environment.

## Machine

| | |
| --- | --- |
| Go | go1.26.11, `GOMAXPROCS` 4 |
| OS | linux/amd64 |
| CPU | 4 × Intel Xeon (the virtual CPU reported by the guest) |
| Memory | 16003 MiB |
| Temp filesystem | ext4 on `/dev/vdc` |
| Journal | WAL, writer `synchronous=NORMAL`, one connection, as `store.Open` sets them |

Windows and macOS were not measured. The connection cap is the same Go
listener on every OS. SQLite's lock errors were not exercised, because
no attempt waited out `busy_timeout`.

## Saturated OTLP

Accepted exports per second, latency of every finished attempt, HTTP
429, and server CPU seconds over the ~3s window. CPU seconds above 3
mean more than one core. There were no 503s, no 5xx, and no timeouts.

| Agents | Scenario | Accepted/s | p50 ms | p95 ms | p99 ms | 429 | Other | Server CPU s |
| ---: | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 4 | default caps | 4596 | 0.64 | 1.77 | 6.11 | 0 | 0 | 4.32 |
| 8 | default caps | 4531 | 1.23 | 5.71 | 8.80 | 0 | 0 | 4.50 |
| 16 | default caps | 5043 | 2.73 | 8.79 | 10.27 | 0 | 0 | 4.82 |
| 32 | default caps | 5446 | 4.66 | 11.63 | 13.34 | 0 | 0 | 5.19 |
| 64 | default caps | 5620 | 12.08 | 16.09 | 18.93 | 0 | 0 | 4.99 |
| 128 | default caps | 5630 | 8.69 | 15.52 | 18.65 | 9148 | 95 | 5.60 |
| 4 | caps 4096 | 4265 | 0.68 | 1.79 | 7.34 | 0 | 0 | 4.28 |
| 8 | caps 4096 | 4284 | 1.27 | 6.16 | 9.65 | 0 | 0 | 4.46 |
| 16 | caps 4096 | 4659 | 3.06 | 8.47 | 11.12 | 0 | 0 | 5.09 |
| 32 | caps 4096 | 5015 | 5.25 | 12.09 | 14.30 | 0 | 0 | 5.50 |
| 64 | caps 4096 | 5862 | 11.08 | 15.92 | 19.17 | 0 | 0 | 5.54 |
| 128 | caps 4096 | 5788 | 21.66 | 31.31 | 37.32 | 0 | 0 | 5.08 |

The "default caps" rows were measured before the loopback exemption.

At 128 agents with the default cap, success-only p50 is 11.7ms and
success-only p99 is 19.1ms. The all-attempt p50 is lower because a 429
returns quickly. The 95 "other" results are the Go client reporting
`readLoopPeekFailLocked` after the server closed the rejected
connection. They are not HTTP 5xx and not SQLite errors. The same cell
with the cap lifted accepts every post, at a higher latency, and the
accepted rate does not go up.

In-process `store.Insert` of the same eight-row batch, no HTTP:

| Setup | Commits/s | Rows/s | p50 ms | p99 ms |
| --- | ---: | ---: | ---: | ---: |
| 1 goroutine, empty file | 5306 | 42445 | 0.13 | 0.74 |
| 1 goroutine, after 10,000 rows | 4738 | 37906 | 0.14 | 0.78 |
| 16 goroutines, one Store | 6519 | 52149 | 1.41 | 11.06 |

HTTP accepted about 5.6k exports a second. The raw one-export commit
loop, which is not the HTTP path, committed about 8.1k batches a
second. The OTLP rows do not say how much of the 5.6k was commit time
or how saturated the writer was: they have no commit-rate counter and
no writer-utilisation counter. In-process `store.Insert` on one
goroutine was about 5.3k commits a second, and 16 goroutines on that
same Store reached about 6.5k. Sixteen goroutines beat one because
redact and JSON run before the lock. Server CPU in the saturated cells
was about 1.4–1.9 cores. That is consistent with prepare work beside
one committing connection. It is not a measurement that fsync was, or
was not, the whole of the wait.

The read probe stayed near 0.09ms p50 in every saturated cell, including
128 agents. WAL readers are not waiting on the writer.

## Paced agents

Two exports a second is the stand-in for a busy agent. The offered rate
is `2 × agents`. CLI latency in this table is p50.

| Agents | Offered exports/s | Accepted/s | Export p50 ms | Export p99 ms | 429 | decision add p50 ms | brief p50 ms | hook stop p50 ms | Lock-wait p50 ms | Server CPU s |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 4 | 8 | 8.0 | 1.20 | 2.51 | 0 | 4.94 | 6.91 | 4.84 | 0.03 | 0.02 |
| 8 | 16 | 16.3 | 2.12 | 3.96 | 0 | 5.46 | 7.63 | 5.45 | 0.04 | 0.03 |
| 16 | 32 | 34.3 | 2.67 | 5.85 | 0 | 5.05 | 7.49 | 5.31 | 0.04 | 0.05 |
| 32 | 64 | 70.1 | 5.81 | 12.87 | 0 | 5.10 | 7.11 | 5.62 | 0.04 | 0.10 |
| 64 | 128 | 130.2 | 7.57 | 34.52 | 0 | 4.68 | 6.74 | 5.06 | 0.04 | 0.14 |
| 128 | 256 | 128.0 | 5.73 | 25.44 | 383 | 4.59 | 7.03 | 4.82 | 0.04 | 0.14 |

At 128 agents the success-only export p50 is 9.7ms. Accepted throughput
is half the offered rate, and the 429 count matches the rejected half.
Sixty-four keep-alive connections fill the per-address cap, and the
other sixty-four are refused for the whole window. A real exporter that
honours `Retry-After: 1` still cannot take a slot while those
connections are held. SQLite is not in that refusal: lock-wait p50 stays
0.04ms, and CLI commands stay at a few milliseconds, the same as at
four agents.

One `decision add` that omitted `--decided-by` took 157ms. That single
sample includes the local gh and git lookup. It did not hit the 3s gh
budget on this machine. The other CLI cells pass the flag, so that
lookup is not mixed into their latency.

## CLI processes, and where their time goes

`sdf version` does not open the database. Forty sequential runs: p50
3.71ms, p99 4.33ms. That is process startup. In-process
`store.Open`, one decision insert, and `Close` on an existing WAL file:
p50 0.91ms (994/s) with one goroutine, and p50 8.83ms (2802/s) with 32
goroutines. A `decision add` process at four agents has p50 4.55ms,
which is startup plus a sub-millisecond open, not a lock wait.

The `cli` cell hammers those commands with no server. Every attempt
succeeded. There were no lock errors. Throughput of each command stays
near 170/s while latency climbs, which is the four cores scheduling
processes. `brief` climbs further because it ranks every decision, and
this cell is adding hundreds of them.

| Agents | decision add p50 ms | brief p50 ms | hook stop p50 ms | Each command, count | Lock-wait p50 ms |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 4 | 4.55 | 12.48 | 4.91 | 518 | 0.03 |
| 8 | 8.92 | 24.58 | 10.30 | 537 | 0.03 |
| 16 | 17.80 | 52.09 | 18.18 | 533 | 0.03 |
| 32 | 36.80 | 110.37 | 37.96 | 525 | 0.04 |
| 64 | 83.82 | 209.32 | 82.06 | 529 | 0.04 |
| 128 | 168.80 | 418.83 | 160.74 | 559 | 0.04 |

Under saturated OTLP (`mixed`), the one CLI burst per agent also all
succeeded. At 128 agents, in the mixed cell, the server returned 7775
HTTP 429s while it was near its accepted-export ceiling. Decision-add
p50 was 140ms, brief p50 was 145ms, and hook-stop p50 was 104ms.
Lock-wait p50 was 1.8ms and p99 was 532ms. That wait fits in the 5s
`busy_timeout`. Nothing returned `database is locked`. The 9148 figure
in the saturated table is a different cell (`otlp`, default caps).

## Commit grouping and synchronous

Raw SQL on the production schema, one connection, eight rows per
"export", plus the `records_revision` update. This is not `store.Insert`
and not HTTP. It isolates the commit.

| synchronous | Exports per commit | Commits/s | Rows/s | p50 ms | p99 ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| NORMAL | 1 | 8123 | 64986 | 0.07 | 1.05 |
| NORMAL | 8 | 1807 | 115657 | 0.39 | 6.57 |
| NORMAL | 32 | 558 | 142892 | 1.32 | 11.13 |
| FULL | 1 | 6881 | 55049 | 0.12 | 0.93 |

On this disk, in this run, `FULL` wrote about 15% fewer rows than
`NORMAL` at one export per commit (55049 against 64986). Across disks
that gap is about 15–35%. Grouping 32 exports yields about 2.2× the
rows and far fewer commits. Group commit is not shown to be the limit
on this disk. Issue
[274](https://github.com/paulpham157/sdf/issues/274) says to group
commits only after a measurement shows the per-export fsync is the
bottleneck. The OTLP rows still have no commit-rate or
writer-utilisation counter, and HTTP's about 5.6k accepted exports a
second sits under the about 8.1k raw commits a second.

`NORMAL` is already what the writer sets under WAL. A reader connection
keeps SQLite's default `FULL`. The pool is already one connection.
Raising `MaxOpenConns` cannot add a second SQLite writer. The ledger
stays at `FULL` and was not part of this run.

## Where the time goes

For the workload this was built to represent — many agents, a couple of
exports a second, and the occasional CLI command — the limit that
fired in this run was the per-address connection cap on loopback. That
cap is no longer applied on a loopback bind; see the follow-up. The
database, the fsync, `busy_timeout`, process startup, and the ingest
handler are all inside budget at that pace. Process startup is the
cost of a CLI command (about 4ms), and it does not fail.

For a flood, accepted HTTP exports level off around 4.5k–7k a second
on this guest (one run recorded about 5.6k), using under two cores.
Raw commits on the same schema were about 8.1k a second, and grouping
them raised row throughput about 2.2×. The OTLP rows do not record the
commit rate or writer utilisation inside that HTTP ceiling. Group
commit is not shown to be the limit on this disk.
`busy_timeout` waits show up as lock-probe tail latency under the flood
(p99 hundreds of milliseconds) and do not become `database is locked`
inside a 3s window.

## Options

### (a) One writer, and group commit

CLI commands would talk to a running `sdf serve` on loopback and fall
back to the file when it is down. The server would be the only writer,
and it could group several exports into one transaction, as
[274](https://github.com/paulpham157/sdf/issues/274) describes: return
200 only after commit, refuse with 429 when the queue is full, keep
insert order, and keep `BEGIN IMMEDIATE` for decision and ledger
writes.

Expected gain from this data: little for the stated workload. Paced
CLI commands already finish in about 5–7ms with a 0.04ms lock wait, and
they all succeed while the server is up. Putting them behind the server
would not remove process startup, which is most of that 5ms. Under a
flood, a decision add still commits (p50 140ms at 128 agents in the
mixed cell) without a lock error. Grouping commits is worth about 2.2×
rows on raw SQL here. That matters if something is offering thousands
of exports a second and a later profile shows the commit itself
waiting. Two exports a second times 128 agents is 256, well under the
accepted HTTP rate of this run. The paced CLI p99 is one sample per
agent.

Migration: a loopback protocol, a fallback, and the ordering rules from
issue 274. The file format stays. When serve is down, today's
multi-process writers return.

Single-file UX: unchanged when the fallback is the file. The common
case already runs `sdf serve`.

Read-only and legacy files: unchanged. Readers stay on the WAL file.

Windows and macOS: loopback is the same idea. This run did not measure
them. WAL still has one writer on both.

Dependencies: none. `CGO_ENABLED=0` and modernc stay.

### (b) SQLite tuning

`synchronous=NORMAL` under WAL is already set on the writer, including
a connection the pool opens to replace it. Moving that connection to
`FULL` costs about 15–35% of raw row throughput, depending on the disk.
This guest's single comparison was at the low end. The `NORMAL` gain
is already taken. It remains true that a power loss can drop the last
committed transactions and does not corrupt a WAL database. The ledger
stays `FULL`.

Batching is option (a)'s group commit, measured above at about 2.2×
rows for 32 exports per commit on raw SQL. That is the measured
grouping effect. It is not shown to be the saturated HTTP limit on
this disk.

The pool is one connection on purpose, so the prepared insert and
`NORMAL` belong to that connection. More connections do not create more
SQLite writers. They add `SQLITE_BUSY` between connections the busy
handler then waits out. This matrix produced none of those errors.

Migration: none for the setting that is already on. No change to the
file, to read-only opens, or to the static build.

### (c) Pluggable storage, with Postgres

Postgres (or another server database) allows more than one writer.
This run does not show a need for that on one machine. The local server
is idle at a realistic pace, and the flood's accepted HTTP rate is a
few thousand exports a second. Several
users exporting into one central SDF is a different workload. This
harness does not run it. Issue
[275](https://github.com/paulpham157/sdf/issues/275) is where that
choice belongs.

Expected gain for the local product: none that these numbers support.
Cost: a database process, a schema port, backups that are no longer
"copy the file", and `sdf decision brief` on a machine that cannot
reach the server. A pure-Go driver such as pgx does not need CGO, so
the static build is not what rules this out. What rules it out as the
default is the setup and the loss of a single file.

Read-only and legacy: today's commands open a SQLite file, including a
legacy rollback-journal file, without a server. A Postgres backend does
not serve those files. They would remain a SQLite path or a one-time
import.

Windows and macOS: a server has to be installed and running. The file
path works with the binary alone.

A queue inside the ingest process is the wrong companion. Issue
[277](https://github.com/paulpham157/sdf/issues/277) already says so:
SQLite has one writer, so an internal queue adds no throughput, and a
200 returned before commit loses acknowledged data. If a central SDF
exists later, the durable buffer belongs in front of it (an OpenTelemetry
Collector persistent queue first), not in the local insert path.

### (d) Another embedded engine

libSQL is a fork of SQLite. The project describes it as keeping
SQLite's single-writer limit. It would not remove the one writer, and
the usual bindings are CGO, which this build does not use.

Turso's hosted engine is a separate database, written in Rust, with an
early-preview `BEGIN CONCURRENT` on Turso Cloud. It is not a file
modernc can open, and it is not a zero-setup local store. SQLite's own
`BEGIN CONCURRENT` work is an unmerged branch with page-level conflict
checks. It is not in the SQLite that modernc ships.

DuckDB is built for analytical scans. It has one writer. The usual Go
driver needs CGO. It was not measured. Short OLTP commits from a
receiver are a poor fit for that engine, and nothing in this run
suggests the file should stop being SQLite.

None of these keep the current guarantees together: one file, no
server, `CGO_ENABLED=0`, WAL readers that do not block the writer, and
a read-only open of a file an older sdf wrote.

## Phased plan

1. Keep this harness, and keep the collector as it is. The local default
   stays one SQLite file, WAL, `synchronous=NORMAL`, one writer
   connection, modernc, `CGO_ENABLED=0`.
2. Done for the loopback per-address cap. The re-run of `paced` at 128
   agents is in the follow-up: zero HTTP 429, and the accepted rate
   matched the offered two exports a second on that one run. The total
   connection cap stays 128 (`netlimit.DefaultMaxConns`) on each
   listener. 160 agents on the same run were held at that cap with HTTP
   503, not by raising it. The exemption keys on the bind host:
   `127.0.0.1`, `localhost`, or `::1`. It does not key on the peer
   address. A non-loopback bind keeps the per-address cap, including
   for a peer that is loopback. `--max-conns-per-ip` or
   `SDF_MAX_CONNS_PER_IP` still sets the cap, including on loopback.
   The server takes the peer from `RemoteAddr` (`netlimit.RemoteIP`)
   and does not read `X-Forwarded-For`. When a token is set,
   `netlimit.DefaultMaxConnsPerToken` (64 in-flight authenticated
   requests, overridable with `--max-conns-per-token` or
   `SDF_MAX_CONNS_PER_TOKEN`) still applies. Idle connections do not
   hold a token slot. `otlp` (saturated) was not re-run here. The
   earlier run did not record the commit rate inside those HTTP rows.
3. Done for `sdf serve`, as group commit. The measurement and the
   reason it stayed inside the server are in the next section. CLI
   writers still commit one batch on their own connection. The server
   is not a second writer beside them, and it is not the only writer.
4. Do not route CLI commands through serve for speed. Startup is the
   CLI cost, and the file already absorbs the writes. A loopback writer
   is an option later if a group-commit server must be the only writer.
   It is not the first step.
5. Postgres, or any other server, is an optional backend only if a
   central multi-user SDF is actually chosen under issue 275. It is not
   the local default. A durable queue, if that central service exists,
   sits in front of it, as issue 277 says, and is not added to the
   local insert path.

The recommendation is (b) as it already stands, plus the serve-only
group commit in item 3. The small admission change, which is not a
storage-engine change, is the follow-up above. CLI commands stay on
the file. (c) and (d) do not fix the failure this run recorded, and
they give up the single-file local tool to do it.

## Group commit

Issue 274 asked for one writer inside `sdf serve` that commits several
exports in one transaction, returns 200 only after that commit, and
refuses when the queue is full. The section above left that unscheduled:
on the first disk, raw SQL could already commit about 8.1k single-export
transactions a second, above the HTTP ceiling of that run, so a
per-export fsync had not been shown to be the limit.

The HTTP path still paid a commit per export. Grouping is now on, for
the server only.

The caller redacts and marshals JSON before the queue. Every row in one
commit shares one `received_at`, the clock time the writer starts that
transaction, not the time the export was queued. A value
`encoding/json` rejects, such as a `NaN` attribute that passed the OTLP
decoder, fails that export alone (HTTP 500, gRPC `Internal`) and never
sits in a batch with exports that would commit. One goroutine then
blocks until the first prepared export arrives and takes whatever else
is already queued, up to 128 rows. There is no idle timer. Under
`synchronous=NORMAL` a fixed 1–5 ms wait would add to a paced export
that arrived while the writer was idle, and the paced table below did
not need that wait. The transaction is `BEGIN IMMEDIATE` on the single
writer connection (`SetMaxOpenConns(1)`). Auto-link git checks run before
that transaction, outside the store mutex, once per gathered batch. The
transaction does not start a subprocess. A statement error rolls the
batch back and each export is committed again, in the same order, on
its own, when the statement error is one bad row. That replay uses the
git results already computed and does not call git again. A lock, a full
database, an I/O error, or a database that is read-only, corrupt, out
of memory, or cannot be opened is returned to every caller in the batch
after that one attempt. A commit error is returned the same way. The
response is 200, or a successful Export, only after the caller's commit
returns. A full queue is HTTP 429 `write queue full` with `Retry-After`
and gRPC `RESOURCE_EXHAUSTED` with `RetryInfo`. Shutdown drains the
queue before it returns, and the database is closed after that.

The row cap is 128, which is 16 exports of this harness's 8-record
payload. A probe with a cap of 4096 rows, at 128 mixed agents, moved
`sdf decision add` p50 from 135 ms to 301 ms. Caps of 64, 128, and 256
rows all kept saturated `otlp` near or above 9k exports/s on a
128-agent probe (the one-export baseline on that cell was 5044). The
128-row probe had the lowest decision-add p50 of those three (71 ms)
and about the same export rate as 256 (about 10k/s). The matrix below
is that 128-row cap, one window, not the probes. The cap is soft: the
writer checks how many rows it already holds, then takes the next
export whole, so one export can carry the batch past 128.

Host, both runs: go1.26.11, linux/amd64, 4 CPUs, Intel Xeon, 16003 MiB,
ext4. `bench/concurrency -duration 3s` with scenarios
`otlp`, `otlp-raised`, `paced`, `mixed` and agent counts
4, 8, 16, 32, 64, 128. Before is `origin/main` at `c41b718`. After is
this change, built the same way (`CGO_ENABLED=0`, `-trimpath`,
`-ldflags="-s -w"`). Repeats of this harness move headline rates about
15–25%. CPU per row is server CPU seconds divided by accepted exports
times 8 records. No cell recorded a 5xx, a lock error, or a timeout.

`otlp`, default caps. Exports/s is accepted HTTP exports.

| Agents | Before exports/s | After exports/s | Before µs/row | After µs/row | Before p99 ms | After p99 ms |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 4 | 3923 | 4693 | 51.6 | 42.9 | 5.37 | 4.95 |
| 8 | 3910 | 5444 | 53.3 | 40.3 | 7.60 | 5.38 |
| 16 | 4622 | 6489 | 47.9 | 37.9 | 9.48 | 7.24 |
| 32 | 4634 | 7384 | 54.1 | 36.1 | 13.31 | 10.85 |
| 64 | 4943 | 9109 | 50.6 | 31.5 | 21.49 | 14.01 |
| 128 | 5044 | 10080 | 48.3 | 29.1 | 46.56 | 20.60 |

`otlp-raised`, same payload with the connection caps raised.

| Agents | Before exports/s | After exports/s | Before µs/row | After µs/row | Before p99 ms | After p99 ms |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 4 | 3740 | 4908 | 52.7 | 41.4 | 5.84 | 4.22 |
| 8 | 3913 | 5297 | 52.1 | 41.3 | 7.62 | 5.63 |
| 16 | 4318 | 6188 | 52.2 | 38.8 | 9.90 | 8.02 |
| 32 | 4507 | 7438 | 54.5 | 36.5 | 15.03 | 10.45 |
| 64 | 4870 | 9061 | 50.1 | 31.9 | 35.06 | 14.16 |
| 128 | 5125 | 10204 | 47.3 | 29.3 | 43.19 | 20.26 |

Saturated export rate about doubled at 128 agents, and server CPU per
row fell by about two fifths. The gain is already there at 4 agents.

`paced` is two exports a second per agent. This is export latency.
Accepted/s stays on the offered line (8, 16, 32, 64, 128, 256). The
16-agent before rate of 36.9/s is above that offer; the after rate is
the offer.

| Agents | Before p50 ms | After p50 ms | Before p99 ms | After p99 ms | Before accepted/s | After accepted/s |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 4 | 0.96 | 0.90 | 2.46 | 2.10 | 8.99 | 9.33 |
| 8 | 1.71 | 1.36 | 3.27 | 3.36 | 18.64 | 18.65 |
| 16 | 2.53 | 1.91 | 11.14 | 4.09 | 36.85 | 32.00 |
| 32 | 4.94 | 3.91 | 16.01 | 8.29 | 74.30 | 74.20 |
| 64 | 9.26 | 6.06 | 27.20 | 29.78 | 127.97 | 130.21 |
| 128 | 16.38 | 10.39 | 54.60 | 38.18 | 266.54 | 255.94 |

Low-load p99 did not regress. At 4 agents it moved from 2.46 ms to
2.10 ms. At 8 agents it moved from 3.27 ms to 3.36 ms. The 64-agent
p99 moved from 27.20 ms to 29.78 ms, inside the repeat band, and p50
there fell from 9.26 ms to 6.06 ms. No idle timer was added.

`mixed` runs the flood and one CLI burst per agent. `decision add`
completed every attempt. p50 is the latency of that command, which
includes waiting for the write lock. p99 of a 3s window is a few
samples once the agent count is small (about eight adds at 8 agents).
A second 128-agent window of the same after binary recorded decision-add
p50 70.9 ms and p99 281 ms, against 117.59 ms and 2122.56 ms in this
table, so the tail is not a stable reading at this duration. p50 stays
in the baseline's band: lower at 4, 32, and 128 agents, flat at 16,
+15% at 8, and +34% at 64.

The mixed p99 tail gate is this 128-agent cell. Before, `decision add`
p99 was 545.90 ms. After, the table records 2122.56 ms, and the second
window of the same binary records 281 ms. Both after readings are one
3 second window of about 127 commands, so the worst few samples are the
whole tail. The gate that this change is held to is p50: 135.24 ms
before, 117.59 ms in the table, 70.9 ms on the second window. The p99
column is the observed tail under saturation. It is not a pass or fail
from a single window. The lock probe at the same cell is the other tail:
p50 1.93 ms to 9.32 ms, p99 430.78 ms to 231.65 ms, and fewer probes
finishing (26.12/s to 14.23/s) because the grouped commit holds the
write lock until it ends.

| Agents | Before p50 ms | After p50 ms | Before p99 ms | After p99 ms | Before ok/s | After ok/s |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 4 | 7.80 | 4.81 | 14.77 | 5.41 | 1.33 | 1.33 |
| 8 | 13.13 | 15.11 | 17.39 | 138.82 | 2.67 | 2.66 |
| 16 | 22.51 | 22.36 | 54.92 | 644.00 | 5.33 | 5.33 |
| 32 | 59.89 | 41.59 | 147.14 | 112.61 | 10.65 | 10.66 |
| 64 | 86.69 | 116.04 | 151.73 | 1040.79 | 21.27 | 21.30 |
| 128 | 135.24 | 117.59 | 545.90 | 2122.56 | 42.32 | 42.37 |

The lock probe is a separate `BEGIN IMMEDIATE` that gives up and retries
on its own cadence. Under the wider mixed floods it gets the lock less
often, because the writer stays inside the grouped transaction and a
probe that arrives during that transaction waits for it. At 128 agents
the probe's ok/s moved from 26.12 to 14.23 and its p50 from 1.93 ms to
9.32 ms. Its p99 at that cell moved from 430.78 ms to 231.65 ms. Nothing
returned `database is locked`. That duty cycle is the cost of the higher
export rate. It is not the `decision add` latency in the table above.

| Agents | Before p50 ms | After p50 ms | Before p99 ms | After p99 ms | Before ok/s | After ok/s |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 4 | 0.18 | 0.17 | 33.31 | 33.75 | 45.65 | 45.32 |
| 8 | 1.11 | 1.13 | 53.74 | 104.11 | 41.98 | 37.95 |
| 16 | 1.18 | 3.34 | 60.27 | 432.78 | 38.63 | 21.99 |
| 32 | 1.08 | 8.85 | 130.31 | 331.16 | 36.62 | 10.32 |
| 64 | 0.06 | 34.58 | 530.92 | 534.98 | 29.58 | 8.32 |
| 128 | 1.93 | 9.32 | 430.78 | 231.65 | 26.12 | 14.23 |

`BenchmarkIngest` commits one 32-record logs export through the same
ingest path, `-benchtime=1s -count=3`. Before is the previous
sequential benchmark on `origin/main` (no concurrency sub-benchmark).
After runs 1, 16, and 64 goroutines against the group-commit writer.
Times are ns/op for the three runs.

| Run | 1 | 2 | 3 | Allocs/op |
| --- | ---: | ---: | ---: | ---: |
| Before, sequential | 877564 | 891708 | 864272 | 3490 |
| After, 1 goroutine | 786823 | 786966 | 778634 | 3496 |
| After, 16 goroutines | 433097 | 441255 | 441016 | 3483 |
| After, 64 goroutines | 380696 | 378807 | 373844 | 3480 |

One goroutine is about a tenth faster than the old sequential run.
Sixteen and sixty-four goroutines are the shape the queue is for: each
export's ns/op falls to about half and then about 0.43× the old
sequential time, on four cores.
