#!/bin/bash
# Drive one session-cursor feature of the built sdf binaries and print the transcript on stdout.
# Requires VERIFY_SDF_BIN and VERIFY_SDF_EVIDENCE; server-bookmark also VERIFY_SDF_SERVER_BIN;
# cursor-schema uses VERIFY_SDF_BASE_BIN when set (a base sdf that writes the store before head opens it).
# Every sdf call runs with env -i and a temp HOME, so the reader sees only the hand-written fixtures
# under that HOME, never ~/.grok or ~/.claude. Each serve gets a temp --db and a free loopback port.
# Reads use sqlite3 -readonly.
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
for c in python3 curl sqlite3; do
  command -v "$c" >/dev/null || { echo "$c is not on PATH" >&2; exit 2; }
done

case "$feature" in
  serve-bookmark|restart-skips|import-sessions|cursor-schema|import-help|grok-clock|locked-retry|order) ;;
  server-bookmark)
    [[ -x "${VERIFY_SDF_SERVER_BIN:-}" ]] || { echo "server-bookmark needs VERIFY_SDF_SERVER_BIN" >&2; exit 2; } ;;
  *) echo "unknown feature: $feature" >&2; exit 2 ;;
esac

out="$evidence/$feature"
mkdir -p "$out"
: >"$out/transcript.txt"
rm -f "$out/result.txt"

tmp=$(cd "$(mktemp -d)" && pwd -P)
serve_pid=""
holder_pid=""
cleanup() {
  [[ -n "$serve_pid" ]] && kill "$serve_pid" 2>/dev/null || true
  [[ -n "$holder_pid" ]] && kill "$holder_pid" 2>/dev/null || true
  chmod -R u+rwX "$tmp" 2>/dev/null || true
  rm -rf "$tmp"
}
trap cleanup EXIT
H="$tmp/h"
mkdir -p "$H" "$tmp/db"
db="$tmp/db/telemetry.sqlite"

shown() { sed "s#/private$tmp#\$TMP#g; s#$tmp#\$TMP#g"; }
note() { printf '%s\n' "$*" | shown | tee -a "$out/transcript.txt"; }
fail() {
  printf '%s\n' "$1" >"$out/result.txt"
  note "FAIL: $1"
  exit 1
}
pass() {
  echo pass >"$out/result.txt"
  note "result: pass"
}

status=0
# run ARGS...: one recorded sdf call under env -i with HOME=$H.
run() {
  note "\$ sdf $*"
  set +e
  env -i HOME="$H" PATH="$PATH" "$bin" "$@" >"$tmp/stdout" 2>"$tmp/stderr"
  status=$?
  set -e
  cat "$tmp/stdout" "$tmp/stderr" | shown | tee -a "$out/transcript.txt"
  note "exit=$status"
}

free_port() {
  python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()'
}

# start LABEL: sdf serve (or sdf-server --no-ui for server-bookmark) on $db and a free port; waits for /health.
start() {
  port=$(free_port)
  local argv
  if [[ "$feature" == server-bookmark ]]; then
    argv=("$VERIFY_SDF_SERVER_BIN" --no-ui --port "$port" --grpc-port "$(free_port)" --db "$db")
    note "\$ sdf-server --no-ui --port $port --grpc-port N --db $db &   # $1"
  else
    argv=("$bin" serve --port "$port" --db "$db")
    note "\$ sdf serve --port $port --db $db &   # $1"
  fi
  env -i HOME="$H" PATH="$PATH" "${argv[@]}" >"$tmp/serve.log" 2>&1 &
  serve_pid=$!
  for _ in $(seq 1 100); do
    if [[ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$port/health" || true)" == 200 ]]; then
      note "GET /health -> 200"
      return 0
    fi
    kill -0 "$serve_pid" 2>/dev/null || break
    sleep 0.1
  done
  shown <"$tmp/serve.log" | tee -a "$out/transcript.txt"
  fail "$1 did not answer /health"
}

