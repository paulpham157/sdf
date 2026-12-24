#!/bin/bash
# Drive one session-label, compare or reverts feature of the built sdf binary and store the proof outside the repo.
# Requires VERIFY_SDF_BIN and VERIFY_SDF_EVIDENCE, plus curl, jq, git and sqlite3 on PATH.
# Every sdf call runs with env -i, a temp HOME and a --db inside it. It never opens the real ~/.sdf.
# Sessions are seeded by POSTing the priced-session check case to a temp `sdf serve` on a spare port.
set -euo pipefail

feature="${1:-}"
bin="${VERIFY_SDF_BIN:-}"
evidence="${VERIFY_SDF_EVIDENCE:-}"
port="${VERIFY_SDF_PORT:-14318}"

if [[ -z "$feature" || -z "$bin" || -z "$evidence" ]]; then
  echo "usage: VERIFY_SDF_BIN=... VERIFY_SDF_EVIDENCE=... $0 <feature>" >&2
  exit 2
fi
if [[ ! -x "$bin" ]]; then
  echo "not an executable sdf binary: $bin" >&2
  exit 2
fi
for tool in curl jq git sqlite3; do
  command -v "$tool" >/dev/null || { echo "$tool is not on PATH" >&2; exit 2; }
done

case "$feature" in
  label-cap|label-no-content|compare-variants|compare-task-repeats|compare-parent-run|reverts-flagged|labels-docs) ;;
  *)
    echo "unknown feature: $feature" >&2
    exit 2
    ;;
esac

repo_root=$(git rev-parse --show-toplevel)
fixture="$repo_root/internal/check/testdata/cases/priced-session.json"
[[ -f "$fixture" ]] || { echo "missing fixture: $fixture" >&2; exit 2; }

out="$evidence/$feature"
mkdir -p "$out"
: >"$out/command.txt"
: >"$out/stdout.txt"
: >"$out/stderr.txt"
: >"$out/exit-code.txt"
rm -f "$out/result.txt" "$out/compare.json" "$out/reverts.json" "$out/store-dump.txt" "$out/git-log.txt" "$out/serve.log"

