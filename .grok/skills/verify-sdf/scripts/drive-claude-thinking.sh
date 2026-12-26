#!/bin/bash
# Drive one Claude Code thinking feature of the built sdf binary and print the transcript on stdout.
# Requires VERIFY_SDF_BIN and VERIFY_SDF_EVIDENCE.
# Every sdf call runs with env -i and a temp HOME, so the reader sees only the hand-written
# fixtures under that HOME, never ~/.claude. Each serve gets a temp --db and a free loopback port.
# Reads use sqlite3 -readonly. The fake secret is joined at run time and is not written to evidence.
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
for c in python3 curl sqlite3; do
  command -v "$c" >/dev/null || { echo "$c is not on PATH" >&2; exit 2; }
done

case "$feature" in
  three-blocks|cap-utf8|signature|live-bookmark|import-sessions|docs) ;;
  *) echo "unknown feature: $feature" >&2; exit 2 ;;
esac

out="$evidence/$feature"
mkdir -p "$out"
: >"$out/transcript.txt"
rm -f "$out/result.txt"

tmp=$(cd "$(mktemp -d)" && pwd -P)
serve_pid=""
cleanup() {
  [[ -n "$serve_pid" ]] && kill "$serve_pid" 2>/dev/null || true
  chmod -R u+rwX "$tmp" 2>/dev/null || true
  rm -rf "$tmp"
}
trap cleanup EXIT
H="$tmp/h"
mkdir -p "$H" "$tmp/db"
db="$tmp/db/telemetry.sqlite"
session="session-claude-think-a"
transcript="$H/.claude/projects/-tmp-proj/${session}.jsonl"
sig="claude-thinking-signature-must-not-be-stored"
prompt="CLAUDE_THINK_PROMPT_MUST_NOT_BE_STORED"
assistant="CLAUDE_THINK_ASSISTANT_TEXT_MUST_NOT_BE_STORED"
tool_out="CLAUDE_THINK_TOOL_OUTPUT_MUST_NOT_BE_STORED"
write_path="claude-think-write.go"
first="first claude thinking block"
second="second claude thinking block"
hist_a="historical claude thinking block a"
hist_b="historical claude thinking block b"
live="live claude thinking block after bookmark"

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

start() {
  port=$(free_port)
  note "\$ sdf serve --port $port --db \$TMP/db/telemetry.sqlite &   # $1"
  env -i HOME="$H" PATH="$PATH" "$bin" serve --port "$port" --db "$db" >"$tmp/serve.log" 2>&1 &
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

stop() {
  kill -INT "$serve_pid"
  set +e; wait "$serve_pid"; local code=$?; set -e
  serve_pid=""
  note "--- server log"
  shown <"$tmp/serve.log" | tee -a "$out/transcript.txt"
  note "server stopped exit=$code"
}

q() { sqlite3 -readonly "$db" "$1" 2>&1; }
has_table() { [[ "$(q "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='$1'")" == 1 ]]; }
pw() { has_table path_writes && q "SELECT COUNT(*) FROM path_writes" || echo 0; }
rs() { has_table records && q "SELECT COUNT(*) FROM records WHERE name='sdf.session.reasoning'" || echo 0; }
cursors() { has_table session_cursors && q "SELECT COUNT(*) FROM session_cursors" || echo 0; }

show_rows() {
  note "--- path_writes rows"
  has_table path_writes && q "SELECT agent, session_id, path FROM path_writes ORDER BY rowid" | shown | tee -a "$out/transcript.txt"
  note "--- sdf.session.reasoning rows (session.id, order, text start)"
  has_table records && q "SELECT session_id, json_extract(attributes_json,'\$.order'), replace(substr(json_extract(attributes_json,'\$.reasoning'),1,48),char(10),' ') FROM records WHERE name='sdf.session.reasoning' ORDER BY id" \
    | tee -a "$out/transcript.txt"
}

wait_rs() {
  for _ in $(seq 1 100); do
    [[ "$(rs)" -ge "$1" ]] && return 0
    sleep 0.1
  done
  return 1
}

wait_pw() {
  for _ in $(seq 1 100); do
    [[ "$(pw)" -ge "$1" ]] && return 0
    sleep 0.1
  done
  return 1
}

plant() {
  python3 "$here/drive-claude-thinking-fixture.py" "$1" "$transcript" "$session"
}

store_blob() {
  python3 - "$db" <<'PY'
import sqlite3, sys
db = sqlite3.connect("file:%s?mode=ro" % sys.argv[1], uri=True)
parts = []
for table, in db.execute("SELECT name FROM sqlite_master WHERE type='table'"):
    for row in db.execute("SELECT * FROM %s" % table):
        parts.append(" ".join("" if v is None else str(v) for v in row))
print("\n".join(parts))
PY
}

banned_in_store() {
  local blob
  blob=$(store_blob)
  for banned in "$prompt" "$assistant" "$tool_out" "$sig"; do
    if printf '%s' "$blob" | grep -F -- "$banned" >/dev/null; then
      fail "store kept transcript text $banned"
    fi
  done
}

case "$feature" in
three-blocks)
  start "serve before the transcript exists"
  plant three
  note "# planted \$HOME/.claude/projects/-tmp-proj/${session}.jsonl after start: three thinking blocks, the middle empty, plus one Write"
  wait_rs 2 || fail "live reader stored $(rs) reasoning rows, want 2"
  wait_pw 1 || fail "live reader stored $(pw) path_writes, want 1"
  sleep 5
  show_rows
  [[ "$(rs)" == 2 ]] || fail "after a second wait reasoning=$(rs), want 2"
  [[ "$(q "SELECT session_id FROM records WHERE name='sdf.session.reasoning' ORDER BY id")" == $session$'\n'$session ]] \
    || fail "session.id is not $session on both rows"
  [[ "$(q "SELECT json_extract(attributes_json,'\$.order') FROM records WHERE name='sdf.session.reasoning' ORDER BY id")" == $'0\n1' ]] \
    || fail "orders are not 0 then 1"
  [[ "$(q "SELECT json_extract(attributes_json,'\$.reasoning') FROM records WHERE name='sdf.session.reasoning' ORDER BY id")" == "$first"$'\n'"$second" ]] \
    || fail "stored thinking texts are not the two non-empty blocks in order"
  [[ "$(q "SELECT COUNT(*) FROM records WHERE name='sdf.session.reasoning' AND (dedup_key IS NULL OR dedup_key='')")" == 0 ]] \
    || fail "a reasoning row is missing dedup_key"
  q "SELECT path FROM path_writes" | grep -qx "$write_path" || fail "path_writes does not hold $write_path"
  banned_in_store
  note "re-read stored no new reasoning rows; prompt, assistant text, tool output, and signature are absent"
  stop
  pass
  ;;