# stop: SIGINT the server and print its log.
stop() {
  kill -INT "$serve_pid"
  set +e; wait "$serve_pid"; local code=$?; set -e
  serve_pid=""
  note "--- server log"
  shown <"$tmp/serve.log" | tee -a "$out/transcript.txt"
  cp "$tmp/serve.log" "$tmp/last-serve.log"
  note "server stopped exit=$code"
}

q() { sqlite3 -readonly "$db" "$1" 2>&1; }
has_table() { [[ "$(q "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='$1'")" == 1 ]]; }
pw() { has_table path_writes && q "SELECT COUNT(*) FROM path_writes" || echo 0; }
rs() { q "SELECT COUNT(*) FROM records WHERE name='sdf.session.reasoning'"; }
cursors() {
  if has_table session_cursors; then
    q "SELECT path, size, offset, rowid, \"order\", has_wal FROM session_cursors ORDER BY path" | shown
  else
    echo "(no session_cursors table)"
  fi
}
counts() {
  note "counts $1: path_writes=$(pw) sdf.session.reasoning=$(rs) session_cursors=$(has_table session_cursors && q 'SELECT COUNT(*) FROM session_cursors' || echo none)"
}
show_rows() {
  note "--- path_writes rows"
  has_table path_writes && q "SELECT agent, session_id, path FROM path_writes ORDER BY rowid" | shown | tee -a "$out/transcript.txt"
  note "--- sdf.session.reasoning rows (session.id, order)"
  q "SELECT session_id, json_extract(attributes_json,'\$.order') FROM records WHERE name='sdf.session.reasoning' ORDER BY id" | tee -a "$out/transcript.txt"
  note "--- session_cursors rows (path|size|offset|rowid|order|has_wal)"
  cursors | tee -a "$out/transcript.txt"
}

# wait_counts PW RS: up to 10 s for path_writes >= PW and reasoning >= RS.
wait_counts() {
  for _ in $(seq 1 100); do
    [[ "$(pw)" -ge "$1" && "$(rs)" -ge "$2" ]] && return 0
    sleep 0.1
  done
  return 1
}

fixture() { python3 "$here/drive-session-fixture.py" "$@" >/dev/null; }
claude="$H/.claude/projects/-tmp-proj/session-claude-cursor.jsonl"
grok_dir() { printf '%s/.grok/agent-host/sessions/%s' "$H" "$1"; }
claude_write() {
  printf '{"type":"assistant","sessionId":"session-claude-cursor","timestamp":"2026-12-24T15:0%s:00Z","message":{"role":"assistant","content":[{"type":"tool_use","name":"Write","input":{"file_path":"%s","content":"x"}}]}}\n' "$2" "$1" >>"$claude"
}
plant_history() {
  mkdir -p "$(dirname "$claude")"
  claude_write history-one.go 0
  claude_write history-two.go 1
  fixture three "$(grok_dir grok-cursor-1)" grok-cursor-1
  note "# history planted before any sdf process: \$HOME/.claude/projects/-tmp-proj/session-claude-cursor.jsonl (2 Write lines: history-one.go, history-two.go)"
  note "# and \$HOME/.grok/agent-host/sessions/grok-cursor-1/session.sqlite (3 reasoning blocks, one empty: 2 storable)"
}

bookmark_and_append() {
  plant_history
  start "first start"
  sleep 5
  counts "5 s after first start (two polls)"
  show_rows
  [[ "$(pw)" == 0 ]] || fail "startup stored $(pw) historical path_writes, want 0"
  [[ "$(rs)" == 0 ]] || fail "startup stored $(rs) historical reasoning rows, want 0"
  claude_write appended-live.go 2
  fixture append "$(grok_dir grok-cursor-1)" grok-cursor-1
  note "# appended one Write line (appended-live.go) to the .jsonl and one reasoning block to grok-cursor-1/session.sqlite"
  wait_counts 1 1 || true
  sleep 3
  counts "after append and the next poll"
  show_rows
  [[ "$(pw)" == 1 ]] || fail "after append path_writes=$(pw), want 1"
  [[ "$(rs)" == 1 ]] || fail "after append reasoning=$(rs), want 1"
  q "SELECT path FROM path_writes" | grep -qx appended-live.go || fail "the appended write is not the stored row"
  q "SELECT session_id FROM records WHERE name='sdf.session.reasoning'" | grep -qx grok-cursor-1 || fail "the appended block is not the stored row"
  note "observation: the appended block is the third storable block of grok-cursor-1, stored with order=$(q "SELECT json_extract(attributes_json,'\$.order') FROM records WHERE name='sdf.session.reasoning'")"
}

