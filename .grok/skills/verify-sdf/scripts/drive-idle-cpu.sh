#!/bin/bash
# Measure sdf-server idle CPU after the initial session scan, on a copy of a Grok sessions tree.
# Requires VERIFY_SDF_EVIDENCE and VERIFY_SDF_IDLE_BIN (an sdf-server binary). VERIFY_SDF_IDLE_SOURCE is
# the sessions tree to copy (default ~/.grok/agent-host/sessions); it is only read. Each folder's
# session.sqlite, session.sqlite-wal and meta.json are cloned with cp -c (APFS copy-on-write, so no
# extra disk) into a temp HOME. session.sqlite-shm is not copied. sdf-server runs under env -i with
# that HOME, a temp --db and free ports, so it never opens the real ~/.grok or ~/.sdf.
# VERIFY_SDF_IDLE_SECONDS (default 60) is the sample window.
set -euo pipefail

label="${1:-}"
bin="${VERIFY_SDF_IDLE_BIN:-}"
evidence="${VERIFY_SDF_EVIDENCE:-}"
src="${VERIFY_SDF_IDLE_SOURCE:-$HOME/.grok/agent-host/sessions}"
window="${VERIFY_SDF_IDLE_SECONDS:-60}"

if [[ -z "$label" || -z "$bin" || -z "$evidence" ]]; then
  echo "usage: VERIFY_SDF_IDLE_BIN=... VERIFY_SDF_EVIDENCE=... $0 <label>" >&2
  exit 2
fi
[[ -x "$bin" ]] || { echo "not an executable sdf-server binary: $bin" >&2; exit 2; }
[[ -d "$src" ]] || { echo "no sessions tree at $src" >&2; exit 2; }
command -v python3 >/dev/null || { echo "python3 is not on PATH" >&2; exit 2; }

out="$evidence/idle-cpu-$label"
mkdir -p "$out"
rm -f "$out/result.txt"
: >"$out/transcript.txt"

tmp=$(cd "$(mktemp -d)" && pwd -P)
pid=""
cleanup() {
  [[ -n "$pid" ]] && kill "$pid" 2>/dev/null || true
  rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
note() { printf '%s\n' "$*" | tee -a "$out/transcript.txt"; }
fail() { printf '%s\n' "$1" >"$out/result.txt"; note "FAIL: $1"; exit 1; }

H="$tmp/h"
dst="$H/.grok/agent-host/sessions"
mkdir -p "$dst" "$tmp/db"
n=0
for d in "$src"/*/; do
  [[ -f "$d/session.sqlite" ]] || continue
  id=$(basename "$d")
  mkdir -p "$dst/$id"
  for f in session.sqlite session.sqlite-wal meta.json; do
    [[ -f "$d/$f" ]] && cp -c "$d/$f" "$dst/$id/$f"
  done
  n=$((n + 1))
done
wal=$(find "$dst" -maxdepth 2 -name session.sqlite-wal | wc -l | tr -d ' ')
size=$(du -sh "$dst" | cut -f1)
note "source folders with session.sqlite: $n (of $(ls "$src" | wc -l | tr -d ' ') entries in the source tree); with -wal: $wal; copied size $size"

free_port() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()'; }
port=$(free_port); gport=$(free_port)
db="$tmp/db/telemetry.sqlite"
note "\$ env -i HOME=\$TMP/h sdf-server --db \$TMP/db/telemetry.sqlite --port $port --grpc-port $gport --no-ui &"
env -i HOME="$H" PATH="$PATH" "$bin" --db "$db" --port "$port" --grpc-port "$gport" --no-ui >"$tmp/server.out" 2>"$tmp/server.err" &
pid=$!
for _ in $(seq 1 100); do
  [[ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$port/health" || true)" == 200 ]] && break
  kill -0 "$pid" 2>/dev/null || break
  sleep 0.1
done
kill -0 "$pid" 2>/dev/null || fail "sdf-server exited at start"
started=$(date +%s)

count() {
  python3 - "$db" <<'PY'
import os, sqlite3, sys
if not os.path.exists(sys.argv[1]):
    print(0); sys.exit()
try:
    db = sqlite3.connect("file:%s?mode=ro" % sys.argv[1], uri=True, timeout=5)
    print(db.execute("SELECT count(*) FROM records WHERE name='sdf.session.reasoning'").fetchone()[0])
except sqlite3.Error:
    print(-1)
PY
}

cputime() {
  ps -o time= -p "$pid" | python3 -c '
import sys
s = sys.stdin.read().strip()
p = [float(x) for x in s.replace("-", ":").split(":")]
t = 0.0
for x in p:
    t = t * 60 + x
print("%.2f" % t)'
}

# The initial scan is done when the reasoning row count is above 0 and unchanged for 6 checks 5s apart.
# A count of 0 does not settle: the first poll of a large tree stores nothing for a while.
prev=-2; same=0
while :; do
  kill -0 "$pid" 2>/dev/null || fail "sdf-server exited during the initial scan"
  c=$(count)
  note "t=$(( $(date +%s) - started ))s reasoning rows=$c cpu_time=$(cputime)s"
  if [[ "$c" == "$prev" && "$c" -gt 0 ]]; then same=$((same + 1)); else same=0; fi
  prev=$c
  [[ "$same" -ge 6 ]] && break
  [[ $(( $(date +%s) - started )) -lt 1800 ]] || fail "initial scan did not settle in 30 minutes"
  sleep 5
done
note "initial scan settled at t=$(( $(date +%s) - started ))s with $prev reasoning rows"

note "--- idle window: ${window}s, ps -o %cpu= every 5s, and cpu time from ps -o time= at both ends"
t0=$(cputime); w0=$(python3 -c 'import time; print("%.3f" % time.time())')
: >"$out/samples.txt"
for i in $(seq 1 $((window / 5))); do
  sleep 5
  printf 't=%ss %%cpu=%s\n' "$((i * 5))" "$(ps -o %cpu= -p "$pid" | tr -d ' ')" | tee -a "$out/samples.txt" >>"$out/transcript.txt"
done
t1=$(cputime); w1=$(python3 -c 'import time; print("%.3f" % time.time())')
avg=$(python3 -c "print('%.1f' % (100 * ($t1 - $t0) / ($w1 - $w0)))")
c=$(count)
note "cpu_time start=${t0}s end=${t1}s wall=$(python3 -c "print('%.1f' % ($w1 - $w0))")s average_cpu=${avg}%"
note "reasoning rows at the end of the window: $c"
kill -INT "$pid"; wait "$pid" 2>/dev/null || true; pid=""
grep -ci skip "$tmp/server.out" "$tmp/server.err" | sed 's/^/server log skip lines: /' >>"$out/transcript.txt" || true
printf 'folders=%s average_cpu=%s%%\n' "$n" "$avg" >"$out/result.txt"
note "result: $(cat "$out/result.txt")"
