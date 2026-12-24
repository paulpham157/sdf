#!/bin/bash
# Drive one selective-storage feature of the built sdf binaries and store the proof outside the repo.
# Requires VERIFY_SDF_BIN and VERIFY_SDF_EVIDENCE; removed-flag also VERIFY_SDF_SERVER_BIN;
# redact-raw-store, redact-wal and redact-twice-backup also VERIFY_SDF_BASE_BIN (an sdf built at a
# commit that still has --store-content).
# Every sdf call runs with env -i, a temp HOME, a temp --db and a free loopback port. It never opens ~/.sdf.
set -euo pipefail

feature="${1:-}"
bin="${VERIFY_SDF_BIN:-}"
evidence="${VERIFY_SDF_EVIDENCE:-}"
here=$(cd "$(dirname "$0")" && pwd -P)
repo=$(cd "$here/../../../.." && pwd -P)

if [[ -z "$feature" || -z "$bin" || -z "$evidence" ]]; then
  echo "usage: VERIFY_SDF_BIN=... VERIFY_SDF_EVIDENCE=... $0 <feature>" >&2
  exit 2
fi
[[ -x "$bin" ]] || { echo "not an executable sdf binary: $bin" >&2; exit 2; }
command -v jq >/dev/null || { echo "jq is not on PATH" >&2; exit 2; }
command -v python3 >/dev/null || { echo "python3 is not on PATH" >&2; exit 2; }
command -v curl >/dev/null || { echo "curl is not on PATH" >&2; exit 2; }

case "$feature" in
  fresh-grok-session|ingest-commit-ids|path-secret|path-cap) ;;
  removed-flag)
    [[ -x "${VERIFY_SDF_SERVER_BIN:-}" ]] || { echo "removed-flag needs VERIFY_SDF_SERVER_BIN" >&2; exit 2; } ;;
  redact-raw-store|redact-wal|redact-twice-backup)
    [[ -x "${VERIFY_SDF_BASE_BIN:-}" ]] || { echo "$feature needs VERIFY_SDF_BASE_BIN" >&2; exit 2; } ;;
  *) echo "unknown feature: $feature" >&2; exit 2 ;;
esac

out="$evidence/$feature"
mkdir -p "$out"
for f in command.txt stdout.txt stderr.txt exit-code.txt transcript.txt; do : >"$out/$f"; done
rm -f "$out/result.txt"

tmp=$(cd "$(mktemp -d)" && pwd -P)
serve_pid=""
cleanup() {
  [[ -n "$serve_pid" ]] && kill "$serve_pid" 2>/dev/null || true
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
# run LABEL ENV... -- BIN ARGS...: one recorded call under env -i with the temp HOME.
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
  if [[ -n "${alarm:-}" ]]; then
    env -i HOME="$H" PATH="$PATH" ${envs[@]+"${envs[@]}"} perl -e 'alarm shift; exec @ARGV' "$alarm" "$exe" "$@" >"$tmp/stdout" 2>"$tmp/stderr"
  else
    env -i HOME="$H" PATH="$PATH" ${envs[@]+"${envs[@]}"} "$exe" "$@" >"$tmp/stdout" 2>"$tmp/stderr"
  fi
  status=$?
  set -e
  if [[ -n "${quiet:-}" ]]; then
    shown <"$tmp/stdout" >>"$out/stdout.txt"
    printf '(%s bytes of JSON on stdout; full text in stdout.txt)\n' "$(wc -c <"$tmp/stdout" | tr -d ' ')" >>"$out/transcript.txt"
  else
    shown <"$tmp/stdout" | tee -a "$out/stdout.txt" >>"$out/transcript.txt"
  fi
  shown <"$tmp/stderr" | tee -a "$out/stderr.txt" >>"$out/transcript.txt"
  printf '%s\n' "$status" >>"$out/exit-code.txt"
  printf 'exit=%s\n\n' "$status" >>"$out/transcript.txt"
}

ok() { run "$@"; [[ "$status" -eq 0 ]] || fail "$1 exited $status, want 0"; }

free_port() {
  python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()'
}