case "$feature" in
serve-bookmark|server-bookmark)
  bookmark_and_append
  stop
  note "# observation, not a check: import the history into the same store after the live append"
  run import-sessions --db "$db"
  counts "after import-sessions on the live store"
  note "--- sdf.session.reasoning rows (session.id, order, text start)"
  q "SELECT session_id, json_extract(attributes_json,'\$.order'), replace(substr(json_extract(attributes_json,'\$.reasoning'),1,40),char(10),' ') FROM records WHERE name='sdf.session.reasoning' ORDER BY id" \
    | tee -a "$out/transcript.txt"
  pass
  ;;

restart-skips)
  bookmark_and_append
  fixture three "$(grok_dir grok-cursor-2)" grok-cursor-2
  note "# planted a second session grok-cursor-2 while serve runs (read from the start: 2 rows)"
  wait_counts 1 3 || fail "grok-cursor-2 planted after start was not read from the start"
  sleep 3
  counts "before stop"
  stop
  cursors >"$tmp/cursors-before"
  note "--- session_cursors after stop"; tee -a "$out/transcript.txt" <"$tmp/cursors-before"
  s1="$(grok_dir grok-cursor-1)/session.sqlite"
  s2="$(grok_dir grok-cursor-2)"
  fixture append "$s2" grok-cursor-2
  note "# while stopped: appended one reasoning block to grok-cursor-2/session.sqlite (changed)"
  chmod 000 "$claude" "$s1"
  note "# while stopped: chmod 000 on the unchanged .jsonl and grok-cursor-1/session.sqlite (size and mtime kept)"
  note "# a reader that re-opens either file logs an error; one that trusts its saved cursor does not"
  start "restart on the same --db and HOME"
  wait_counts 1 4 || true
  sleep 5
  counts "5 s after restart"
  show_rows
  cursors >"$tmp/cursors-after"
  stop
  [[ "$(pw)" == 1 ]] || fail "restart stored path_writes=$(pw), want 1 (no re-read of the .jsonl)"
  [[ "$(rs)" == 4 ]] || fail "restart left reasoning=$(rs), want 4 (only the grok-cursor-2 block appended while stopped is new)"
  [[ "$(q "SELECT COUNT(*) FROM records WHERE name='sdf.session.reasoning' AND session_id='grok-cursor-2' AND json_extract(attributes_json,'\$.reasoning') LIKE '%DRIVE_REASONING_THIRD%'")" == 1 ]] \
    || fail "the block appended while stopped was not stored from the saved cursor"
  if grep -Ei 'denied|skip|session files' "$tmp/last-serve.log" >/dev/null; then
    fail "restart log names a session file: $(grep -Ei 'denied|skip|session files' "$tmp/last-serve.log" | head -1 | shown)"
  fi
  note "restart log has no 'denied', 'skip' or 'session files' line: the unreadable unchanged files were not opened"
  note "--- diff of session_cursors before stop and after restart"
  diff "$tmp/cursors-before" "$tmp/cursors-after" | tee -a "$out/transcript.txt" || true
  for f in "$claude" "$s1"; do
    p=$(printf '%s' "$f" | shown)
    grep -F "$p|" "$tmp/cursors-before" >"$tmp/a" || true
    grep -F "$p|" "$tmp/cursors-after" >"$tmp/b" || true
    [[ -s "$tmp/a" ]] && cmp -s "$tmp/a" "$tmp/b" || fail "cursor row for $p changed or is missing"
  done
  note "cursor rows for the unchanged .jsonl and grok-cursor-1 are identical before and after the restart"
  note "# control: touch grok-cursor-1/session.sqlite (still mode 000) so its mtime changes, then start again"
  touch -m "$s1"
  start "control start after mtime change"
  sleep 5
  stop
  grep -Ei 'grok-cursor-1' "$tmp/last-serve.log" >/dev/null \
    || fail "control: a changed unreadable session.sqlite produced no log line, so the probe proves nothing"
  note "control: the changed unreadable file is opened and logged, so the quiet restart above did not open the unchanged ones"
  chmod 600 "$claude" "$s1"
  pass
  ;;

