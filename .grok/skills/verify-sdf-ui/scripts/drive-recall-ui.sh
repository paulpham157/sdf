#!/bin/bash
# Drive the local sdf UI for one verification step.
# Requires VERIFY_SDF_UI_BIN and VERIFY_SDF_UI_EVIDENCE.
# The server uses a throwaway HOME under the evidence directory and never opens the real ~/.sdf.
# It does not bind 4317, 4318, or 4320, and it does not print the shell environment.
set -euo pipefail

step="${1:-}"
bin="${VERIFY_SDF_UI_BIN:-}"
evidence="${VERIFY_SDF_UI_EVIDENCE:-}"
repo="${VERIFY_SDF_UI_REPO:-}"

if [[ -z "$step" || -z "$bin" || -z "$evidence" ]]; then
  echo "usage: VERIFY_SDF_UI_BIN=... VERIFY_SDF_UI_EVIDENCE=... $0 <up|doctor|http|script|after|bounds|down>" >&2
  exit 2
fi

home="$evidence/home"
db="$home/.sdf/data/sdf-telemetry.sqlite"
review="$home/.sdf/recall-review.json"
manifest="$evidence/manifest.json"
pidfile="$evidence/server.pid"
urlfile="$evidence/url.txt"
stdout="$evidence/server-stdout.txt"
stderr="$evidence/server-stderr.txt"
tokenfile="$home/ui-token"
headerfile="$home/ui-header"
scriptfile="$home/drive-sessions.js"

forbidden() {
  case "$1" in
    4317|4318|4320) return 0 ;;
    *) return 1 ;;
  esac
}

pick_port() {
  local p
  local try
  for try in 1 2 3 4 5 6 7 8 9 10; do
    p=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')
    if ! forbidden "$p"; then
      echo "$p"
      return 0
    fi
  done
  echo "could not pick a free port" >&2
  return 1
}

require_bin() {
  if [[ ! -x "$bin" ]]; then
    echo "not an executable sdf-server: $bin" >&2
    exit 2
  fi
}

server_pid() {
  if [[ ! -f "$pidfile" ]]; then
    echo "no server pid file" >&2
    return 1
  fi
  local pid
  pid=$(cat "$pidfile")
  if ! kill -0 "$pid" 2>/dev/null; then
    echo "server pid $pid is not running" >&2
    return 1
  fi
  echo "$pid"
}

read_url() {
  if [[ ! -s "$urlfile" ]]; then
    echo "missing $urlfile" >&2
    return 1
  fi
  cat "$urlfile"
}

# The token stays in a header file under the throwaway home, off argv.
get() {
  curl -fsS -H "@$headerfile" "$@"
}