# start_serve LABEL BIN DB [FLAGS...]: sdf serve on a free loopback port, waits for /health.
start_serve() {
  local label="$1" exe="$2" db="$3"; shift 3
  port=$(free_port)
  local line="$label serve $* --db $db --port $port"
  printf '%s\n' "$line" | shown >>"$out/command.txt"
  printf '$ %s &\n' "$line" | shown >>"$out/transcript.txt"
  env -i HOME="$H" PATH="$PATH" "$exe" serve "$@" --db "$db" --port "$port" >"$tmp/serve.out" 2>"$tmp/serve.err" &
  serve_pid=$!
  for _ in $(seq 1 100); do
    curl -fsS "http://127.0.0.1:$port/health" >/dev/null 2>&1 && return 0
    kill -0 "$serve_pid" 2>/dev/null || break
    sleep 0.1
  done
  shown <"$tmp/serve.err" >>"$out/transcript.txt"
  fail "$label serve did not answer /health"
}

stop_serve() {
  kill -INT "$serve_pid"
  set +e; wait "$serve_pid"; local code=$?; set -e
  serve_pid=""
  shown <"$tmp/serve.out" >>"$out/transcript.txt"
  shown <"$tmp/serve.err" >>"$out/transcript.txt"
  printf 'serve stopped exit=%s\n\n' "$code" >>"$out/transcript.txt"
  printf '%s\n' "$code" >>"$out/exit-code.txt"
}

# post PATH FILE: OTLP/HTTP JSON POST to the running serve.
post() {
  local code
  code=$(curl -sS -o "$tmp/post.out" -w '%{http_code}' -H 'Content-Type: application/json' \
    --data-binary @"$2" "http://127.0.0.1:$port$1")
  printf '$ curl -X POST http://127.0.0.1:<port>%s --data-binary @%s\nHTTP %s\n\n' "$1" "$(basename "$2")" "$code" >>"$out/transcript.txt"
  [[ "$code" == 200 ]] || fail "POST $1 $(basename "$2") returned $code"
}

gen() { python3 "$here/drive-selective-otlp.py" "$1" "$H" >"$tmp/$1.json"; }

# rows DB: every stored row, decoded: name, body, then each attribute as key=value (sorted, nested flattened).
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
for rid, sig, name, body, attrs in db.execute(
        "SELECT id, signal, name, body, attributes_json FROM records ORDER BY id"):
    print("--- row %s %s %s" % (rid, sig, name))
    if body is not None:
        print("body=%s" % body)
    a = json.loads(attrs) if attrs else {}
    for k, v in flat(a, ""):
        if isinstance(v, str) and len(v) > 300:
            v = v[:120] + "...<%d bytes>...%s" % (len(v), v[-60:])
        print("%s=%s" % (k, v))
PY
}

# table_hash DB: sha256 over every column of every records row.
table_hash() {
  python3 - "$1" <<'PY'
import hashlib, sqlite3, sys
db = sqlite3.connect(sys.argv[1])
h = hashlib.sha256()
n = 0
for row in db.execute("SELECT * FROM records ORDER BY id"):
    h.update(repr(row).encode()); n += 1
print("%d rows sha256=%s" % (n, h.hexdigest()))
PY
}

implements_edges() {
  python3 - "$1" <<'PY'
import sqlite3, sys
db = sqlite3.connect(sys.argv[1])
print(db.execute("SELECT count(*) FROM decision_edges WHERE relation='implements' AND from_kind='commit'").fetchone()[0])
PY
}

# genval FN: the value a function of drive-selective-otlp.py returns.
genval() {
  python3 -c 'import importlib.util,sys; s=importlib.util.spec_from_file_location("g", sys.argv[1]); m=importlib.util.module_from_spec(s); s.loader.exec_module(m); print(getattr(m, sys.argv[2])())' "$here/drive-selective-otlp.py" "$1"
}
secret=$(genval secret)

# crash_serve: SIGKILL the running serve so its WAL is left un-checkpointed.
crash_serve() {
  kill -KILL "$serve_pid"
  set +e; wait "$serve_pid" 2>/dev/null; set -e
  serve_pid=""
  printf '$ kill -KILL <serve pid>   (no checkpoint on exit)\n\n' >>"$out/transcript.txt"
}

