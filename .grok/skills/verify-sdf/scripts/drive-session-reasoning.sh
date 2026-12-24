#!/bin/bash
# Drive one session-reading feature of the built sdf binaries and store the proof outside the repo.
# Requires VERIFY_SDF_BIN and VERIFY_SDF_EVIDENCE; read-sessions-deprecated also VERIFY_SDF_SERVER_BIN;
# base-before also VERIFY_SDF_BASE_BIN (an sdf built at the commit before session reading was always on).
# Every sdf call runs with env -i and a temp HOME, so the reader sees only the hand-written fixtures
# under that HOME, never ~/.grok or ~/.claude. Each serve gets a temp --db and a free loopback port.
set -euo pipefail

feature="${1:-}"
bin="${VERIFY_SDF_BIN:-}"
evidence="${VERIFY_SDF_EVIDENCE:-}"
here=$(cd "$(dirname "$0")" && pwd -P)

if [[ -z "$feature" || -z "$bin" || -z "$evidence" ]]; then
  echo "usage: VERIFY_SDF_BIN=... VERIFY_SDF_EVIDENCE=... $0 <feature>" >&2
  exit 2
fi
[[ -x "$bin" ]] || { echo "not an executable sdf binary: $bin" >&2; exit 2; }
command -v python3 >/dev/null || { echo "python3 is not on PATH" >&2; exit 2; }
command -v curl >/dev/null || { echo "curl is not on PATH" >&2; exit 2; }

case "$feature" in
  serve-reads-sqlite|reasoning-cap|reasoning-utf8|reasoning-whitespace|reasoning-retry|bad-sqlite|ingest-session|reasoning-selective|path-writes-default|reasoning-append) ;;
  read-sessions-deprecated)
    [[ -x "${VERIFY_SDF_SERVER_BIN:-}" ]] || { echo "read-sessions-deprecated needs VERIFY_SDF_SERVER_BIN" >&2; exit 2; } ;;
  base-before)
    [[ -x "${VERIFY_SDF_BASE_BIN:-}" ]] || { echo "base-before needs VERIFY_SDF_BASE_BIN" >&2; exit 2; } ;;
  *) echo "unknown feature: $feature" >&2; exit 2 ;;
esac

out="$evidence/$feature"
mkdir -p "$out"
for f in command.txt stdout.txt stderr.txt exit-code.txt transcript.txt; do : >"$out/$f"; done
rm -f "$out/result.txt"