cmd_up() {
  require_bin
  if [[ -z "$repo" ]]; then
    echo "VERIFY_SDF_UI_REPO is required for up" >&2
    exit 2
  fi
  mkdir -p "$evidence" "$home"
  if [[ -f "$pidfile" ]]; then
    local old
    old=$(cat "$pidfile" || true)
    if [[ -n "$old" ]] && kill -0 "$old" 2>/dev/null; then
      echo "server already running as $old" >&2
      exit 1
    fi
  fi
  rm -f "$stdout" "$stderr" "$urlfile" "$pidfile"
  # HOME moves only after the build, so the pepper lands in the throwaway home.
  (cd "$repo" && CGO_ENABLED=0 go build -o "$home/drive-seed" ./.grok/skills/verify-sdf-ui/scripts/drive-seed.go)
  HOME="$home" "$home/drive-seed" -db "$db" -review "$review" -manifest "$manifest" -token "$tokenfile"
  (umask 077 && printf 'Authorization: Bearer %s\n' "$(cat "$tokenfile")" >"$headerfile")
  local http grpc ui
  http=$(pick_port)
  grpc=$(pick_port)
  ui=$(pick_port)
  if [[ "$http" == "$grpc" || "$http" == "$ui" || "$grpc" == "$ui" ]]; then
    echo "picked overlapping ports" >&2
    exit 1
  fi
  printf '%s\n' "$http" >"$evidence/port-http.txt"
  printf '%s\n' "$grpc" >"$evidence/port-grpc.txt"
  printf '%s\n' "$ui" >"$evidence/port-ui.txt"
  perl -MPOSIX -e 'POSIX::setsid(); exec @ARGV' -- \
    env HOME="$home" SDF_RECALL_REVIEW="$review" \
    "$bin" --host 127.0.0.1 --port "$http" --grpc-port "$grpc" --ui-addr "127.0.0.1:$ui" --db "$db" \
    >"$stdout" 2>"$stderr" &
  echo $! >"$pidfile"
  local i line
  for i in $(seq 1 50); do
    if grep -q "UI listening on" "$stdout" 2>/dev/null; then
      break
    fi
    if ! kill -0 "$(cat "$pidfile")" 2>/dev/null; then
      echo "sdf-server exited during startup" >&2
      cat "$stderr" >&2 || true
      exit 1
    fi
    sleep 0.2
  done
  line=$(grep "UI listening on" "$stdout" | tail -n 1)
  local raw
  raw=$(printf '%s\n' "$line" | awk '{print $NF}')
  raw=${raw%/}
  printf '%s\n' "$raw" >"$urlfile"
  cmd_doctor
}

cmd_doctor() {
  require_bin
  local pid url ui
  pid=$(server_pid)
  url=$(read_url)
  ui=$(cat "$evidence/port-ui.txt")
  local got
  got=$(lsof -nP -iTCP:"$ui" -sTCP:LISTEN -t | head -n 1)
  if [[ "$got" != "$pid" ]]; then
    echo "ui port $ui is held by ${got:-nobody}, want $pid" >&2
    exit 1
  fi
  local p
  for p in 4317 4318 4320; do
    if lsof -nP -iTCP:"$p" -sTCP:LISTEN -t 2>/dev/null | grep -qx "$pid"; then
      echo "server is listening on forbidden port $p" >&2
      exit 1
    fi
  done
  get "$url/api/snapshot?limit=1" -o "$evidence/doctor-snapshot.json"
  python3 - "$evidence/doctor-snapshot.json" "$bin" <<'PY'
import json, sys
body = json.load(open(sys.argv[1]))
if body.get("limit") != 1 or "total" not in body or "sessions" not in body:
    raise SystemExit("doctor snapshot missing limit, total, or sessions")
print("doctor ok", sys.argv[2])
PY
}