# file_paths DB: tool_use_id, byte length and value of every stored file_path.
file_paths() {
  python3 - "$1" <<'PY2'
import json, sqlite3, sys
db = sqlite3.connect(sys.argv[1])
for (attrs,) in db.execute("SELECT attributes_json FROM records ORDER BY id"):
    a = json.loads(attrs or "{}")
    if "file_path" in a:
        v = a["file_path"]
        shown = v if len(v) <= 120 else v[:60] + "..." + v[-30:]
        print("%s file_path bytes=%d value=%s" % (a.get("tool_use_id"), len(v.encode()), shown))
PY2
}

# marker_count FILE: occurrences of READ_FILE_OUTPUT_MARKER in the file bytes (opens nothing as SQLite).
marker_count() {
  python3 -c 'import sys; print(open(sys.argv[1], "rb").read().count(b"READ_FILE_OUTPUT_MARKER"))' "$1"
}

sha() { shasum -a 256 "$1" | cut -d' ' -f1; }

has() { grep -qF -- "$2" "$1" || fail "$3"; }
lacks() { ! grep -qF -- "$2" "$1" || fail "$3"; }
lacks_key() { ! grep -qE "^$2(=|\\.)" "$1" || fail "$3"; }
count_is() {
  local n; n=$(grep -oF -- "$2" "$1" | wc -l | tr -d ' ')
  note "count \"$2\" = $n"
  [[ "$n" == "$3" ]] || fail "\"$2\" stored $n times, want $3"
}

case "$feature" in
fresh-grok-session)
  db="$tmp/fresh/telemetry.sqlite"; mkdir -p "$tmp/fresh"
  gen grok-session
  start_serve sdf "$bin" "$db"
  post /v1/logs "$tmp/grok-session.json"
  stop_serve
  rows "$db" | shown >"$out/store-rows.txt"
  r="$out/store-rows.txt"
  note "store-rows.txt: every stored row of the fresh store, decoded"
  has "$r" "Read notes.txt, edit main.go, then run the two shell commands." "prompt dropped"
  has "$r" "Read notes.txt, edited main.go, and the second command failed." "final response dropped"
  lacks "$r" "READ_FILE_OUTPUT_MARKER" "read_file output kept"
  has "$r" "/src/main.go" "edited path dropped"
  lacks "$r" "OLD_STRING_PAYLOAD_MARKER" "edit old_string kept"
  lacks "$r" "NEW_STRING_PAYLOAD_MARKER" "edit new_string kept"
  lacks "$r" "PASS_OUTPUT_MARKER" "passing command output kept"
  has "$r" "FAIL_OUTPUT_TAIL_MARKER" "failing command tail dropped"
  count_is "$r" "echo SELECTIVE_PASS_CMD" 1
  count_is "$r" "echo SELECTIVE_FAIL_CMD; exit 7" 1
  lacks "$r" "$secret" "secret-shaped token stored"
  has "$r" "Use key <REDACTED> for the API." "prompt token not stored as <REDACTED>"
  note "checks: prompt+response kept; read_file output, edit payload, passing output absent; edited path kept;"
  note "        each shell command once; failing tail kept; secret-shaped token stored as <REDACTED>"
  ;;

removed-flag)
  db="$tmp/rf/telemetry.sqlite"; mkdir -p "$tmp/rf"
  p1=$(free_port); p2=$(free_port)
  # A binary that starts a listener instead of exiting gets SIGALRM after 5s.
  alarm=5
  ok_exit2() {
    [[ "$status" -eq 2 ]] || fail "$1 exited $status, want 2"
    local lines; lines=$(grep -c . "$tmp/stderr" "$tmp/stdout" | awk -F: '{s+=$2} END {print s}')
    [[ "$lines" == 1 ]] || fail "$1 printed $lines lines, want 1"
    grep -qi 'selective storage is always on' "$tmp/stderr" "$tmp/stdout" || fail "$1 message lacks 'selective storage is always on'"
  }
  run sdf -- "$bin" serve --store-content --db "$db" --port "$p1"
  ok_exit2 "sdf serve --store-content"
  run sdf SDF_STORE_CONTENT=all -- "$bin" serve --db "$db" --port "$p1"
  ok_exit2 "SDF_STORE_CONTENT=all sdf serve"
  run sdf-server -- "$VERIFY_SDF_SERVER_BIN" --store-content --db "$db" --port "$p1" --grpc-port "$p2" --no-ui
  ok_exit2 "sdf-server --store-content"
  alarm=""
  ;;

