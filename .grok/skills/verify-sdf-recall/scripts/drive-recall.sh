#!/bin/bash
# Drive one sdf-recall feature and store the proof outside the repo.
# Requires VERIFY_SDF_RECALL_EVIDENCE. Command features also require
# VERIFY_SDF_RECALL_BIN. recall-workflow and issue-open require
# VERIFY_SDF_RECALL_BASE.
set -euo pipefail

feature="${1:-}"
root="${VERIFY_SDF_RECALL_ROOT:-$(pwd)}"
evidence="${VERIFY_SDF_RECALL_EVIDENCE:-}"
bin="${VERIFY_SDF_RECALL_BIN:-}"
base="${VERIFY_SDF_RECALL_BASE:-}"
server_py="$root/.grok/skills/verify-sdf-recall/scripts/drive-judge-server.py"

if [[ -z "$feature" || -z "$evidence" ]]; then
  echo "usage: VERIFY_SDF_RECALL_BIN=... VERIFY_SDF_RECALL_EVIDENCE=... $0 <feature>" >&2
  exit 2
fi

case "$feature" in
  judge-skip|judge-no-fallback|judge-call|judge-key-env|recall-doc|recall-workflow|recall-tests|issue-open) ;;
  *)
    echo "unknown feature: $feature" >&2
    exit 2
    ;;
esac

out="$evidence/$feature"
mkdir -p "$out"
tmp=$(mktemp -d)
home="$tmp/home"
work="$tmp/work"
mkdir -p "$home" "$work"
server_pids=()
key=""
vendor_key=""
reqlog=""
repo_out_absent=0

cleanup() {
  local pid
  for pid in "${server_pids[@]+"${server_pids[@]}"}"; do
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  done
  rm -rf "$tmp"
}
trap cleanup EXIT

fail() {
  printf '%s\n' "$1" >"$out/result.txt"
  save_side
  redact_tree
  echo "$1" >&2
  exit 1
}

save_side() {
  if [[ -n "$reqlog" && -f "$reqlog" ]]; then
    cp "$reqlog" "$out/requests.txt"
    local n
    n=$(grep -c '^POST ' "$out/requests.txt" || true)
    printf '%s\n' "$n" >"$out/request-count.txt"
  fi
}

redact_tree() {
  python3 - "$out" "$key" "$vendor_key" <<'PY'
import pathlib, sys
root, key, vendor = sys.argv[1:]
for path in pathlib.Path(root).rglob("*"):
    if not path.is_file():
        continue
    data = path.read_bytes()
    if b"\0" in data[:4096]:
        continue
    text = data.decode("utf-8", "replace")
    new = text
    if key:
        new = new.replace(key, "<REDACTED>")
    if vendor:
        new = new.replace(vendor, "<REDACTED>")
    if new != text:
        path.write_text(new)
PY
}

need_bin() {
  if [[ ! -x "$bin" ]]; then
    echo "VERIFY_SDF_RECALL_BIN is not an executable: $bin" >&2
    exit 2
  fi
}

need_base() {
  if [[ -z "$base" ]]; then
    echo "VERIFY_SDF_RECALL_BASE is empty" >&2
    exit 2
  fi
}

new_keys() {
  key="verify-$(python3 -c 'import secrets; print(secrets.token_hex(8))')"
  vendor_key="vendor-$(python3 -c 'import secrets; print(secrets.token_hex(8))')"
}

wait_file() {
  local f="$1" i
  for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20 21 22 23 24 25 26 27 28 29 30; do
    if [[ -s "$f" ]]; then
      return 0
    fi
    sleep 0.05
  done
  fail "server did not write a port"
}

start_server() {
  local portfile="$1"
  reqlog="$tmp/requests.log"
  : >"$reqlog"
  VERIFY_JUDGE_KEY="$key" python3 "$server_py" "$portfile" "$reqlog" &
  server_pids+=($!)
  wait_file "$portfile"
}

write_deny_profile() {
  profile="$tmp/sandbox.sb"
  printf '%s\n' '(version 1)' '(allow default)' '(deny network*)' >"$profile"
  cp "$profile" "$out/sandbox.txt"
}

write_localhost_profile() {
  local port="$1"
  profile="$tmp/sandbox.sb"
  printf '%s\n' '(version 1)' '(allow default)' '(deny network*)' \
    "(allow network-outbound (remote tcp \"localhost:${port}\"))" >"$profile"
  cp "$profile" "$out/sandbox.txt"
}