cmd_http() {
  local url
  url=$(read_url)
  mkdir -p "$evidence/session-page" "$evidence/recall-review"
  local sp="$evidence/session-page"
  local rr="$evidence/recall-review"
  {
    echo "GET $url/api/snapshot"
    echo "GET $url/api/snapshot?offset=20"
    echo "GET $url/api/recall/review?limit=20&offset=0"
    echo "GET $url/api/decisions"
  } >"$sp/command.txt"
  cp "$sp/command.txt" "$rr/command.txt"
  get "$url/api/snapshot" -o "$sp/response.json"
  get "$url/api/snapshot?offset=20" -o "$sp/response-page2.json"
  get "$url/api/recall/review?limit=20&offset=0" -o "$rr/response.json"
  get "$url/api/decisions" -o "$rr/decisions-before.json"
  cp "$review" "$rr/review-before.json"
  python3 - "$manifest" "$sp/response.json" "$sp/response-page2.json" "$rr/response.json" "$db" "$sp/result.txt" "$rr/page-result.txt" <<'PY'
import json, sqlite3, sys
manifest = json.load(open(sys.argv[1]))
page = json.load(open(sys.argv[2]))
page_text = open(sys.argv[2]).read()
second = open(sys.argv[3]).read()
review = open(sys.argv[4]).read()
review_body = json.load(open(sys.argv[4]))
con = sqlite3.connect(sys.argv[5])
stored = con.execute("select attributes_json from records where session_id=?", (manifest["next_page"],)).fetchone()
stored_text = stored[0] if stored else ""
lines = []
def check(name, ok, detail):
    lines.append(("%s" % name) + (" pass " if ok else " fail ") + detail)
ok = page.get("total") == manifest["total"] and "total" in page
check("total", ok, "total=%s" % page.get("total"))
ok = page.get("limit") == manifest["page_size"] and len(page.get("sessions") or []) == manifest["page_size"]
check("one-page", ok, "limit=%s sessions=%s" % (page.get("limit"), len(page.get("sessions") or [])))
ids = [((s.get("summary") or {}).get("session_id")) for s in page.get("sessions") or []]
check("newest", ids[:1] == [manifest["newest"]], "first=%s" % (ids[:1] or ["none"]))
off = manifest["next_page"]
check("next-page-absent", off not in page_text, off)
check("stored-turn", manifest["off_page_turn"] in stored_text, "sess-04 attributes")
check("off-turn-absent", manifest["off_page_turn"] not in page_text, "snapshot page 1")
check("off-turn-absent-review", manifest["off_page_turn"] not in review and manifest["off_page_statement"] not in review, "review page 1")
check("second-has-next", off in second and manifest["newest"] not in second, off)
ids_review = [s.get("session_id") for s in review_body.get("sessions") or []]
check("review-on-page", manifest["on_page_review"] in ids_review and manifest["off_page_review"] not in ids_review, " ".join(ids_review[:1] + ids_review[-1:]))
check("review-labels", manifest["on_page_statement"] in review and manifest["commit"] in review, "statement and commit")
for choice in ("accept", "override", "reject"):
    check("choice-"+choice, choice in review, choice)
text = "\n".join(lines) + "\n"
open(sys.argv[6], "w").write(text)
open(sys.argv[7], "w").write(text)
if any(" fail " in line for line in lines):
    sys.exit(1)
PY
}

cmd_script() {
  if [[ -z "$repo" ]]; then
    echo "VERIFY_SDF_UI_REPO is required for script" >&2
    exit 2
  fi
  local url
  url=$(read_url)
  (umask 077 && sed -e "s|__BASE__|$url|" -e "s|__TOKEN__|$(cat "$tokenfile")|" \
    "$repo/.grok/skills/verify-sdf-ui/scripts/drive-sessions.js" >"$scriptfile")
  echo "$scriptfile"
}

cmd_after() {
  local url
  url=$(read_url)
  local rr="$evidence/recall-review"
  mkdir -p "$rr"
  get "$url/api/decisions" -o "$rr/decisions-after.json"
  cp "$review" "$rr/review-after.json"
  python3 - "$manifest" "$rr/review-before.json" "$rr/review-after.json" "$rr/decisions-before.json" "$rr/decisions-after.json" "$rr/result.txt" <<'PY'
import json, sys
manifest = json.load(open(sys.argv[1]))
before = json.load(open(sys.argv[2]))
after = json.load(open(sys.argv[3]))
dec_before = open(sys.argv[4]).read()
dec_after = open(sys.argv[5]).read()
by_id = {s["session_id"]: s for s in after["sessions"]}
on = by_id[manifest["on_page_review"]]
off = by_id[manifest["off_page_review"]]
lines = []
def check(name, ok, detail):
    lines.append(name + (" pass " if ok else " fail ") + detail)
check("saved-accept", on["items"][0]["review"] == "accept", on["items"][0]["review"])
check("unset-link", on["items"][1]["review"] == "pending", on["items"][1]["review"])
check("unset-label", on["items"][2]["review"] == "pending" and on["items"][2]["proposal"]["statement"] == manifest["unset_statement"], on["items"][2]["review"])
check("off-page-pending", off["review"] == "pending" and off["items"][0]["review"] == "pending", off["items"][0]["review"])
same = dec_before == dec_after
check("decisions-unchanged", same, "bytes match" if same else "bytes differ")
# A store insert would add a decision or an edge. Both responses must stay empty of those.
for label, body in (("before", dec_before), ("after", dec_after)):
    doc = json.loads(body)
    decisions = doc.get("decisions") or []
    edges = doc.get("edges") or []
    check("store-"+label, len(decisions) == 0 and len(edges) == 0, "decisions=%d edges=%d" % (len(decisions), len(edges)))
text = "\n".join(lines) + "\n"
open(sys.argv[6], "w").write(text)
if " fail " in text:
    sys.exit(1)
PY
}