ingest-commit-ids)
  db="$tmp/ic/telemetry.sqlite"; mkdir -p "$tmp/ic"
  gen commits
  start_serve sdf "$bin" "$db"
  post /v1/logs "$tmp/commits.json"
  stop_serve
  rows "$db" | shown >"$out/store-rows.txt"
  r="$out/store-rows.txt"
  note "store-rows.txt: every stored row after ingest, decoded"
  has "$r" "sdf.git_commit_id=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" "git_commit_id (string tool_parameters) not copied out"
  has "$r" "sdf.git_commit_id=dddddddddddddddddddddddddddddddddddddddd" "git_commit_id (map tool_parameters) not copied out"
  lacks_key "$r" "tool_parameters" "tool_parameters kept"
  has "$r" "vcs.ref.head.revision=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" "sdf.git.commit revision dropped"
  run sdf -- "$bin" decision audit --db "$db" --json
  [[ "$status" -le 1 ]] || fail "decision audit exited $status"
  jq '{totals, commits: [.commits[] | {sha, linked}]}' "$tmp/stdout" >"$out/audit.json"
  ;;

redact-raw-store)
  raw="$tmp/raw/telemetry.sqlite"; mkdir -p "$tmp/raw"
  gen grok-session; gen commits; gen bulk
  note "# seed: the base binary (still has --store-content) writes the old raw store"
  start_serve sdf-base "$VERIFY_SDF_BASE_BIN" "$raw" --store-content
  post /v1/logs "$tmp/grok-session.json"
  post /v1/logs "$tmp/commits.json"
  post /v1/logs "$tmp/bulk.json"
  post /v1/logs "$repo/tests/samples/grok2_logs.json"
  post /v1/metrics "$repo/tests/samples/grok2_metrics.json"
  stop_serve
  copy="$tmp/copy/telemetry.sqlite"; mkdir -p "$tmp/copy"
  cp "$raw" "$copy"
  note "# the drive works on a copy: $(echo "$copy" | shown)"
  rows "$copy" >"$tmp/raw-rows.txt"
  note "raw copy: rows with sdf.content=kept: $(grep -c '^sdf.content=kept' "$tmp/raw-rows.txt" || true); rows holding read_file output: $(grep -c 'READ_FILE_OUTPUT_MARKER' "$tmp/raw-rows.txt" || true); rows with tool_parameters: $(grep -c '^tool_parameters' "$tmp/raw-rows.txt" || true)"

  ok sdf -- "$bin" decision add --db "$copy" --id keep-commits --status decision --statement "Keep commit links across selective storage."
  ok sdf -- "$bin" decision link --db "$copy" --relation implements --from "commit:cccccccccccccccccccccccccccccccccccccccc" --to decision:keep-commits

  quiet=1
  ok sdf -- "$bin" summary --db "$copy" --json --prices bundled
  jq '[.sessions[] | {session_id, tokens, cost_usd, computed_cost_usd}]' "$tmp/stdout" >"$out/summary-before.json"
  run sdf -- "$bin" decision audit --db "$copy" --json
  audit_before=$status
  quiet=""
  jq '{totals, commits: [.commits[] | {sha, linked}]}' "$tmp/stdout" >"$out/audit-before.json"
  edges_before=$(implements_edges "$copy")
  size_before=$(stat -f %z "$copy")
  note "implements edges from commits before: $edges_before"
  note "size before: $size_before bytes"
  note "dir before: $(ls "$tmp/copy" | tr '\n' ' ')"
  hb=$(table_hash "$copy")
  note "records before redact: $hb"

  ok sdf -- "$bin" redact --db "$copy"
  note "dir after: $(ls "$tmp/copy" | tr '\n' ' ')"
  [[ -f "$copy.bak" ]] || fail "no backup telemetry.sqlite.bak beside the store"
  hbak=$(table_hash "$copy.bak")
  note "records in telemetry.sqlite.bak: $hbak"
  [[ "$hb" == "$hbak" ]] || fail "telemetry.sqlite.bak does not hold the records from before redact"
  ok sdf -- "$bin" rollback --json
  jq '[.sets[] | {id, state, command, files: [.files[]? | .path]}]' "$tmp/stdout" | sed "s#/private$tmp#\$TMP#g; s#$tmp#\$TMP#g" >"$out/backup-sets.json"
  size_after=$(stat -f %z "$copy")
  pct=$(( (size_before - size_after) * 100 / size_before ))
  note "size after: $size_after bytes; shrank by $pct%"
  [[ "$pct" -ge 80 ]] || fail "store shrank by $pct%, want at least 80%"

  quiet=1
  ok sdf -- "$bin" summary --db "$copy" --json --prices bundled
  quiet=""
  jq '[.sessions[] | {session_id, tokens, cost_usd, computed_cost_usd}]' "$tmp/stdout" >"$out/summary-after.json"
  cmp -s "$out/summary-before.json" "$out/summary-after.json" || fail "summary totals changed"
  note "summary-before.json == summary-after.json (tokens, cost_usd, computed_cost_usd per session)"

  quiet=1
  run sdf -- "$bin" decision audit --db "$copy" --json
  quiet=""
  [[ "$status" == "$audit_before" ]] || fail "audit exit changed $audit_before -> $status"
  jq '{totals, commits: [.commits[] | {sha, linked}]}' "$tmp/stdout" >"$out/audit-after.json"
  cmp -s "$out/audit-before.json" "$out/audit-after.json" || fail "audit linked/unlinked changed"
  note "audit-before.json == audit-after.json"
  edges_after=$(implements_edges "$copy")
  note "implements edges from commits after: $edges_after"
  [[ "$edges_before" == "$edges_after" ]] || fail "implements edges $edges_before -> $edges_after"

  rows "$copy" | shown >"$out/store-rows-after.txt"
  r="$out/store-rows-after.txt"
  has "$r" "Read notes.txt, edit main.go, then run the two shell commands." "redact dropped the prompt"
  lacks "$r" "$secret" "secret-shaped token kept after redact"
  lacks "$r" "READ_FILE_OUTPUT_MARKER" "read_file output kept after redact"
  lacks_key "$r" "tool_parameters" "tool_parameters kept after redact"
  lacks "$r" "sdf.content=kept" "sdf.content=kept kept after redact"
  has "$r" "sdf.git_commit_id=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" "redact lost git_commit_id from tool_parameters"
  has "$r" "vcs.ref.head.revision=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" "redact lost the hook revision"

  h1=$(table_hash "$copy"); s1=$(stat -f %z "$copy")
  note "records after first redact: $h1; $s1 bytes"
  ok sdf -- "$bin" redact --db "$copy"
  h2=$(table_hash "$copy"); s2=$(stat -f %z "$copy")
  note "records after second redact: $h2; $s2 bytes"
  [[ "$h1" == "$h2" ]] || fail "second redact changed stored rows"
  grep -q ' 0 of ' "$tmp/stdout" || fail "second redact scrubbed rows"

  ok sdf -- "$bin" decision link --db "$copy" --relation implements --from "commit:dddddddddddddddddddddddddddddddddddddddd" --to decision:keep-commits
  note "implements edges from commits after linking the telemetry-only SHA: $(implements_edges "$copy")"
  ;;