tmp=$(cd "$(mktemp -d)" && pwd -P)
serve_pid=""
holder_pid=""
daemon_home=""
cleanup() {
  [[ -n "$serve_pid" ]] && kill "$serve_pid" 2>/dev/null || true
  [[ -n "$holder_pid" ]] && kill "$holder_pid" 2>/dev/null || true
  if [[ -n "$daemon_home" ]]; then
    env -i HOME="$daemon_home" PATH="$PATH" "$bin" stop >/dev/null 2>&1 || true
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT
H="$tmp/h"
mkdir -p "$H"

fail() {
  printf '%s\n' "$1" >"$out/result.txt"
  printf 'FAIL: %s\n' "$1" >>"$out/transcript.txt"
  echo "$1" >&2
  exit 1
}

note() { printf '%s\n' "$*" >>"$out/transcript.txt"; }

shown() {
  sed "s#/private$tmp#\$TMP#g; s#$tmp#\$TMP#g"
}

status=0
# run LABEL ENV... -- BIN ARGS...: one recorded call under env -i with HOME=${run_home:-$H}.
run() {
  local label="$1"; shift
  local envs=()
  while [[ "$1" != "--" ]]; do envs+=("$1"); shift; done
  shift
  local exe="$1"; shift
  local line="${envs[*]:+${envs[*]} }$label $*"
  printf '%s\n' "$line" | shown >>"$out/command.txt"
  printf '$ %s\n' "$line" | shown | tee -a "$out/stdout.txt" "$out/transcript.txt" >>"$out/stderr.txt"
  set +e
  env -i HOME="${run_home:-$H}" PATH="$PATH" ${envs[@]+"${envs[@]}"} "$exe" "$@" >"$tmp/stdout" 2>"$tmp/stderr"
  status=$?
  set -e
  shown <"$tmp/stdout" | tee -a "$out/stdout.txt" >>"$out/transcript.txt"
  shown <"$tmp/stderr" | tee -a "$out/stderr.txt" >>"$out/transcript.txt"
  printf '%s\n' "$status" >>"$out/exit-code.txt"
  printf 'exit=%s\n\n' "$status" >>"$out/transcript.txt"
}

ok() { run "$@"; [[ "$status" -eq 0 ]] || fail "$1 exited $status, want 0"; }

free_port() {
  python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()'
}

health() { curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$port/health" || true; }

# start_serve LABEL BIN DB [ENV=V... --] [FLAGS...]: sdf serve on a free loopback port, waits for /health.
# Its stdout and stderr go to $tmp/serve.out and $tmp/serve.err.
start_serve() {
  local label="$1" exe="$2" db="$3"; shift 3
  local envs=()
  if [[ " $* " == *" -- "* ]]; then
    while [[ "$1" != "--" ]]; do envs+=("$1"); shift; done
    shift
  fi
  port=$(free_port)
  local line="${envs[*]:+${envs[*]} }$label serve $* --db $db --port $port"
  printf '%s\n' "$line" | shown >>"$out/command.txt"
  printf '$ %s &\n' "$line" | shown >>"$out/transcript.txt"
  env -i HOME="$H" PATH="$PATH" ${envs[@]+"${envs[@]}"} "$exe" serve "$@" --db "$db" --port "$port" >"$tmp/serve.out" 2>"$tmp/serve.err" &
  serve_pid=$!
  for _ in $(seq 1 100); do
    [[ "$(health)" == 200 ]] && { note "GET /health -> 200"; return 0; }
    kill -0 "$serve_pid" 2>/dev/null || break
    sleep 0.1
  done
  shown <"$tmp/serve.err" >>"$out/transcript.txt"
  fail "$label serve did not answer /health"
}

# stop_serve [NAME]: SIGINT the serve; its output goes to the transcript and, with NAME, to NAME.txt.
stop_serve() {
  kill -INT "$serve_pid"
  set +e; wait "$serve_pid"; local code=$?; set -e
  serve_pid=""
  printf -- '--- serve stdout+stderr\n' >>"$out/transcript.txt"
  cat "$tmp/serve.out" "$tmp/serve.err" | shown >"$tmp/serve.log"
  cat "$tmp/serve.log" >>"$out/transcript.txt"
  [[ -n "${1:-}" ]] && cp "$tmp/serve.log" "$out/$1.txt"
  printf 'serve stopped exit=%s\n\n' "$code" >>"$out/transcript.txt"
  printf '%s\n' "$code" >>"$out/exit-code.txt"
}

fixture() { python3 "$here/drive-session-fixture.py" "$@"; }
secret=$(fixture secret)
grok_dir() { printf '%s/.grok/agent-host/sessions/%s' "$1" "$2"; }

# reasoning DB: every sdf.session.reasoning row: id, session_id, order, dedup_key, byte length, text.
reasoning() {
  python3 - "$1" <<'PY'
import json, os, sqlite3, sys
if not os.path.exists(sys.argv[1]):
    sys.exit(0)
db = sqlite3.connect(sys.argv[1])
for rid, sid, dk, attrs in db.execute(
        "SELECT id, session_id, dedup_key, attributes_json FROM records WHERE name='sdf.session.reasoning' ORDER BY id"):
    a = json.loads(attrs)
    t = a.get("reasoning", "")
    shown = t if len(t) <= 200 else t[:80] + "...<%d bytes>..." % len(t.encode()) + t[-30:]
    print("row=%s session.id=%s attr.session.id=%s order=%s dedup_key=%s bytes=%d reasoning=%s" % (
        rid, sid, a.get("session.id"), a.get("order"), dk, len(t.encode()), json.dumps(shown)))
PY
}

count_reasoning() { reasoning "$1" | grep -c '^row=' || true; }

# utf8_check DB: per reasoning row, the stored byte length, whether the raw attributes_json is valid
# UTF-8, whether the text holds U+FFFD, and the hex of its last 6 bytes. Exit 1 when a row breaks the cap.
utf8_check() {
  python3 - "$1" <<'PY'
import json, sqlite3, sys
db = sqlite3.connect(sys.argv[1])
db.text_factory = bytes
bad = False
for rid, raw in db.execute("SELECT id, attributes_json FROM records WHERE name='sdf.session.reasoning' ORDER BY id"):
    try:
        text = raw.decode("utf-8")
        valid = True
    except UnicodeDecodeError:
        text = raw.decode("utf-8", "replace")
        valid = False
    t = json.loads(text).get("reasoning", "")
    b = t.encode("utf-8", "surrogatepass")
    fffd = "\ufffd" in t
    print("row=%s reasoning_utf8_bytes=%d attributes_json_valid_utf8=%s has_U+FFFD=%s tail_hex=%s ends_with=%s" % (
        rid, len(b), valid, fffd, b[-6:].hex(), json.dumps(t[-6:])))
    bad = bad or len(b) > 16384 or not valid or fffd
sys.exit(1 if bad else 0)
PY
}

# wait_reasoning DB N: wait up to 10s for N reasoning rows.
wait_reasoning() {
  for _ in $(seq 1 100); do
    [[ "$(count_reasoning "$1")" -ge "$2" ]] && return 0
    sleep 0.1
  done
  fail "timed out waiting for $2 sdf.session.reasoning rows, got $(count_reasoning "$1")"
}

# rows DB: every stored records row, decoded, long values shortened.
rows() {
  python3 - "$1" <<'PY'
import json, sqlite3, sys
db = sqlite3.connect(sys.argv[1])
def flat(v, pre):
    if isinstance(v, dict):
        for k in sorted(v):
            yield from flat(v[k], pre + "." + k if pre else k)
    else:
        yield pre, v
for rid, name, body, attrs in db.execute("SELECT id, name, body, attributes_json FROM records ORDER BY id"):
    print("--- row %s %s" % (rid, name))
    if body is not None:
        print("body=%s" % body)
    for k, v in flat(json.loads(attrs or "{}"), ""):
        if isinstance(v, str) and len(v) > 300:
            v = v[:120] + "...<%d bytes>...%s" % (len(v), v[-60:])
        print("%s=%s" % (k, json.dumps(v) if isinstance(v, str) and "\n" in v else v))
PY
}

# table_hash DB: sha256 over every column of every records row.
table_hash() {
  python3 - "$1" <<'PY'
import hashlib, sqlite3, sys
db = sqlite3.connect(sys.argv[1])
h = hashlib.sha256(); n = 0
for row in db.execute("SELECT * FROM records ORDER BY id"):
    h.update(repr(row).encode()); n += 1
print("%d rows sha256=%s" % (n, h.hexdigest()))
PY
}

# path_writes DB: every path_writes row.
path_writes() {
  python3 - "$1" <<'PY'
import sqlite3, sys
db = sqlite3.connect(sys.argv[1])
cur = db.execute("SELECT * FROM path_writes ORDER BY rowid")
cols = [c[0] for c in cur.description]
for row in cur:
    print(" ".join("%s=%s" % (c, v) for c, v in zip(cols, row)))
PY
}

has() { grep -qF -- "$2" "$1" || fail "$3"; }
lacks() { ! grep -qF -- "$2" "$1" || fail "$3"; }
deprecations() { cat "$@" 2>/dev/null | grep -ci 'deprecat' || true; }

FIRST='DRIVE_REASONING_FIRST read the receiver before editing it.'
SECOND='DRIVE_REASONING_SECOND the test covers the empty block.'

# check_three FILE SESSION: two rows for SESSION, order 0 then 1, first then second text, dedup_key set.
check_three() {
  local r="$1" s="$2"
  local n; n=$(grep -c "^row=.* session.id=$s " "$r" || true)
  note "reasoning rows for $s: $n"
  [[ "$n" == 2 ]] || fail "$n reasoning rows for $s, want 2 (three blocks, one empty)"
  sed -n 1p "$r" | grep -qF "order=0" || fail "first row is not order=0"
  sed -n 1p "$r" | grep -qF "$FIRST" || fail "first row is not the first block"
  sed -n 2p "$r" | grep -qF "order=1" || fail "second row is not order=1"
  sed -n 2p "$r" | grep -qF "$SECOND" || fail "second row is not the second block"
  lacks "$r" "dedup_key=None" "a reasoning row has no dedup_key"
  lacks "$r" "DRIVE_ASSISTANT_TEXT" "assistant text block stored as reasoning"
  lacks "$r" "DRIVE_USER_TEXT" "user message stored as reasoning"
}

case "$feature" in
serve-reads-sqlite)
  S=grok-reasoning-drive-1
  db="$tmp/db/telemetry.sqlite"; mkdir -p "$tmp/db"
  fixture three "$(grok_dir "$H" "$S")" "$S"
  note "# fixture: \$HOME/.grok/agent-host/sessions/$S/session.sqlite: 6 cursorDiskKV values (2 not JSON, 1 user message, 3 assistant reasoning blocks, the middle one empty) + meta.json sessionId=$S"
  start_serve sdf "$bin" "$db"
  wait_reasoning "$db" 2
  reasoning "$db" | shown >"$out/reasoning-first-poll.txt"
  check_three "$out/reasoning-first-poll.txt" "$S"
  h1=$(table_hash "$db")
  note "records after the first poll: $h1"
  sleep 5
  h2=$(table_hash "$db")
  note "records after 5s more (two more polls at 2s): $h2"
  [[ "$h1" == "$h2" ]] || fail "a later poll stored new rows"
  stop_serve serve-1
  start_serve sdf "$bin" "$db"
  sleep 3
  stop_serve serve-2
  h3=$(table_hash "$db")
  note "records after a restarted serve read the same file again: $h3"
  [[ "$h1" == "$h3" ]] || fail "a restarted reader stored new rows"
  reasoning "$db" | shown >"$out/reasoning-after-restart.txt"
  rows "$db" | shown >"$out/store-rows.txt"
  note "checks: 2 rows for $S in order 0,1; empty block, non-JSON values, user and assistant text not stored; dedup_key set; no new rows after later polls or a restart"
  ;;

reasoning-cap)
  S=grok-reasoning-drive-long
  db="$tmp/db/telemetry.sqlite"; mkdir -p "$tmp/db"
  fixture long "$(grok_dir "$H" "$S")" "$S"
  note "# fixture: one reasoning block of $(( ${#secret} + 1 + 16384 + 64 )) bytes: <fake sk- token, ${#secret} bytes> + space + 16448 x r"
  start_serve sdf "$bin" "$db"
  wait_reasoning "$db" 1
  stop_serve serve
  reasoning "$db" | shown >"$out/reasoning.txt"
  r="$out/reasoning.txt"
  has "$r" "bytes=16384 " "stored reasoning is not 16384 bytes"
  has "$r" "<REDACTED>" "token not stored as <REDACTED>"
  python3 - "$db" "$secret" <<'PY' || fail "the fake token is in the store file"