note_repo_out() {
  repo_out_absent=0
  if [[ ! -e "$root/sdf-recall-out" ]]; then
    repo_out_absent=1
  fi
}

check_repo_out() {
  if [[ "$repo_out_absent" -eq 1 && -e "$root/sdf-recall-out" ]]; then
    rm -rf "$root/sdf-recall-out"
    fail "command wrote sdf-recall-out in the repo"
  fi
}

# Globals with_key, with_vendor, use_sandbox are yes or no.
run_env() {
  local -a envcmd
  {
    printf '%q ' "$bin" "$@"
    printf '\n'
  } >"$out/command.txt"
  {
    echo "HOME=temp"
    echo "TMPDIR=temp"
    if [[ "$with_key" == "yes" ]]; then
      echo "SDF_RECALL_API_KEY=<REDACTED>"
    else
      echo "SDF_RECALL_API_KEY=unset"
    fi
    if [[ "$with_vendor" == "yes" ]]; then
      echo "TOKENROUTER_API_KEY=<REDACTED>"
    else
      echo "TOKENROUTER_API_KEY=unset"
    fi
    if [[ "$use_sandbox" == "yes" ]]; then
      echo "network=sandbox-exec"
    else
      echo "network=open"
    fi
  } >"$out/env.txt"
  envcmd=(env -i HOME="$home" TMPDIR="$home" PATH="/usr/bin:/bin")
  if [[ "$with_key" == "yes" ]]; then
    envcmd+=(SDF_RECALL_API_KEY="$key")
  fi
  if [[ "$with_vendor" == "yes" ]]; then
    envcmd+=(TOKENROUTER_API_KEY="$vendor_key")
  fi
  if [[ "$use_sandbox" == "yes" ]]; then
    envcmd+=(sandbox-exec -f "$profile")
  fi
  set +e
  (
    cd "$work"
    "${envcmd[@]}" "$bin" "$@"
  ) >"$out/stdout.txt" 2>"$out/stderr.txt"
  status=$?
  set -e
  printf '%s\n' "$status" >"$out/exit-code.txt"
}

require_line() {
  local file="$1" line="$2"
  if ! grep -F -q -- "$line" "$file"; then
    fail "missing line in $(basename "$file"): $line"
  fi
}

forbid_line() {
  local file="$1" line="$2"
  if grep -F -q -- "$line" "$file"; then
    fail "forbidden text in $(basename "$file"): $line"
  fi
}

reject_leaks() {
  local f
  for f in "$out/stdout.txt" "$out/stderr.txt" "$out/command.txt" "$out/env.txt"; do
    [[ -f "$f" ]] || continue
    if [[ -n "$key" ]] && grep -F -q -- "$key" "$f"; then
      fail "judge key appeared in $(basename "$f")"
    fi
    if [[ -n "$vendor_key" ]] && grep -F -q -- "$vendor_key" "$f"; then
      fail "vendor key appeared in $(basename "$f")"
    fi
  done
}

probe_open() {
  local port="$1" code
  code=$(/usr/bin/curl -sS -o "$out/network-open-body.txt" -w '%{http_code}' --max-time 2 "http://127.0.0.1:${port}/")
  printf '%s\n' "$code" >"$out/network-open-http.txt"
  [[ "$code" == "200" ]] || fail "open curl http $code"
}

probe_denied() {
  local port="$1" label="$2" code status
  set +e
  code=$(env -i HOME="$home" PATH="/usr/bin:/bin" sandbox-exec -f "$profile" \
    /usr/bin/curl -sS -o "$out/${label}-body.txt" -w '%{http_code}' --max-time 2 \
    "http://127.0.0.1:${port}/" 2>"$out/${label}-stderr.txt")
  status=$?
  set -e
  printf '%s\n' "$status" >"$out/${label}-exit.txt"
  printf '%s\n' "$code" >"$out/${label}-http.txt"
  [[ "$status" -ne 0 ]] || fail "sandbox allowed a connection to port $port"
}

probe_allowed() {
  local port="$1" code status
  set +e
  code=$(env -i HOME="$home" PATH="/usr/bin:/bin" sandbox-exec -f "$profile" \
    /usr/bin/curl -sS -o "$out/network-allowed-body.txt" -w '%{http_code}' --max-time 2 \
    "http://127.0.0.1:${port}/" 2>"$out/network-allowed-stderr.txt")
  status=$?
  set -e
  printf '%s\n' "$status" >"$out/network-allowed-exit.txt"
  printf '%s\n' "$code" >"$out/network-allowed-http.txt"
  [[ "$status" -eq 0 && "$code" == "200" ]] || fail "sandbox blocked the judge port"
}