path-secret)
  db="$tmp/ps/telemetry.sqlite"; mkdir -p "$tmp/ps"
  gen path-secret
  note "# input: tool_parameters.file_path = /tmp/<fake sk- token, $(( ${#secret} )) bytes>/main.go"
  start_serve sdf "$bin" "$db"
  post /v1/logs "$tmp/path-secret.json"
  stop_serve
  rows "$db" | shown >"$out/store-rows.txt"
  r="$out/store-rows.txt"
  note "stored: $(grep '^file_path=' "$r")"
  lacks "$r" "$secret" "the token was stored in file_path"
  has "$r" "file_path=/tmp/<REDACTED>/main.go" "file_path does not hold <REDACTED> in the token's place"
  ;;

path-cap)
  db="$tmp/pc/telemetry.sqlite"; mkdir -p "$tmp/pc"
  gen path-cap
  note "# input: call-path-long file_path of $(genval long_path | tr -d '\n' | wc -c | tr -d ' ') bytes; call-path-short file_path=/tmp/short/main.go"
  start_serve sdf "$bin" "$db"
  post /v1/logs "$tmp/path-cap.json"
  stop_serve
  rows "$db" | shown >"$out/store-rows.txt"
  file_paths "$db" >"$tmp/paths.txt"
  cat "$tmp/paths.txt" >>"$out/transcript.txt"
  n=$(awk '/^call-path-long /{sub("bytes=","",$3); print $3}' "$tmp/paths.txt")
  [[ -n "$n" && "$n" -gt 0 && "$n" -le 2048 ]] || fail "long path stored at ${n:-no} bytes, want 1..2048"
  grep -qx 'call-path-short file_path bytes=18 value=/tmp/short/main.go' "$tmp/paths.txt" || fail "short path not stored unchanged"
  note "long path stored at $n bytes (<= 2048); short path stored unchanged"
  ;;