import sys
body = open(sys.argv[1], "rb").read()
for ext in ("-wal",):
    try:
        body += open(sys.argv[1] + ext, "rb").read()
    except OSError:
        pass
sys.exit(1 if sys.argv[2].encode() in body else 0)
PY
  note "checks: stored reasoning is 16384 bytes, starts with <REDACTED>, and the token bytes are in neither telemetry.sqlite nor its WAL"
  ;;

reasoning-utf8)
  S=grok-reasoning-drive-utf8
  src="$tmp/sandbox-copy/$S"
  fixture utf8 "$src" "$S"
  fixture utf8 "$(grok_dir "$H" "$S")" "$S"
  note "# fixture: one reasoning block of 16383 x a + U+20AC + TAIL (16391 bytes; byte 16384 falls inside the euro sign), at \$HOME/.grok/agent-host/sessions/$S and at \$TMP/sandbox-copy/$S"
  idb="$tmp/idb/telemetry.sqlite"; mkdir -p "$tmp/idb"
  run sdf -- "$bin" ingest-session --path "$src" --db "$idb"
  reasoning "$idb" | shown >"$out/reasoning-ingest.txt"
  set +e; utf8_check "$idb" >"$out/utf8-ingest.txt"; ic=$?; set -e
  note "ingest-session utf8 check (exit $ic): $(cat "$out/utf8-ingest.txt")"
  db="$tmp/db/telemetry.sqlite"; mkdir -p "$tmp/db"
  start_serve sdf "$bin" "$db"
  wait_reasoning "$db" 1
  stop_serve serve
  reasoning "$db" | shown >"$out/reasoning-serve.txt"
  set +e; utf8_check "$db" >"$out/utf8-serve.txt"; sc=$?; set -e
  note "serve utf8 check (exit $sc): $(cat "$out/utf8-serve.txt")"
  [[ "$status" -eq 0 ]] || fail "ingest-session exited $status"
  [[ "$ic" -eq 0 ]] || fail "ingest-session stored reasoning over 16384 bytes, not valid UTF-8, or with U+FFFD"
  [[ "$sc" -eq 0 ]] || fail "serve stored reasoning over 16384 bytes, not valid UTF-8, or with U+FFFD"
  [[ "$(grep -c '^row=' "$out/utf8-serve.txt")" == 1 ]] || fail "serve did not store one reasoning row"
  [[ "$(grep -c '^row=' "$out/utf8-ingest.txt")" == 1 ]] || fail "ingest-session did not store one reasoning row"
  note "checks: ingest-session and serve each stored one row of at most 16384 bytes, valid UTF-8, no U+FFFD"
  ;;