import-sessions)
  plant_history
  run import-sessions --db "$db"
  [[ "$status" == 0 ]] || fail "first import exited $status"
  counts "after the first import"
  show_rows
  [[ "$(pw)" == 2 ]] || fail "first import path_writes=$(pw), want 2"
  [[ "$(rs)" == 2 ]] || fail "first import reasoning=$(rs), want 2"
  [[ "$(q 'SELECT COUNT(*) FROM session_cursors')" == 2 ]] || fail "first import left no cursor per file"
  h1=$(q "SELECT * FROM records ORDER BY id" | shasum -a 256 | cut -c1-16)
  p1=$(q "SELECT * FROM path_writes ORDER BY rowid" | shasum -a 256 | cut -c1-16)
  c1=$(cursors)
  note "records sha256=$h1 path_writes sha256=$p1"
  run import-sessions --db "$db"
  [[ "$status" == 0 ]] || fail "second import exited $status"
  counts "after the second import"
  h2=$(q "SELECT * FROM records ORDER BY id" | shasum -a 256 | cut -c1-16)
  p2=$(q "SELECT * FROM path_writes ORDER BY rowid" | shasum -a 256 | cut -c1-16)
  note "records sha256=$h2 path_writes sha256=$p2"
  [[ "$h1" == "$h2" && "$p1" == "$p2" ]] || fail "second import changed the stored rows"
  [[ "$c1" == "$(cursors)" ]] || fail "second import moved the cursors"
  note "second import: same counts, same row hashes, same cursor rows"
  start "serve after import"
  sleep 5
  counts "5 s after serve on the imported store"
  stop
  [[ "$(pw)" == 2 && "$(rs)" == 2 ]] || fail "serve after import re-read imported history"
  pass
  ;;

cursor-schema)
  plant_history
  if [[ -x "${VERIFY_SDF_BASE_BIN:-}" ]]; then
    note "# a base sdf writes the store first, so the head migration runs on an existing file"
    mkdir -p "$tmp/empty"
    bport=$(free_port)
    note "\$ HOME=\$TMP/empty sdf-base serve --port $bport --db $db &   (creates the base schema, then SIGINT)"
    env -i HOME="$tmp/empty" PATH="$PATH" "$VERIFY_SDF_BASE_BIN" serve --port "$bport" --db "$db" >/dev/null 2>&1 &
    serve_pid=$!
    for _ in $(seq 1 100); do
      [[ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$bport/health" || true)" == 200 ]] && break
      sleep 0.1
    done
    kill -INT "$serve_pid"; wait "$serve_pid" || true; serve_pid=""
    q ".schema" | grep -v '^$' >"$tmp/schema-base" || fail "the base serve left no schema"
    note "base tables: $(q "SELECT group_concat(name, ' ') FROM (SELECT name FROM sqlite_master WHERE type='table' ORDER BY name)")"
  fi
  start "first start"
  sleep 3
  stop
  note "\$ sqlite3 -readonly \$DB '.schema session_cursors'"
  q ".schema session_cursors" | tee "$tmp/schema-1" | tee -a "$out/transcript.txt"
  note "\$ sqlite3 -readonly \$DB 'PRAGMA table_info(session_cursors)'"
  q "PRAGMA table_info(session_cursors)" | tee -a "$out/transcript.txt"
  has_table session_cursors || fail "no session_cursors table after the first start"
  q ".schema" | grep -v '^$' >"$tmp/schema-all-1"
  start "second start on the same --db"
  sleep 3
  stop
  q ".schema session_cursors" >"$tmp/schema-2"
  q ".schema" | grep -v '^$' >"$tmp/schema-all-2"
  note "--- diff of .schema session_cursors after the first and second start"
  diff "$tmp/schema-1" "$tmp/schema-2" | tee -a "$out/transcript.txt" || fail "second start changed session_cursors"
  diff "$tmp/schema-all-1" "$tmp/schema-all-2" >/dev/null || fail "second start changed the store schema"
  note "second start: .schema session_cursors and the whole .schema are byte-identical"
  if [[ -f "$tmp/schema-base" ]]; then
    note "--- diff of the whole .schema: base-written file vs after head started on it (additive: only lines added)"
    diff "$tmp/schema-base" "$tmp/schema-all-1" | tee -a "$out/transcript.txt" || true
    if diff "$tmp/schema-base" "$tmp/schema-all-1" | grep -q '^<'; then
      fail "head changed or dropped a base schema line"
    fi
    note "every base schema line is kept; head only adds lines"
  fi
  pass
  ;;

