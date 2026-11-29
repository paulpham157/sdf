# Storage concurrency

Status: measurement and design. The collector is unchanged. The numbers
below are one run of `bench/concurrency` on 2026-11-29. Repeat the run
before treating a later machine as the same.

The question is what to do when one person runs many coding agents at
once (Claude Code, Codex, OpenCode, Qwen, Grok CLI, and the others),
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
of two exports a second per agent is accepted through 64 agents, with
the server using a few hundredths of a core. At 128 agents, about half
of those posts are HTTP 429 because every local client shares
`127.0.0.1` and the default cap is 64 connections from one address.
SQLite is idle in that cell: the write-lock probe's median wait is
0.04ms, and the server's CPU time is 0.14s across a 3s window. No cell
in the matrix returned `database is locked`, a client timeout, an HTTP
5xx, or a brief that could not read the file.

Saturated ingest, where every agent posts as fast as the server will
take it, levels off near 5,600 exports a second (about 45,000 rows a
second). That ceiling is the single writer plus the per-row insert, not
a per-export fsync. `synchronous=FULL` on the same schema was about 15%
slower than `NORMAL`, which `store.Open` already sets. Grouping 32
exports into one commit raised raw row throughput by about 2.2×, not by
32×.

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
on a keep-alive connection owned by that agent. The bodies are a few
kilobytes (traces 2560, logs 2976, metrics 999) and include prompt text
so the receiver redacts before the insert. Agents rotate traces, logs,
and metrics.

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
| `otlp` | Agents post as fast as they can. Default caps: 128 connections, 64 from one address. |
| `otlp-raised` | The same, with both caps set to 4096, so the cap is not the limit. |
| `cli` | No server. Each agent loops `brief`, `decision add`, and `hook stop` as fast as it can. The processes are the writers. |
| `mixed` | Saturated OTLP, and every agent runs one of each CLI command together at the start. |
| `paced` | One export per agent every 500ms (two a second), plus one of each CLI command during the window. |
| `micro` | No HTTP. Process startup, `store.Insert`, open cost, and raw grouped commits. |

The client waits 20ms after a 429 or 503. The receiver sends
`Retry-After: 1`. A real exporter waits that long. The harness waits
less so a 3s window still records repeated rejects. CLI and HTTP
timeouts are 7s. The store's `busy_timeout` is 5s.

This is one fresh file per cell, not a multi-gigabyte store. A
saturated cell grew to about 60–80MB in 3s. The warm insert below
starts after 10,000 rows and then writes tens of thousands more; it is
not a year of telemetry.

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

The HTTP ceiling (about 5,600 exports/s) sits next to the in-process
insert rate. Decoding and the HTTP stack are not a large extra tax.
Sixteen goroutines on one mutex beat one goroutine, which means a
single caller does not fill the writer by itself: redact and JSON
happen before the lock, and parallel callers overlap that work. The
server already does that. Server CPU stays near 1.4–1.9 cores, which
fits a pipeline with one committing connection and other cores
preparing rows. It does not fit a stall on fsync, which would show
low CPU and multi-millisecond commits.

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
succeeded. At 128 agents, while the server was near its ceiling and
returning 7775 of the 429s above, decision-add p50 was 140ms, brief p50
was 145ms, and hook-stop p50 was 104ms. Lock-wait p50 was 1.8ms and p99
was 532ms. That wait fits in the 5s `busy_timeout`. Nothing returned
`database is locked`.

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

`FULL` is about 15% fewer rows than `NORMAL` at one export per commit.
Grouping 32 exports yields about 2.2× the rows and far fewer commits.
The per-row insert dominates the fsync. Issue
[274](https://github.com/paulpham157/sdf/issues/274) says to group
commits only after a measurement shows the per-export fsync is the
bottleneck. On this disk, it is not.

`NORMAL` is already what the writer sets under WAL. A reader connection
keeps SQLite's default `FULL`. The pool is already one connection.
Raising `MaxOpenConns` cannot add a second SQLite writer. The ledger
stays at `FULL` and was not part of this run.

## Where the time goes

For the workload this was built to represent — many agents, a couple of
exports a second, and the occasional CLI command — the limit that
actually fires is the per-address connection cap on loopback. The
database, the fsync, `busy_timeout`, process startup, and the ingest
handler are all inside budget at that pace. Process startup is the
cost of a CLI command (about 4ms), and it does not fail.

For a flood, the limit is the single writer's insert rate, around
5,000–6,000 commits a second on this guest, using under two cores. The
handler is in that path and is not a separate ceiling. fsync is a
minority of it. `busy_timeout` waits show up as lock-probe tail latency
under the flood (p99 hundreds of milliseconds) and do not become
`database is locked` inside a 3s window.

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
flood, a decision add still commits (p50 140ms at 128 agents) without a
lock error. Grouping commits is worth about 2× rows on raw SQL here,
which matters only if something is offering thousands of exports a
second. Two exports a second times 128 agents is 256, about twenty
times under the measured ceiling.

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
a connection the pool opens to replace it. On this disk, switching that
connection to `FULL` would give back about 15% of raw row throughput.
That gain is already taken. It remains true that a power loss can drop
the last committed transactions and does not corrupt a WAL database.
The ledger stays `FULL`.

Batching is option (a)'s group commit, measured above at about 2.2×
rows for 32 exports per commit, not an order of magnitude.

The pool is one connection on purpose, so the prepared insert and
`NORMAL` belong to that connection. More connections do not create more
SQLite writers. They add `SQLITE_BUSY` between connections the busy
handler then waits out. This matrix produced none of those errors.

Migration: none for the setting that is already on. No change to the
file, to read-only opens, or to the static build.

### (c) Pluggable storage, with Postgres

Postgres (or another server database) allows more than one writer.
This run does not show a need for that on one machine. The local writer
is idle at a realistic pace, and the flood's ceiling is a few thousand
commits a second, which one SQLite writer already delivers. Several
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
2. Change the loopback admission limit, in a later change, and re-run
   `paced` at 128 agents. The target is zero HTTP 429 while the
   accepted rate matches the offered two exports a second. The smallest
   change that matches the failure is to stop applying the per-address
   cap to a loopback listener, or to raise that cap to the connection
   cap for the local receiver. Do not weaken the cap on a non-loopback
   bind. Re-run `otlp` as well: accepted throughput should stay near
   the 5,600/s ceiling, because that ceiling is the writer.
3. Leave group commit unscheduled. Issue 274's condition, a measured
   per-export fsync bottleneck, was not met on this disk. Revisit it
   only if a later profile, on a disk where fsync is expensive, shows
   commit time dominating. If it is implemented, it stays inside
   `sdf serve`, returns 200 only after commit, and does not try to put
   two writers on one SQLite file.
4. Do not route CLI commands through serve for speed. Startup is the
   CLI cost, and the file already absorbs the writes. A loopback writer
   is an option later if a group-commit server must be the only writer.
   It is not the first step.
5. Postgres, or any other server, is an optional backend only if a
   central multi-user SDF is actually chosen under issue 275. It is not
   the local default. A durable queue, if that central service exists,
   sits in front of it, as issue 277 says, and is not added to the
   local insert path.

The recommendation is (b) as it already stands, plus a small admission
change that is not a storage-engine change. (a) is a later, measured,
optional optimization for a flood this workload does not produce. (c)
and (d) do not fix the failure this run recorded, and they give up the
single-file local tool to do it.