reasoning-whitespace)
  S=grok-reasoning-drive-space
  db="$tmp/db/telemetry.sqlite"; mkdir -p "$tmp/db"
  fixture whitespace "$(grok_dir "$H" "$S")" "$S"
  note "# fixture: two messages: a reasoning block of only spaces, a tab and a newline, then a real block (DRIVE_REASONING_FIRST)"
  start_serve sdf "$bin" "$db"
  wait_reasoning "$db" 1
  sleep 5
  stop_serve serve
  reasoning "$db" | shown >"$out/reasoning.txt"
  n=$(count_reasoning "$db"); note "reasoning rows for $S after 5s more (two more polls): $n"
  [[ "$n" == 1 ]] || fail "$n reasoning rows, want 1 (the whitespace-only block is skipped)"
  has "$out/reasoning.txt" "$FIRST" "the real block was not stored"
  note "checks: one row, the real block; the whitespace-only block is not stored"
  ;;

reasoning-retry)
  S=grok-reasoning-drive-retry
  db="$tmp/db/telemetry.sqlite"; mkdir -p "$tmp/db"
  start_serve sdf "$bin" "$db"
  python3 - "$db" <<'PY'
import sqlite3, sys
db = sqlite3.connect(sys.argv[1], timeout=10)
db.execute("CREATE TRIGGER drive_refuse_reasoning BEFORE INSERT ON records WHEN NEW.name = 'sdf.session.reasoning' BEGIN SELECT RAISE(ABORT, 'drive refuses reasoning insert'); END")
db.commit()
PY
  note "# trigger drive_refuse_reasoning added to the running serve's store: every sdf.session.reasoning insert aborts"
  fixture three "$(grok_dir "$H" "$S")" "$S"
  note "# fixture: session.sqlite for $S (three blocks, one empty) planted after the trigger"
  sleep 5
  n=$(count_reasoning "$db"); note "reasoning rows while the trigger refuses the insert (5s, two polls): $n"
  [[ "$n" == 0 ]] || fail "$n rows stored while the trigger refused inserts"
  python3 - "$db" <<'PY'