import-help)
  run import-sessions --help
  [[ "$status" == 0 ]] || fail "import-sessions --help exited $status"
  cp "$tmp/stdout" "$tmp/help-flag"
  run help import-sessions
  [[ "$status" == 0 ]] || fail "help import-sessions exited $status"
  cp "$tmp/stdout" "$tmp/help-cmd"
  cmp -s "$tmp/help-flag" "$tmp/help-cmd" || fail "sdf import-sessions --help and sdf help import-sessions differ"
  note "sdf import-sessions --help and sdf help import-sessions print the same bytes ($(wc -c <"$tmp/help-flag" | tr -d ' ') bytes)"
  run --help
  grep -q 'import-sessions' "$tmp/stdout" || fail "sdf --help does not list import-sessions"
  note "sdf --help lists import-sessions"
  pass
  ;;

grok-clock)
  grok="$H/.grok/agent-host/projects/tmp-proj/agent-transcripts/session-grok-clock/session-grok-clock.jsonl"
  mkdir -p "$(dirname "$grok")"
  printf '%s\n' '{"role":"user","message":{"content":[{"type":"text","text":"<timestamp>Saturday, Dec 12, 2026, 10:00 PM (UTC+7)</timestamp>\n<user_query>\nEdit history.go\n</user_query>"}]}}' >"$grok"
  printf '%s\n' '{"role":"assistant","message":{"content":[{"type":"tool_use","name":"StrReplace","input":{"path":"history.go","old_string":"a","new_string":"b"}}]}}' >>"$grok"
  note "# planted Grok transcript with user <timestamp>Saturday, Dec 12, 2026, 10:00 PM (UTC+7)</timestamp> (1797087600000000000) and history.go"
  start "first start"
  sleep 4
  counts "after first start"
  [[ "$(pw)" == 0 ]] || fail "startup stored $(pw) historical path_writes, want 0"
  printf '%s\n' '{"role":"assistant","message":{"content":[{"type":"tool_use","name":"StrReplace","input":{"path":"live.go","old_string":"a","new_string":"b"}}]}}' >>"$grok"
  note "# appended live.go with no new user line"
  wait_counts 1 0 || fail "live.go was not ingested"
  sleep 1
  stop
  start "restart on the same --db and HOME"
  sleep 3
  printf '%s\n' '{"role":"assistant","message":{"content":[{"type":"tool_use","name":"StrReplace","input":{"path":"second.go","old_string":"a","new_string":"b"}}]}}' >>"$grok"
  note "# after restart: appended second.go with no new user line"
  wait_counts 2 0 || fail "second.go was not ingested"
  sleep 1
  stop
  note "--- path_writes (agent|session_id|path|written_unix_nano)"
  q "SELECT agent, session_id, path, written_unix_nano FROM path_writes ORDER BY rowid" | tee "$tmp/pw" | tee -a "$out/transcript.txt"
  [[ "$(q "SELECT written_unix_nano FROM path_writes WHERE path='live.go'")" == 1797087600000000000 ]] \
    || fail "live.go written_unix_nano=$(q "SELECT written_unix_nano FROM path_writes WHERE path='live.go'"), want 1797087600000000000"
  [[ "$(q "SELECT written_unix_nano FROM path_writes WHERE path='second.go'")" == 1797087600000000000 ]] \
    || fail "second.go written_unix_nano=$(q "SELECT written_unix_nano FROM path_writes WHERE path='second.go'"), want 1797087600000000000"
  note "live.go and second.go both stored written_unix_nano=1797087600000000000"
  pass
  ;;