cmd_bounds() {
  if [[ -z "$repo" ]]; then
    echo "VERIFY_SDF_UI_REPO is required for bounds" >&2
    exit 2
  fi
  local out="$evidence/bounds"
  mkdir -p "$out"
  local base="14005e3efa7a5ac7b18ab0fdb772792d69856833"
  {
    echo "git diff --exit-code $base HEAD -- .github/workflows/recall-live.yml"
    echo "git log $base..HEAD --format=%B"
    echo "git grep -n 'Issue #284 stays open' HEAD -- CHANGELOG.md"
  } >"$out/command.txt"
  set +e
  git -C "$repo" diff --exit-code "$base" HEAD -- .github/workflows/recall-live.yml >"$out/workflow.diff" 2>"$out/workflow.err"
  local workflow_exit=$?
  git -C "$repo" log "$base"..HEAD --format=%B >"$out/commits.txt"
  local log_exit=$?
  git -C "$repo" grep -n "Issue #284 stays open" HEAD -- CHANGELOG.md >"$out/changelog.txt"
  local grep_exit=$?
  set -e
  printf '%s\n' "$workflow_exit" "$log_exit" "$grep_exit" >"$out/exit-code.txt"
  python3 - "$out/commits.txt" "$out/changelog.txt" "$workflow_exit" "$grep_exit" "$out/result.txt" <<'PY'
import sys
commits = open(sys.argv[1]).read()
changelog = open(sys.argv[2]).read()
workflow_exit = int(sys.argv[3])
grep_exit = int(sys.argv[4])
lines = []
def check(name, ok, detail):
    lines.append(name + (" pass " if ok else " fail ") + detail)
check("workflow-unchanged", workflow_exit == 0, "exit=%s" % workflow_exit)
closed = ("Closes #284" in commits) or ("Fixes #284" in commits) or ("closes #284" in commits)
check("commits-do-not-close-284", not closed, "no Closes #284" if not closed else "commit text closes #284")
check("changelog-stays-open", grep_exit == 0 and "Issue #284 stays open" in changelog, "changelog line")
text = "\n".join(lines) + "\n"
open(sys.argv[5], "w").write(text)
if " fail " in text:
    sys.exit(1)
PY
}

cmd_down() {
  if [[ ! -f "$pidfile" ]]; then
    return 0
  fi
  local pid
  pid=$(cat "$pidfile" || true)
  if [[ -n "$pid" ]] && kill -0 "$pid" 2>/dev/null; then
    kill "$pid" 2>/dev/null || true
    local i
    for i in $(seq 1 25); do
      if ! kill -0 "$pid" 2>/dev/null; then
        break
      fi
      sleep 0.2
    done
    if kill -0 "$pid" 2>/dev/null; then
      kill -9 "$pid" 2>/dev/null || true
    fi
  fi
  rm -f "$pidfile"
}

case "$step" in
  up) cmd_up ;;
  doctor) cmd_doctor ;;
  http) cmd_http ;;
  script) cmd_script ;;
  after) cmd_after ;;
  bounds) cmd_bounds ;;
  down) cmd_down ;;
  *)
    echo "unknown step: $step" >&2
    exit 2
    ;;
esac