import sqlite3, sys
db = sqlite3.connect(sys.argv[1], timeout=10)
db.execute("DROP TRIGGER drive_refuse_reasoning")
db.commit()
PY
  note "# trigger dropped; the same serve keeps polling"
  for _ in $(seq 1 100); do [[ "$(count_reasoning "$db")" -ge 2 ]] && break; sleep 0.1; done
  n=$(count_reasoning "$db"); note "reasoning rows 10s after the trigger was dropped, same serve process: $n"
  stop_serve serve
  reasoning "$db" | shown >"$out/reasoning.txt"
  refused=$(grep -c 'drive refuses reasoning insert' "$out/serve.txt" || true)
  note "serve log lines naming the refused insert: $refused"
  [[ "$refused" -ge 1 ]] || fail "serve did not log the refused insert"
  [[ "$n" == 2 ]] || fail "$n reasoning rows after the trigger was dropped, want 2 (the cursor moved past the refused rows)"
  check_three "$out/reasoning.txt" "$S"
  note "checks: refused inserts stored nothing and were logged; after the trigger was dropped the same process stored both rows"
  ;;

bad-sqlite)
  S=grok-reasoning-drive-good
  db="$tmp/db/telemetry.sqlite"; mkdir -p "$tmp/db"
  fixture three "$(grok_dir "$H" "$S")" "$S"
  fixture truncated "$(grok_dir "$H" bad-truncated)" bad-truncated
  fixture unknown "$(grok_dir "$H" bad-unknown)" bad-unknown
  python3 "$here/drive-session-fixture.py" locked "$(grok_dir "$H" bad-locked)" bad-locked &
  holder_pid=$!
  disown "$holder_pid"
  for _ in $(seq 1 50); do [[ -f "$(grok_dir "$H" bad-locked)/locked.ready" ]] && break; sleep 0.1; done
  [[ -f "$(grok_dir "$H" bad-locked)/locked.ready" ]] || fail "lock holder did not take the lock"
  note "# fixtures: good session $S (three blocks); bad-truncated (cut to 64 bytes); bad-unknown (only table other); bad-locked (another process holds BEGIN EXCLUSIVE)"
  start_serve sdf "$bin" "$db"
  wait_reasoning "$db" 2
  sleep 5
  code=$(health)
  note "GET /health after 5s more (two more polls): $code"
  [[ "$code" == 200 ]] || fail "receiver stopped answering /health: $code"
  posted=$(curl -s -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' --data-binary '{"resourceLogs":[{"resource":{"attributes":[{"key":"sdf.fixture","value":{"stringValue":"sample"}}]},"scopeLogs":[{"logRecords":[]}]}]}' "http://127.0.0.1:$port/v1/logs")
  note "POST /v1/logs (empty sdf.fixture=sample batch): $posted"
  [[ "$posted" == 200 ]] || fail "receiver did not accept OTLP: $posted"
  stop_serve serve-log
  reasoning "$db" | shown >"$out/reasoning.txt"
  check_three "$out/reasoning.txt" "$S"
  for b in bad-truncated bad-unknown bad-locked; do
    n=$(grep -c "$b/session.sqlite" "$out/serve-log.txt" || true)
    note "serve log lines naming $b/session.sqlite: $n"
    [[ "$n" == 1 ]] || fail "$b logged $n lines, want 1"
    lacks "$out/reasoning.txt" "session.id=$b " "stored reasoning from $b"
  done
  note "checks: each bad file one log line over three polls; good session stored; /health 200 and OTLP accepted after the skips"
  ;;

ingest-session)
  S=grok-reasoning-drive-copied
  src="$tmp/sandbox-copy/$S"
  fixture three "$src" "$S"
  note "# fixture: a copied session folder outside HOME: \$TMP/sandbox-copy/$S (session.sqlite + meta.json)"
  db="$tmp/db/telemetry.sqlite"; mkdir -p "$tmp/db"
  ok sdf -- "$bin" ingest-session --help
  ok sdf -- "$bin" ingest-session --path "$src" --db "$db"
  reasoning "$db" | shown >"$out/reasoning-run-1.txt"
  check_three "$out/reasoning-run-1.txt" "$S"
  h1=$(table_hash "$db"); note "records after run 1: $h1"
  ok sdf -- "$bin" ingest-session --path "$src" --db "$db"
  h2=$(table_hash "$db"); note "records after run 2: $h2"
  [[ "$h1" == "$h2" ]] || fail "the second ingest-session stored new rows"
  reasoning "$db" | shown >"$out/reasoning-run-2.txt"
  note "# the same folder read by sdf serve from \$HOME/.grok/agent-host/sessions, into a second store"
  sdb="$tmp/sdb/telemetry.sqlite"; mkdir -p "$tmp/sdb"
  fixture three "$(grok_dir "$H" "$S")" "$S"
  start_serve sdf "$bin" "$sdb"
  wait_reasoning "$sdb" 2
  stop_serve serve
  reasoning "$sdb" | shown >"$out/reasoning-serve.txt"
  cut -d' ' -f2- "$out/reasoning-run-1.txt" >"$tmp/a"
  cut -d' ' -f2- "$out/reasoning-serve.txt" >"$tmp/b"
  cmp -s "$tmp/a" "$tmp/b" || fail "ingest-session and serve stored different records"
  note "checks: ingest-session stored the same session.id, order, dedup_key and text as serve; run 2 left the records table unchanged"
  ;;