redact-wal)
  db="$tmp/wal/telemetry.sqlite"; mkdir -p "$tmp/wal"
  gen grok-session; gen bulk
  note "# seed: the base binary writes a raw store, then is killed so the rows stay in the WAL"
  start_serve sdf-base "$VERIFY_SDF_BASE_BIN" "$db" --store-content
  post /v1/logs "$tmp/grok-session.json"
  post /v1/logs "$tmp/bulk.json"
  crash_serve
  main=$(stat -f %z "$db"); wal=$(stat -f %z "$db-wal" 2>/dev/null || echo 0)
  note "before redact: telemetry.sqlite $main bytes, telemetry.sqlite-wal $wal bytes"
  [[ "$wal" -gt 0 ]] || fail "no dirty WAL to redact"
  ok sdf -- "$bin" redact --db "$db"
  printed=$(sed -n 's/.* \([0-9][0-9]*\) bytes before.*/\1/p' "$tmp/stdout")
  bak=$(stat -f %z "$db.bak")
  note "printed bytes before: $printed"
  note "telemetry.sqlite.bak size: $bak bytes"
  [[ -n "$printed" && "$printed" == "$bak" ]] || fail "printed bytes before $printed != .bak size $bak"
  [[ "$printed" -gt "$main" ]] || fail "printed bytes before $printed does not include the WAL (main file $main)"
  note "printed bytes before == .bak size, and it is larger than the main file alone ($main)"
  ;;

redact-twice-backup)
  db="$tmp/tw/telemetry.sqlite"; mkdir -p "$tmp/tw"
  gen grok-session; gen bulk
  start_serve sdf-base "$VERIFY_SDF_BASE_BIN" "$db" --store-content
  post /v1/logs "$tmp/grok-session.json"
  post /v1/logs "$tmp/bulk.json"
  stop_serve
  note "raw store: READ_FILE_OUTPUT_MARKER occurrences in telemetry.sqlite: $(marker_count "$db")"
  ok sdf -- "$bin" redact --db "$db"
  s1=$(sha "$db.bak"); m1=$(marker_count "$db.bak")
  note "after run 1: telemetry.sqlite.bak sha256=$s1, READ_FILE_OUTPUT_MARKER occurrences=$m1"
  [[ "$m1" -gt 0 ]] || fail "first .bak holds no raw marker"
  ok sdf -- "$bin" redact --db "$db"
  grep -q ': 0 of ' "$tmp/stdout" || fail "second redact scrubbed rows"
  s2=$(sha "$db.bak"); m2=$(marker_count "$db.bak")
  note "after run 2: telemetry.sqlite.bak sha256=$s2, READ_FILE_OUTPUT_MARKER occurrences=$m2"
  [[ "$s1" == "$s2" ]] || fail "second redact changed the first .bak"
  [[ "$m2" == "$m1" ]] || fail "first .bak lost its raw marker"
  ok sdf -- "$bin" rollback --json
  jq '[.sets[] | {id, state, command, files: [.files[]? | {path, action}]}]' "$tmp/stdout" | sed "s#/private$tmp#\$TMP#g; s#$tmp#\$TMP#g" >"$out/backup-sets.json"
  n=$(jq length "$out/backup-sets.json")
  note "backup sets: $n (one per redact that changed rows)"
  [[ "$n" == 1 ]] || fail "want 1 backup set, got $n"
  ;;
esac

printf 'pass\n' >"$out/result.txt"
note "result: pass"