cap-utf8)
  start "serve before the long thinking block"
  plant cap
  note "# planted one thinking value over 16 KB with a fake sk- token and a euro sign on the cap"
  wait_rs 1 || fail "live reader stored $(rs) reasoning rows, want 1"
  python3 - "$db" "$out" <<'PY'
import sqlite3, sys, pathlib
db = sqlite3.connect("file:%s?mode=ro" % sys.argv[1], uri=True)
row = db.execute("SELECT attributes_json FROM records WHERE name='sdf.session.reasoning'").fetchone()
if not row:
    raise SystemExit("no reasoning row")
import json
text = json.loads(row[0]).get("reasoning", "")
out = pathlib.Path(sys.argv[2])
raw = text.encode("utf-8")
(out / "stored-bytes.txt").write_text(
    "bytes=%d\nutf8=%s\nfffd=%s\nstarts_redacted=%s\nhas_euro=%s\nhas_tail=%s\nlast6=%s\n"
    % (
        len(raw),
        "yes" if raw.decode("utf-8") == text else "no",
        "yes" if "\ufffd" in text else "no",
        "yes" if text.startswith("<REDACTED>") else "no",
        "yes" if "€" in text else "no",
        "yes" if "TAIL" in text else "no",
        raw[-6:].hex(),
    )
)
secret = "sk-" + "ClaudeThinkFakeToken0123456789abcd"
blob = []
for table, in db.execute("SELECT name FROM sqlite_master WHERE type='table'"):
    for rec in db.execute("SELECT * FROM %s" % table):
        blob.append(" ".join("" if v is None else str(v) for v in rec))
joined = "\n".join(blob)
(out / "secret-in-store.txt").write_text("yes\n" if secret in joined else "no\n")
if len(raw) > 16384:
    raise SystemExit("stored thinking %d bytes, want at most 16384" % len(raw))
if "\ufffd" in text:
    raise SystemExit("stored thinking contains U+FFFD")
if "€" in text or "TAIL" in text:
    raise SystemExit("cap kept bytes past the UTF-8 boundary")
if secret in joined:
    raise SystemExit("secret-shaped token was stored")
if "<REDACTED>" not in text:
    raise SystemExit("thinking did not store the secret-shaped token as <REDACTED>")
PY
  note "--- stored thinking"
  cat "$out/stored-bytes.txt" | tee -a "$out/transcript.txt"
  note "secret-in-store=$(cat "$out/secret-in-store.txt")"
  stop
  pass
  ;;

signature)
  start "serve before the signed thinking block"
  plant one
  note "# planted one thinking block whose signature is $sig"
  wait_rs 1 || fail "live reader stored $(rs) reasoning rows, want 1"
  show_rows
  [[ "$(q "SELECT json_extract(attributes_json,'\$.reasoning') FROM records WHERE name='sdf.session.reasoning'")" == "$first" ]] \
    || fail "stored thinking is not the planted block"
  if store_blob | grep -F -- "$sig" >/dev/null; then
    fail "stored row contains the thinking signature"
  fi
  if q "SELECT attributes_json FROM records WHERE name='sdf.session.reasoning'" | grep -F -- '"signature"' >/dev/null; then
    fail "stored row has a signature attribute"
  fi
  note "store blob does not contain $sig"
  stop
  pass
  ;;