locked-retry)
  d="$(grok_dir grok-locked-1)"
  python3 "$here/drive-session-fixture.py" locked "$d" grok-locked-1 &
  holder_pid=$!
  for _ in $(seq 1 50); do [[ -f "$d/locked.ready" ]] && break; sleep 0.1; done
  [[ -f "$d/locked.ready" ]] || fail "locked fixture did not become ready"
  note "# planted grok-locked-1/session.sqlite (3 reasoning blocks, 2 non-empty) held under BEGIN EXCLUSIVE"
  start "start while locked"
  sleep 4
  counts "while locked"
  [[ "$(q 'SELECT COUNT(*) FROM session_cursors')" == 0 ]] || fail "while locked session_cursors=$(q 'SELECT COUNT(*) FROM session_cursors'), want 0"
  [[ "$(rs)" == 0 ]] || fail "while locked reasoning=$(rs), want 0"
  kill "$holder_pid"; wait "$holder_pid" 2>/dev/null || true; holder_pid=""
  note "# released BEGIN EXCLUSIVE lock on grok-locked-1/session.sqlite"
  for _ in $(seq 1 50); do
    [[ "$(q 'SELECT COUNT(*) FROM session_cursors')" -ge 1 ]] && break
    sleep 0.2
  done
  sleep 3
  counts "after lock release"
  show_rows
  [[ "$(q 'SELECT COUNT(*) FROM session_cursors')" == 1 ]] || fail "after release session_cursors=$(q 'SELECT COUNT(*) FROM session_cursors'), want 1"
  [[ "$(rs)" == 0 ]] || fail "after release reasoning=$(rs), want 0 (historical blocks must not be stored)"
  stop
  pass
  ;;

order)
  plant_history
  start "first start"
  sleep 4
  counts "after first start"
  [[ "$(rs)" == 0 ]] || fail "startup stored $(rs) historical reasoning rows, want 0"
  fixture append "$(grok_dir grok-cursor-1)" grok-cursor-1
  note "# appended third reasoning block (DRIVE_REASONING_THIRD) while serve runs"
  wait_counts 0 1 || fail "appended reasoning block was not ingested"
  sleep 1
  live_order=$(q "SELECT json_extract(attributes_json,'\$.order') FROM records WHERE name='sdf.session.reasoning'")
  note "live appended block order=$live_order"
  [[ "$live_order" == 2 ]] || fail "live appended block order=$live_order, want 2"
  stop
  run import-sessions --db "$db"
  [[ "$status" == 0 ]] || fail "import-sessions exited $status"
  counts "after import-sessions"
  note "--- sdf.session.reasoning rows (session_id|order|text)"
  q "SELECT session_id, json_extract(attributes_json,'\$.order'), replace(substr(json_extract(attributes_json,'\$.reasoning'),1,40),char(10),' ') FROM records WHERE name='sdf.session.reasoning' ORDER BY json_extract(attributes_json,'\$.order')" | tee "$tmp/orders" | tee -a "$out/transcript.txt"
  [[ "$(rs)" == 3 ]] || fail "after import reasoning=$(rs), want 3"
  got_orders=$(q "SELECT group_concat(o, ',') FROM (SELECT json_extract(attributes_json,'\$.order') AS o FROM records WHERE name='sdf.session.reasoning' ORDER BY o)")
  [[ "$got_orders" == "0,1,2" ]] || fail "orders=$got_orders, want 0,1,2"
  note "orders are distinct and complete: $got_orders (0=FIRST, 1=SECOND, 2=THIRD)"
  pass
  ;;
esac