reasoning-selective)
  S=grok-selective-drive-1
  db="$tmp/db/telemetry.sqlite"; mkdir -p "$tmp/db"
  fixture three "$(grok_dir "$H" "$S")" "$S"
  python3 "$here/drive-selective-otlp.py" grok-session "$H" >"$tmp/grok-session.json"
  note "# fixture: session.sqlite for $S, and drive-selective-otlp.py grok-session (same session.id: prompt with a fake token, read_file output, edit payload, passing and failing command)"
  start_serve sdf "$bin" "$db"
  wait_reasoning "$db" 2
  code=$(curl -sS -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' --data-binary @"$tmp/grok-session.json" "http://127.0.0.1:$port/v1/logs")
  note "POST /v1/logs grok-session.json -> $code"
  [[ "$code" == 200 ]] || fail "POST returned $code"
  stop_serve serve
  rows "$db" | shown >"$out/store-rows.txt"
  reasoning "$db" | shown >"$out/reasoning.txt"
  r="$out/store-rows.txt"
  check_three "$out/reasoning.txt" "$S"
  has "$r" "Read notes.txt, edit main.go, then run the two shell commands." "prompt dropped"
  lacks "$r" "READ_FILE_OUTPUT_MARKER" "read_file output kept"
  lacks "$r" "OLD_STRING_PAYLOAD_MARKER" "edit old_string kept"
  lacks "$r" "NEW_STRING_PAYLOAD_MARKER" "edit new_string kept"
  lacks "$r" "PASS_OUTPUT_MARKER" "passing command output kept"
  has "$r" "FAIL_OUTPUT_TAIL_MARKER" "failing command tail dropped"
  lacks "$r" "$secret" "secret-shaped token stored"
  has "$r" "Use key <REDACTED> for the API." "prompt token not stored as <REDACTED>"
  note "checks: reasoning kept on $S; on the same session read_file output, edit payload and passing output dropped; prompt kept with <REDACTED>"
  ;;

path-writes-default)
  db="$tmp/db/telemetry.sqlite"; mkdir -p "$tmp/db"
  claude="$H/.claude/projects/-tmp-proj/session-claude-drive.jsonl"
  grok="$H/.grok/agent-host/projects/tmp-proj/agent-transcripts/session-grok-drive/session-grok-drive.jsonl"
  mkdir -p "$(dirname "$claude")" "$(dirname "$grok")"
  printf '%s\n' '{"type":"assistant","sessionId":"session-claude-drive","timestamp":"2026-12-24T14:59:00Z","message":{"role":"assistant","content":[{"type":"text","text":"DRIVE_CLAUDE_TEXT must not be stored"},{"type":"tool_use","name":"Write","input":{"file_path":"claude-written.go","content":"DRIVE_CLAUDE_CONTENT must not be stored"}}]}}' >"$claude"
  printf '%s\n' '{"role":"assistant","timestamp":"2026-12-24T15:00:00Z","message":{"content":[{"type":"tool_use","name":"search_replace","input":{"path":"grok-written.go","old_string":"DRIVE_GROK_OLD must not be stored","new_string":"x"}},{"type":"tool_result","content":"DRIVE_GROK_OUTPUT must not be stored"}]}}' >"$grok"
  cp "$claude" "$out/fixture-claude.jsonl"; cp "$grok" "$out/fixture-grok.jsonl"
  note "# fixtures: \$HOME/.claude/projects/-tmp-proj/session-claude-drive.jsonl (Write claude-written.go) and \$HOME/.grok/agent-host/projects/tmp-proj/agent-transcripts/session-grok-drive/session-grok-drive.jsonl (search_replace grok-written.go)"
  start_serve sdf "$bin" "$db"
  for _ in $(seq 1 100); do
    [[ "$(path_writes "$db" | grep -c 'written.go' || true)" -ge 2 ]] && break
    sleep 0.1
  done
  stop_serve serve
  path_writes "$db" | shown >"$out/path-writes.txt"
  r="$out/path-writes.txt"
  grep -q 'agent=claude-code session_id=session-claude-drive .*path=claude-written.go' "$r" || fail "no path_writes row for the Claude Code Write"
  grep -q 'agent=grok session_id=session-grok-drive .*path=grok-written.go' "$r" || fail "no path_writes row for the Grok search_replace"
  python3 - "$db" <<'PY' || fail "transcript text reached the store"
import sys
body = b"".join(open(p, "rb").read() for p in (sys.argv[1], sys.argv[1] + "-wal") if __import__("os").path.exists(p))
sys.exit(1 if b"must not be stored" in body else 0)
PY
  note "checks: with no option, one path_writes row per transcript write; no transcript text in telemetry.sqlite or its WAL"
  ;;