write_case() {
  local dir="$1"
  mkdir -p "$dir"
  python3 - "$dir/reject.json" <<'PY'
import json, sys
body = {
    "schema": "sdf.decision.recall.case/v1",
    "agent": "pi",
    "scenario": "reject",
    "run": 0,
    "case": {
        "scenario": "reject",
        "labels": {
            "decisions": [{
                "id": "stay-on-sqlite",
                "statement": "Keep the collector store in SQLite.",
                "status": "decision",
            }],
            "links": [],
        },
        "recorded": {
            "decisions": [{
                "id": "stay-sqlite",
                "statement": "The collector store stays on SQLite.",
                "status": "decision",
            }],
            "links": [],
        },
        "deterministic": {
            "matched_decisions": [],
            "missed_decisions": ["stay-on-sqlite"],
            "false_decisions": ["stay-sqlite"],
            "missed_links": [],
            "false_links": [],
        },
    },
}
with open(sys.argv[1], "w", encoding="utf-8") as fh:
    json.dump(body, fh)
    fh.write("\n")
PY
}

finish() {
  save_side
  reject_leaks
  check_repo_out
  redact_tree
  printf 'pass\n' >"$out/result.txt"
}

git -C "$root" rev-parse HEAD >"$out/head.txt"

case "$feature" in
  judge-skip)
    need_bin
    new_keys
    note_repo_out
    portfile="$tmp/port"
    start_server "$portfile"
    port=$(cat "$portfile")
    write_deny_profile
    probe_open "$port"
    probe_denied "$port" network-denied
    printf '%s\n' 'go run ./cmd/sdf-recall --judge' >"$out/user-command.txt"
    with_key=no
    with_vendor=no
    use_sandbox=yes
    run_env --judge
    [[ "$status" -eq 0 ]] || fail "sdf-recall --judge exited $status"
    require_line "$out/stderr.txt" "sdf-recall: skipped, judge base URL and SDF_RECALL_API_KEY are unset"
    forbid_line "$out/stdout.txt" "tokenrouter.com"
    forbid_line "$out/stderr.txt" "tokenrouter.com"
    forbid_line "$out/stdout.txt" "api.tokenrouter.com"
    forbid_line "$out/stderr.txt" "api.tokenrouter.com"
    finish
    ;;
  judge-no-fallback)
    need_bin
    new_keys
    note_repo_out
    portfile="$tmp/port"
    start_server "$portfile"
    port=$(cat "$portfile")
    write_deny_profile
    probe_open "$port"
    probe_denied "$port" network-denied
    printf '%s\n' 'go run ./cmd/sdf-recall --judge' >"$out/user-command.txt"
    with_key=yes
    with_vendor=no
    use_sandbox=yes
    run_env --judge
    [[ "$status" -eq 0 ]] || fail "sdf-recall --judge with a key and no base URL exited $status"
    require_line "$out/stderr.txt" "sdf-recall: skipped, judge base URL is unset"
    forbid_line "$out/stdout.txt" "tokenrouter.com"
    forbid_line "$out/stderr.txt" "tokenrouter.com"
    forbid_line "$out/stdout.txt" "api.tokenrouter.com"
    forbid_line "$out/stderr.txt" "api.tokenrouter.com"
    finish
    ;;
  judge-call)
    need_bin
    new_keys
    note_repo_out
    portfile="$tmp/port"
    start_server "$portfile"
    port=$(cat "$portfile")
    otherfile="$tmp/other-port"
    otherlog="$tmp/other-requests.log"
    : >"$otherlog"
    VERIFY_JUDGE_KEY="$key" python3 "$server_py" "$otherfile" "$otherlog" &
    server_pids+=($!)
    wait_file "$otherfile"
    other=$(cat "$otherfile")
    write_localhost_profile "$port"
    probe_open "$port"
    probe_allowed "$port"
    probe_denied "$other" network-denied
    write_case "$work/cases"
    printf '%s\n' "go run ./cmd/sdf-recall --judge-cases <cases> --judge-base-url http://127.0.0.1:${port}/v1 --judge-model model-under-test --json" >"$out/user-command.txt"
    with_key=yes
    with_vendor=no
    use_sandbox=yes
    run_env --judge-cases "$work/cases" --judge-base-url "http://127.0.0.1:${port}/v1" --judge-model model-under-test --json --out "$work/out"
    [[ "$status" -eq 0 ]] || fail "localhost judge exited $status"
    save_side
    require_line "$out/stdout.txt" "rejection_recorded"
    require_line "$out/stdout.txt" "model-under-test"
    require_line "$out/requests.txt" "POST /v1/chat/completions model=model-under-test authorization=Bearer <REDACTED>"
    posts=$(grep -c '^POST ' "$out/requests.txt" || true)
    [[ "$posts" -eq 1 ]] || fail "judge POST count $posts"
    forbid_line "$out/stdout.txt" "tokenrouter.com"
    forbid_line "$out/stderr.txt" "tokenrouter.com"
    finish
    ;;
  judge-key-env)
    need_bin
    new_keys
    note_repo_out
    portfile="$tmp/port"
    start_server "$portfile"
    port=$(cat "$portfile")
    write_deny_profile
    probe_open "$port"
    probe_denied "$port" network-denied
    write_case "$work/cases"
    printf '%s\n' "go run ./cmd/sdf-recall --judge-cases <cases> --judge-base-url http://127.0.0.1:${port}/v1 --judge-model model-under-test" >"$out/user-command.txt"
    with_key=no
    with_vendor=yes
    use_sandbox=yes
    run_env --judge-cases "$work/cases" --judge-base-url "http://127.0.0.1:${port}/v1" --judge-model model-under-test --out "$work/out"
    [[ "$status" -eq 2 ]] || fail "vendor key env exited $status, want 2"
    save_side
    require_line "$out/stderr.txt" "sdf-recall: judge requires SDF_RECALL_API_KEY"
    forbid_line "$out/stderr.txt" "TOKENROUTER_API_KEY"
    forbid_line "$out/stdout.txt" "tokenrouter.com"
    forbid_line "$out/stderr.txt" "tokenrouter.com"
    [[ "$(cat "$out/request-count.txt")" -eq 0 ]] || fail "vendor key env sent a judge request"
    finish
    ;;
  recall-doc)
    set +e
    python3 - "$root/docs/recall.md" "$out" <<'PY'