tmp=$(cd "$(mktemp -d)" && pwd -P)
serve_pid=""
cleanup() {
  if [[ -n "$serve_pid" ]]; then
    kill "$serve_pid" 2>/dev/null || true
    wait "$serve_pid" 2>/dev/null || true
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT
H="$tmp/h"
mkdir -p "$H"
DB="$H/telemetry.sqlite"

fail() {
  printf '%s\n' "$1" >"$out/result.txt"
  echo "$1" >&2
  exit 1
}

status=0
run() {
  printf 'sdf' >>"$out/command.txt"
  printf ' %q' "$@" >>"$out/command.txt"
  printf '\n' >>"$out/command.txt"
  printf '$ sdf %s\n' "$*" | tee -a "$out/stdout.txt" >>"$out/stderr.txt"
  set +e
  env -i HOME="$H" PATH="$PATH" "$bin" "$@" >"$tmp/stdout" 2>"$tmp/stderr"
  status=$?
  set -e
  cat "$tmp/stdout" >>"$out/stdout.txt"
  cat "$tmp/stderr" >>"$out/stderr.txt"
  printf 'exit %s\n' "$status" | tee -a "$out/stdout.txt" >>"$out/stderr.txt"
  printf '%s\n' "$status" >>"$out/exit-code.txt"
}

ok() {
  run "$@"
  [[ "$status" -eq 0 ]] || fail "sdf $* exited $status, want 0"
}

expect() {
  local want="$1"
  shift
  run "$@"
  [[ "$status" -eq "$want" ]] || fail "sdf $* exited $status, want $want"
}

has() {
  grep -qF -- "$2" "$1" || fail "$3"
}

hasnt() {
  if grep -qF -- "$2" "$1"; then fail "$3"; fi
}

seed() {
  if lsof -nP -iTCP:"$port" -sTCP:LISTEN >/dev/null 2>&1; then
    fail "port $port is in use; set VERIFY_SDF_PORT"
  fi
  printf 'sdf serve --port %s --db %s\n' "$port" "$DB" >>"$out/command.txt"
  env -i HOME="$H" PATH="$PATH" "$bin" serve --port "$port" --db "$DB" >"$out/serve.log" 2>&1 &
  serve_pid=$!
  local i
  for i in $(seq 1 50); do
    if curl -s -o /dev/null "http://127.0.0.1:$port/"; then break; fi
    sleep 0.1
  done
  local id code
  for id in "$@"; do
    jq -c '.otlp.body' "$fixture" | sed "s/priced-session/$id/g" >"$tmp/body.json"
    code=$(curl -s -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' --data-binary @"$tmp/body.json" "http://127.0.0.1:$port/v1/logs")
    printf 'POST /v1/logs session %s -> %s\n' "$id" "$code" >>"$out/serve.log"
    [[ "$code" == 200 ]] || fail "seeding $id returned HTTP $code"
  done
  kill "$serve_pid"
  wait "$serve_pid" 2>/dev/null || true
  serve_pid=""
}

compare_json() {
  ok compare --db "$DB" --prices bundled --json
  cp "$tmp/stdout" "$out/compare.json"
  [[ "$(jq -r .schema "$out/compare.json")" == sdf.compare/v1 ]] || fail "compare --json schema is not sdf.compare/v1"
}

dump_store() {
  local t
  : >"$out/store-dump.txt"
  for t in $(sqlite3 "$DB" "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'"); do
    printf '== %s\n' "$t" >>"$out/store-dump.txt"
    sqlite3 -header "$DB" "SELECT * FROM \"$t\"" >>"$out/store-dump.txt"
  done
}

git_env=(env -i HOME="$H" PATH="$PATH" GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0)

case "$feature" in
  label-cap)
    seed sess-label
    over=$(printf 'v%.0s' $(seq 1 65))
    expect 1 label --db "$DB" --session sess-label --variant "$over"
    has "$tmp/stderr" 64 "over-cap stderr does not name 64"
    has "$tmp/stderr" variant "over-cap stderr does not name variant"
    [[ ! -s "$tmp/stdout" ]] || fail "over-cap printed to stdout"
    expect 1 label --db "$DB" --session no-such-session --variant baseline
    has "$tmp/stderr" "unknown reference" "unknown session stderr lacks unknown reference"
    has "$tmp/stderr" no-such-session "unknown session stderr does not name the id"
    ok64=$(printf 'a%.0s' $(seq 1 64))
    ok label --db "$DB" --session sess-label --variant "$ok64" --gate pass
    [[ ! -s "$tmp/stdout" && ! -s "$tmp/stderr" ]] || fail "a 64-character label printed output"
    dump_store
    has "$out/store-dump.txt" "$ok64" "the 64-character variant is not in the store"
    hasnt "$out/store-dump.txt" "$over" "the 65-character variant reached the store"
    ;;
  label-no-content)
    seed sess-label
    prompt=SECRET-PROMPT-TEXT-ticket-567
    tool=SECRET-TOOL-TEXT-ticket-567
    expect 2 label --db "$DB" --session sess-label --prompt "$prompt" --tool "$tool"
    has "$tmp/stderr" "unrecognized arguments" "--prompt was not rejected as unrecognized arguments"
    ok label --db "$DB" --session sess-label --variant baseline --harness abc123 --task ticket-567 --trial 1
    dump_store
    has "$out/store-dump.txt" baseline "the variant is not in the store"
    has "$out/store-dump.txt" abc123 "the harness is not in the store"
    hasnt "$out/store-dump.txt" "$prompt" "the store holds the prompt text"
    hasnt "$out/store-dump.txt" "$tool" "the store holds the tool text"
    ;;
  compare-variants)
    seed sess-base sess-skill
    ok label --db "$DB" --session sess-base --variant baseline --harness h-base --task ticket-567 --trial 1 --gate fail
    ok label --db "$DB" --session sess-skill --variant with-skill --harness h-skill --task ticket-567 --trial 1 --gate pass
    ok compare --db "$DB" --prices bundled
    for want in baseline with-skill 0.011988 unknown; do
      has "$tmp/stdout" "$want" "compare text lacks $want"
    done
    compare_json
    [[ "$(jq -r '[.variants[] | select(.variant == "baseline" or .variant == "with-skill") | "\(.sessions) \(.cost_usd) \(.merge_outcome)"] | unique | join(",")' "$out/compare.json")" == "1 0.011988 unknown" ]] ||
      fail "the two variants do not each show 1 session, cost 0.011988, merge unknown"
    [[ "$(jq '[.variants[].variant] | length' "$out/compare.json")" == 2 ]] || fail "want two variant rows"
    ;;
  compare-task-repeats)
    seed sess-t1 sess-t2
    ok label --db "$DB" --session sess-t1 --variant with-skill --task ticket-567 --trial 1 --gate pass
    ok label --db "$DB" --session sess-t2 --variant with-skill --task ticket-567 --trial 2 --gate fail
    ok compare --db "$DB" --prices bundled
    has "$tmp/stdout" ticket-567 "compare text lacks the task"
    has "$tmp/stdout" "ticket-567 with-skill count=2" "compare text lacks the repeat count"
    has "$tmp/stdout" "wilson95_low=0.094531" "compare text lacks the Wilson low bound"
    has "$tmp/stdout" "wilson95_high=0.905469" "compare text lacks the Wilson high bound"
    compare_json
    row=$(jq -c '.tasks[] | select(.task == "ticket-567" and .variant == "with-skill")' "$out/compare.json")
    [[ "$(jq -r .count <<<"$row")" == 2 ]] || fail "repeat count is not 2: $row"
    [[ "$(jq -r '.wilson95.low != null and .wilson95.high != null and .wilson95.low < 0.5 and .wilson95.high > 0.5' <<<"$row")" == true ]] ||
      fail "the task row has no Wilson interval around 1/2: $row"
    ;;
  compare-parent-run)
    seed sess-test sess-impl sess-other
    ok label --db "$DB" --session sess-test --variant baseline --parent-run run-567 --phase test --task ticket-567 --trial 1 --gate pass
    ok label --db "$DB" --session sess-impl --variant baseline --parent-run run-567 --phase implement --task ticket-567 --trial 1 --gate pass
    ok label --db "$DB" --session sess-other --variant baseline --parent-run run-other --phase test --task other --trial 1 --gate pass
    ok compare --db "$DB" --prices bundled
    has "$tmp/stdout" run-567 "compare text lacks the parent run"
    compare_json
    [[ "$(jq -r '.parent_runs[] | select(.parent_run == "run-567") | "\(.sessions) \(.cost_usd)"' "$out/compare.json")" == "2 0.023976" ]] ||
      fail "run-567 is not 2 sessions at 0.023976"
    [[ "$(jq -r '.parent_runs[] | select(.parent_run == "run-other") | "\(.sessions) \(.cost_usd)"' "$out/compare.json")" == "1 0.011988" ]] ||
      fail "run-other is not 1 session at 0.011988"
    ;;
  reverts-flagged)
    seed sess-revert sess-kept
    R="$tmp/repo"
    mkdir -p "$R"
    "${git_env[@]}" git -C "$R" init -q
    "${git_env[@]}" git -C "$R" config user.email sdf-verify@example.com
    "${git_env[@]}" git -C "$R" config user.name "sdf verify"
    "${git_env[@]}" git -C "$R" config commit.gpgsign false
    for s in sess-revert sess-kept; do
      printf '%s\n' "$s" >"$R/$s.txt"
      "${git_env[@]}" git -C "$R" add "$s.txt"
      "${git_env[@]}" git -C "$R" commit -q -m "change for $s" -m "SDF-Session: $s"
    done
    reverted=$("${git_env[@]}" git -C "$R" rev-list -n1 --grep 'SDF-Session: sess-revert' HEAD)
    kept=$("${git_env[@]}" git -C "$R" rev-list -n1 --grep 'SDF-Session: sess-kept' HEAD)
    "${git_env[@]}" git -C "$R" revert --no-edit "$reverted" >/dev/null
    "${git_env[@]}" git -C "$R" log --format='%H %ad%n%B' --date=iso >"$out/git-log.txt"
    ok label --db "$DB" --session sess-revert --variant baseline --task ticket-567 --trial 1
    ok label --db "$DB" --session sess-kept --variant baseline --task ticket-567 --trial 2
    ok reverts --db "$DB" --repo "$R"
    ok reverts --db "$DB" --repo "$R" --json
    cp "$tmp/stdout" "$out/reverts.json"
    [[ "$(jq -r .schema "$out/reverts.json")" == sdf.reverts/v1 ]] || fail "reverts --json schema is not sdf.reverts/v1"
    [[ "$(jq -r --arg s "$reverted" '.commits[] | select(.sha == $s) | "\(.session_id) \(.reverted) \(.within_30_days)"' "$out/reverts.json")" == "sess-revert true true" ]] ||
      fail "the reverted commit is not flagged reverted within 30 days"
    [[ "$(jq -r --arg s "$kept" '.commits[] | select(.sha == $s) | "\(.session_id) \(.reverted) \(.within_30_days)"' "$out/reverts.json")" == "sess-kept false false" ]] ||
      fail "the kept commit is flagged"
    ;;
  labels-docs)
    {
      printf '== docs/compare.md\n'
      grep -nE '^#|64 characters|sdf\.compare/v1|sdf\.reverts/v1|Wilson' "$repo_root/docs/compare.md"
      printf '== CHANGELOG.md [Unreleased]\n'
      grep -n -m1 '^## \[Unreleased\]' "$repo_root/CHANGELOG.md"
      grep -nF 'sdf label`, `sdf compare`, and `sdf reverts`' "$repo_root/CHANGELOG.md"
      printf '== mkdocs.yml\n'
      grep -nF 'compare.md' "$repo_root/mkdocs.yml"
    } >"$out/stdout.txt" || fail "a docs, changelog or mkdocs line is missing"
    ok --help
    for c in label compare reverts; do
      grep -q "^  $c " "$tmp/stdout" || fail "sdf --help does not list $c"
    done
    ;;
esac

printf 'pass\n' >"$out/result.txt"