read-sessions-deprecated)
  S=grok-reasoning-drive-dep
  fixture three "$(grok_dir "$H" "$S")" "$S"
  note "# fixture: session.sqlite for $S (three blocks); each case uses a fresh store"

  note "## case flag: sdf serve --read-sessions=0"
  db="$tmp/flag/telemetry.sqlite"; mkdir -p "$tmp/flag"
  start_serve sdf "$bin" "$db" --read-sessions=0
  wait_reasoning "$db" 2
  stop_serve serve-flag
  n=$(deprecations "$out/serve-flag.txt"); note "deprecation lines: $n"
  [[ "$n" == 1 ]] || fail "--read-sessions=0 printed $n deprecation lines, want 1"
  reasoning "$db" | shown >"$out/reasoning-flag.txt"

  note "## case env: SDF_READ_SESSIONS=0 sdf serve"
  db="$tmp/env/telemetry.sqlite"; mkdir -p "$tmp/env"
  start_serve sdf "$bin" "$db" SDF_READ_SESSIONS=0 --
  wait_reasoning "$db" 2
  stop_serve serve-env
  n=$(deprecations "$out/serve-env.txt"); note "deprecation lines: $n"
  [[ "$n" == 1 ]] || fail "SDF_READ_SESSIONS=0 printed $n deprecation lines, want 1"
  reasoning "$db" | shown >"$out/reasoning-env.txt"

  note "## case serve.json: \"read_sessions\": false, then sdf start (sdf serve does not read serve.json)"
  db="$tmp/json/telemetry.sqlite"; mkdir -p "$tmp/json" "$H/.sdf/config"
  printf '{\n  "host": "127.0.0.1",\n  "read_sessions": false,\n  "db": "%s"\n}\n' "$db" >"$H/.sdf/config/serve.json"
  chmod 600 "$H/.sdf/config/serve.json"
  shown <"$H/.sdf/config/serve.json" >"$out/serve.json"
  port=$(free_port)
  daemon_home="$H"
  ok sdf -- "$bin" start --port "$port"
  cp "$tmp/stdout" "$tmp/start.out"; cp "$tmp/stderr" "$tmp/start.err"
  wait_reasoning "$db" 2
  code=$(health); note "GET /health on the daemon -> $code"
  [[ "$code" == 200 ]] || fail "daemon /health $code"
  ok sdf -- "$bin" stop
  daemon_home=""
  for f in sdf.log sdf-error.log; do
    [[ -f "$H/.sdf/log/$f" ]] && shown <"$H/.sdf/log/$f" >"$out/daemon-$f"
  done
  n=$(deprecations "$tmp/start.out" "$tmp/start.err" "$H/.sdf/log/sdf.log" "$H/.sdf/log/sdf-error.log")
  note "deprecation lines in sdf start output + daemon logs: $n"
  [[ "$n" == 1 ]] || fail "serve.json read_sessions=false printed $n deprecation lines, want 1"
  reasoning "$db" | shown >"$out/reasoning-serve-json.txt"

  note "## case sdf-server --read-sessions=0"
  db="$tmp/srv/telemetry.sqlite"; mkdir -p "$tmp/srv"
  port=$(free_port); gport=$(free_port)
  line="sdf-server --read-sessions=0 --db $db --port $port --grpc-port $gport --no-ui"
  printf '%s\n' "$line" | shown >>"$out/command.txt"
  printf '$ %s &\n' "$line" | shown >>"$out/transcript.txt"
  env -i HOME="$H" PATH="$PATH" "$VERIFY_SDF_SERVER_BIN" --read-sessions=0 --db "$db" --port "$port" --grpc-port "$gport" --no-ui >"$tmp/serve.out" 2>"$tmp/serve.err" &
  serve_pid=$!
  for _ in $(seq 1 100); do [[ "$(health)" == 200 ]] && break; sleep 0.1; done
  [[ "$(health)" == 200 ]] || fail "sdf-server did not answer /health"
  wait_reasoning "$db" 2
  stop_serve sdf-server
  n=$(deprecations "$out/sdf-server.txt"); note "deprecation lines: $n"
  [[ "$n" == 1 ]] || fail "sdf-server --read-sessions=0 printed $n deprecation lines, want 1"
  has "$out/sdf-server.txt" "sdf-server: --read-sessions" "sdf-server deprecation line is not prefixed sdf-server:"
  reasoning "$db" | shown >"$out/reasoning-sdf-server.txt"
  [[ "$(count_reasoning "$db")" == 2 ]] || fail "sdf-server stored $(count_reasoning "$db") reasoning rows, want 2"

  note "## help text"
  ok sdf -- "$bin" serve --help
  cp "$tmp/stdout" "$out/serve-help.txt"
  ! grep -qi 'read.sessions' "$out/serve-help.txt" || fail "sdf serve --help lists read-sessions"
  ok sdf -- "$bin" start --help
  ! grep -qi 'read.sessions' "$tmp/stdout" || fail "sdf start --help lists read-sessions"
  ok sdf-server -- "$VERIFY_SDF_SERVER_BIN" --help
  ! grep -qi 'read.sessions' "$tmp/stdout" || fail "sdf-server --help lists read-sessions"
  note "checks: each deprecated setting started the server, printed one deprecation line, and 2 reasoning rows were stored; no help text lists read-sessions"
  ;;