import pathlib, re, sys
src = pathlib.Path(sys.argv[1]).read_text()
out = pathlib.Path(sys.argv[2])
lines = src.splitlines()
start = next(i for i, line in enumerate(lines) if line == "## LLM judge")
end = next((i for i in range(start + 1, len(lines)) if lines[i].startswith("## ")), len(lines))
excerpt = "\n".join("%d:%s" % (i + 1, lines[i]) for i in range(start, end)) + "\n"
(out / "excerpt.txt").write_text(excerpt)
forbidden = [
    re.compile(r"(?i)default[^\n.]{0,80}TOKENROUTER_API_KEY"),
    re.compile(r"(?i)TOKENROUTER_API_KEY[^\n.]{0,40}default"),
    re.compile(r"(?i)default[^\n.]{0,120}api\.tokenrouter\.com"),
    re.compile(r"(?i)defaults to[^\n.]{0,80}deepseek/deepseek-v4\.1-flash-1017-free"),
    re.compile(r"model id defaults to `deepseek/deepseek-v4\.1-flash-1017-free`"),
    re.compile(r"else `https://api\.tokenrouter\.com"),
]
hits = [p.pattern for p in forbidden if p.search(src)]
need = [
    "SDF_RECALL_API_KEY",
    "only when the caller sets the base URL",
    "TOKENROUTER_API_KEY` is read only when the",
    "There is no default base and no baked-in model id.",
    "--judge-base-url` is an `https` URL, or an `http` URL on localhost.",
]
missing = [s for s in need if s not in src]
host = src.lower().count("api.tokenrouter.com")
report = []
if hits:
    report.append("forbidden: " + " | ".join(hits))
if missing:
    report.append("missing: " + " | ".join(missing))
report.append("api.tokenrouter.com count: %d" % host)
(out / "checks.txt").write_text("\n".join(report) + "\n")
if hits or missing:
    sys.exit(1)