live-bookmark)
  plant history
  note "# planted historical transcript before start: two non-empty thinking blocks and one Write"
  start "first start bookmarks the existing file"
  sleep 5
  show_rows
  [[ "$(rs)" == 0 ]] || fail "startup stored $(rs) historical thinking rows, want 0"
  [[ "$(pw)" == 0 ]] || fail "startup stored $(pw) historical path_writes, want 0"
  [[ "$(cursors)" -ge 1 ]] || fail "startup saved no session cursor"
  python3 "$here/drive-claude-thinking-fixture.py" append-live "$transcript" "$session"
  note "# appended one thinking block after the bookmark"
  wait_rs 1 || fail "live reader stored $(rs) reasoning rows after append, want 1"
  sleep 3
  show_rows
  [[ "$(rs)" == 1 ]] || fail "after append reasoning=$(rs), want 1"
  got=$(q "SELECT json_extract(attributes_json,'\$.reasoning') FROM records WHERE name='sdf.session.reasoning'")
  [[ "$got" == "$live" ]] || fail "stored thinking is not the appended block"
  if q "SELECT attributes_json FROM records WHERE name='sdf.session.reasoning'" | grep -F -- "$hist_a" >/dev/null; then
    fail "live reader stored a historical thinking block from before the bookmark"
  fi
  if q "SELECT attributes_json FROM records WHERE name='sdf.session.reasoning'" | grep -F -- "$hist_b" >/dev/null; then
    fail "live reader stored a historical thinking block from before the bookmark"
  fi
  stop
  pass
  ;;

import-sessions)
  plant three
  note "# planted historical three-block transcript; no serve is running"
  run import-sessions --db "$db"
  [[ "$status" == 0 ]] || fail "first sdf import-sessions exited $status"
  show_rows
  [[ "$(rs)" == 2 ]] || fail "import-sessions stored $(rs) reasoning rows, want 2"
  [[ "$(q "SELECT json_extract(attributes_json,'\$.reasoning') FROM records WHERE name='sdf.session.reasoning' ORDER BY id")" == "$first"$'\n'"$second" ]] \
    || fail "import-sessions stored the wrong thinking texts"
  q "SELECT path FROM path_writes" | grep -qx "$write_path" || fail "import-sessions stored no path_writes row"
  first_n=$(rs)
  first_hash=$(q "SELECT session_id, json_extract(attributes_json,'\$.order'), json_extract(attributes_json,'\$.reasoning'), dedup_key FROM records WHERE name='sdf.session.reasoning' ORDER BY id")
  run import-sessions --db "$db"
  [[ "$status" == 0 ]] || fail "second sdf import-sessions exited $status"
  show_rows
  [[ "$(rs)" == "$first_n" ]] || fail "second import-sessions stored $(rs) reasoning rows, want $first_n"
  second_hash=$(q "SELECT session_id, json_extract(attributes_json,'\$.order'), json_extract(attributes_json,'\$.reasoning'), dedup_key FROM records WHERE name='sdf.session.reasoning' ORDER BY id")
  [[ "$second_hash" == "$first_hash" ]] || fail "second import-sessions changed the reasoning rows"
  pass
  ;;

docs)
  note "# reading docs/receiver.md, docs/agents.md, docs/summary.md, and CHANGELOG.md [Unreleased]"
  python3 - "$repo" "$out" <<'PY'
import pathlib, sys
root = pathlib.Path(sys.argv[1])
out = pathlib.Path(sys.argv[2])
files = [
    root / "docs" / "receiver.md",
    root / "docs" / "agents.md",
    root / "docs" / "summary.md",
    root / "CHANGELOG.md",
]
lines = []
for path in files:
    text = path.read_text(encoding="utf-8")
    if path.name == "CHANGELOG.md":
        start = text.find("## [Unreleased]")
        if start < 0:
            raise SystemExit("CHANGELOG.md has no [Unreleased] section")
        rest = text[start + len("## [Unreleased]"):]
        nxt = rest.find("\n## [")
        text = rest if nxt < 0 else rest[:nxt]
    lower = " ".join(text.lower().split())
    lines.append("%s claude=%s thinking=%s type=%s signature=%s unconfirmed=%s"
                 % (path.name,
                    "yes" if "claude" in lower else "no",
                    "yes" if "thinking" in lower else "no",
                    "yes" if "type" in lower else "no",
                    "yes" if "signature" in lower else "no",
                    "yes" if "shape was not confirmed" in lower else "no"))
    if "shape was not confirmed" in lower:
        raise SystemExit("%s still says the Claude Code thinking shape was not confirmed" % path.name)
    if "claude" not in lower or "thinking" not in lower:
        raise SystemExit("%s does not say Claude Code thinking is stored" % path.name)
    if not (("stored" in lower) or ("stores" in lower) or ("store" in lower)):
        raise SystemExit("%s does not say Claude Code thinking is stored" % path.name)
    if "type" not in lower or "thinking" not in lower or "signature" not in lower:
        raise SystemExit("%s does not name the confirmed thinking block shape" % path.name)
(out / "docs-check.txt").write_text("\n".join(lines) + "\n")
print("\n".join(lines))
PY
  cat "$out/docs-check.txt" | tee -a "$out/transcript.txt"
  pass
  ;;
esac