reasoning-append)
  M=grok-reasoning-drive-main
  W=grok-reasoning-drive-wal
  THIRD='DRIVE_REASONING_THIRD written while sdf serve runs.'
  db="$tmp/db/telemetry.sqlite"; mkdir -p "$tmp/db"
  fixture three "$(grok_dir "$H" "$M")" "$M"
  python3 "$here/drive-session-fixture.py" wal-hold "$(grok_dir "$H" "$W")" "$W" &
  holder_pid=$!
  disown "$holder_pid"
  for _ in $(seq 1 50); do [[ -f "$(grok_dir "$H" "$W")/wal.ready" ]] && break; sleep 0.1; done
  [[ -f "$(grok_dir "$H" "$W")/wal.ready" ]] || fail "WAL holder did not start"
  note "# fixtures: $M (three blocks, rollback journal); $W (three blocks, WAL mode, another process holds it open so the WAL is not checkpointed)"
  stats() {
    for s in "$M" "$W"; do
      for f in session.sqlite session.sqlite-wal; do
        p="$(grok_dir "$H" "$s")/$f"
        [[ -f "$p" ]] && python3 -c 'import os,sys; st=os.stat(sys.argv[1]); print("%s size=%d mtime_ns=%d" % (sys.argv[2], st.st_size, st.st_mtime_ns))' "$p" "$s/$f"
      done
    done
  }
  start_serve sdf "$bin" "$db"
  wait_reasoning "$db" 4
  sleep 5
  h1=$(table_hash "$db"); note "records after the first poll and 5s more (two unchanged polls): $h1"
  [[ "$(count_reasoning "$db")" == 4 ]] || fail "unchanged files stored new rows"
  stats >"$out/stat-before.txt"
  fixture append "$(grok_dir "$H" "$M")" "$M"
  note "# appended DRIVE_REASONING_THIRD to $M/session.sqlite while serve runs"
  wait_reasoning "$db" 5
  reasoning "$db" | shown >"$out/reasoning-after-main-append.txt"
  grep -q "session.id=$M order=2 .*$THIRD" "$out/reasoning-after-main-append.txt" || fail "main-file append not stored as $M order=2"
  touch "$(grok_dir "$H" "$W")/wal.go"
  for _ in $(seq 1 50); do [[ -f "$(grok_dir "$H" "$W")/wal.done" ]] && break; sleep 0.1; done
  [[ -f "$(grok_dir "$H" "$W")/wal.done" ]] || fail "WAL holder did not write the block"
  note "# appended DRIVE_REASONING_THIRD to $W through its open WAL connection while serve runs"
  wait_reasoning "$db" 6
  stats >"$out/stat-after.txt"
  w1=$(grep "^$W/session.sqlite " "$out/stat-before.txt"); w2=$(grep "^$W/session.sqlite " "$out/stat-after.txt")
  note "WAL session main file before: $w1"
  note "WAL session main file after:  $w2"
  [[ "$w1" == "$w2" ]] || fail "the WAL write changed $W/session.sqlite; the case does not isolate the -wal file"
  sleep 5
  [[ "$(count_reasoning "$db")" == 6 ]] || fail "later unchanged polls stored new rows"
  stop_serve serve
  reasoning "$db" | shown >"$out/reasoning.txt"
  grep -q "session.id=$W order=2 .*$THIRD" "$out/reasoning.txt" || fail "WAL append not stored as $W order=2"
  note "checks: two unchanged polls stored nothing; a write to session.sqlite and a write only to session.sqlite-wal were each stored as order=2 on a later poll of the same serve; no rows after"
  ;;

base-before)
  S=grok-reasoning-drive-1
  fixture three "$(grok_dir "$H" "$S")" "$S"
  run sdf-base -- "$VERIFY_SDF_BASE_BIN" serve --help
  cp "$tmp/stdout" "$out/before-serve-help.txt"
  run sdf-base -- "$VERIFY_SDF_BASE_BIN" ingest-session --path "$(grok_dir "$H" "$S")"
  { printf 'exit=%s\n' "$status"; cat "$tmp/stdout" "$tmp/stderr"; } | shown >"$out/before-ingest-session.txt"
  db="$tmp/db/telemetry.sqlite"; mkdir -p "$tmp/db"
  start_serve sdf-base "$VERIFY_SDF_BASE_BIN" "$db"
  sleep 3
  stop_serve before-serve-log
  n=$(count_reasoning "$db")
  { echo "sdf.session.reasoning rows after 3s of base sdf serve with the same three-block fixture: $n"; reasoning "$db"; } | shown >"$out/before-serve-reasoning.txt"
  note "base: reasoning rows $n"
  ;;
esac

printf 'pass\n' >"$out/result.txt"
note "result: pass"