PY
    status=$?
    set -e
    printf '%s\n' "python3 read docs/recall.md" >"$out/command.txt"
    printf '%s\n' "$status" >"$out/exit-code.txt"
    [[ "$status" -eq 0 ]] || fail "docs/recall.md still presents a required vendor setup"
    : >"$out/stdout.txt"
    cp "$out/excerpt.txt" "$out/stdout.txt"
    : >"$out/stderr.txt"
    finish
    ;;
  recall-workflow)
    need_base
    set +e
    git -C "$root" diff --exit-code "$base" HEAD -- .github/workflows/recall-live.yml >"$out/stdout.txt" 2>"$out/stderr.txt"
    status=$?
    set -e
    printf '%s\n' "$status" >"$out/exit-code.txt"
    printf '%s\n' "git diff --exit-code $base HEAD -- .github/workflows/recall-live.yml" >"$out/command.txt"
    [[ "$status" -eq 0 ]] || fail "recall-live.yml differs from $base"
    [[ ! -s "$out/stdout.txt" ]] || fail "recall-live.yml diff is not empty"
    finish
    ;;
  recall-tests)
    note_repo_out
    set +e
    env -u SDF_RECALL_API_KEY -u TOKENROUTER_API_KEY \
      -u SDF_RECALL_BASE_URL -u SDF_RECALL_OPENAI_BASE_URL -u SDF_RECALL_ANTHROPIC_BASE_URL \
      -u SDF_RECALL_JUDGE_BASE_URL -u SDF_RECALL_JUDGE_KEY_ENV -u SDF_RECALL_JUDGE \
      -u SDF_RECALL_JUDGE_MODEL -u SDF_RECALL_JUDGE_PROVIDER -u SDF_RECALL_MODEL \
      HOME="$home" TMPDIR="$home" CGO_ENABLED=0 \
      go test ./internal/decision/recall/... >"$out/stdout.txt" 2>"$out/stderr.txt"
    status=$?
    set -e
    printf '%s\n' "$status" >"$out/exit-code.txt"
    printf '%s\n' "CGO_ENABLED=0 go test ./internal/decision/recall/..." >"$out/command.txt"
    [[ "$status" -eq 0 ]] || fail "recall tests exited $status"
    require_line "$out/stdout.txt" "ok  	github.com/paulpham157/sdf/internal/decision/recall"
    require_line "$out/stdout.txt" "ok  	github.com/paulpham157/sdf/internal/decision/recall/judge"
    require_line "$out/stdout.txt" "ok  	github.com/paulpham157/sdf/internal/decision/recall/live"
    finish
    ;;
  issue-open)
    need_base
    git -C "$root" log --format='%s%n%b%n---' "$base"..HEAD >"$out/log.txt"
    git -C "$root" diff -U1 "$base" HEAD -- CHANGELOG.md >"$out/changelog.diff"
    set +e
    python3 - "$out/log.txt" "$out/changelog.diff" "$root/CHANGELOG.md" "$out/scan.txt" <<'PY'
import pathlib, re, sys
log, diff, changelog, dest = map(pathlib.Path, sys.argv[1:])
added = "\n".join(line[1:] for line in diff.read_text().splitlines() if line.startswith("+") and not line.startswith("+++"))
text = log.read_text() + "\n" + added
# "does not close #284" is skipped below. A closing keyword is close/fix/resolve #284.
pat = re.compile(
    r"(?i)(?<![\w])(?:closes|closed|close|fixes|fixed|fix|resolves|resolved|resolve)\s*:?\s+#284\b"
)
hits = []
for line in text.splitlines():
    if re.search(r"(?i)\bnot\s+close", line):
        continue
    if pat.search(line):
        hits.append(line)
body = changelog.read_text()
shown = [line for line in body.splitlines() if "does not close" in line and "284" in line]
report = []
if hits:
    report.append("closing keyword:")
    report.extend(hits)
else:
    report.append("no closing keyword for #284")
if not shown:
    report.append("changelog has no 'does not close' line for 284")
else:
    report.append(shown[0])
dest.write_text("\n".join(report) + "\n")
if hits or not shown:
    sys.exit(1)
PY
    status=$?
    set -e
    printf '%s\n' "git log $base..HEAD and CHANGELOG.md" >"$out/command.txt"
    printf '%s\n' "$status" >"$out/exit-code.txt"
    cp "$out/scan.txt" "$out/stdout.txt"
    : >"$out/stderr.txt"
    [[ "$status" -eq 0 ]] || fail "range closes #284 or the changelog omits the open line"
    finish
    ;;
esac
