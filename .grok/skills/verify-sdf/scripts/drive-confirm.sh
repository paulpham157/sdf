#!/bin/bash
# Drive one owner-confirm criterion and store the proof outside the repo.
# Requires VERIFY_SDF_BIN and VERIFY_SDF_EVIDENCE.
# Uses a temp git module and a temp --db. It does not open ~/.sdf.
set -euo pipefail

feature="${1:-}"
bin="${VERIFY_SDF_BIN:-}"
evidence="${VERIFY_SDF_EVIDENCE:-}"

if [[ -z "$feature" || -z "$bin" || -z "$evidence" ]]; then
  echo "usage: VERIFY_SDF_BIN=... VERIFY_SDF_EVIDENCE=... $0 <feature>" >&2
  exit 2
fi
if [[ ! -x "$bin" ]]; then
  echo "not an executable sdf binary: $bin" >&2
  exit 2
fi

case "$feature" in
  confirm-before|confirm-after|confirm-unconfirmed|confirm-closed|confirm-doc) ;;
  *)
    echo "unknown feature: $feature" >&2
    exit 2
    ;;
esac

out="$evidence/$feature"
mkdir -p "$out"
: >"$out/command.txt"
: >"$out/stdout.txt"
: >"$out/stderr.txt"
: >"$out/exit-code.txt"
rm -f "$out/result.txt"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

fail() {
  printf '%s\n' "$1" >"$out/result.txt"
  echo "$1" >&2
  exit 1
}

repo_root=$(cd "$(dirname "$0")/../../../.." && pwd)
repo=""
db="$tmp/decisions.sqlite"
status=0

export HOME="$tmp/home"
export GOCACHE="$tmp/gocache"
export GOMODCACHE="$tmp/gomod"
export GIT_CONFIG_GLOBAL=/dev/null
export GIT_CONFIG_NOSYSTEM=1
unset SDF_DB
mkdir -p "$HOME" "$GOCACHE" "$GOMODCACHE"

run() {
  local line
  line=$(printf '%q ' "$bin" "$@")
  line="${line% }"
  printf '%s\n' "$line" >>"$out/command.txt"
  printf '$ %s\n' "$line" >>"$out/stdout.txt"
  printf '$ %s\n' "$line" >>"$out/stderr.txt"
  set +e
  (cd "$repo" && "$bin" "$@") >"$tmp/stdout" 2>"$tmp/stderr"
  status=$?
  set -e
  cat "$tmp/stdout" >>"$out/stdout.txt"
  cat "$tmp/stderr" >>"$out/stderr.txt"
  printf '%s\n' "$status" >>"$out/exit-code.txt"
}

ok() {
  run "$@"
  [[ "$status" -eq 0 ]] || fail "$* exited $status, want 0"
}

want_verify() {
  local id="$1" code="$2" line="$3"
  run verify --decision "$id" --db "$db"
  [[ "$status" -eq "$code" ]] || fail "verify $id exit $status, want $code"
  local got
  got=$(cat "$tmp/stdout")
  [[ "$got" == "decision: ${line}" ]] || fail "verify $id stdout $got"
  if grep -F -e 'green' "$tmp/stdout" >/dev/null; then
    fail "verify $id printed green"
  fi
}

init_repo() {
  repo="$tmp/repo"
  mkdir -p "$repo/p"
  git -C "$repo" init -q -b main
  git -C "$repo" config user.email verify@example.com
  git -C "$repo" config user.name verify
  printf 'module example.com/trust\n\ngo 1.26\n' >"$repo/go.mod"
  printf 'package p\n\nfunc Answer() int {\n\tn := 0\n\treturn n\n}\n' >"$repo/p/answer.go"
  printf 'base\n' >"$repo/README"
  git -C "$repo" add .
  git -C "$repo" commit -q -m base
}

add() {
  local id="$1" kind="$2"
  ok decision add --db "$db" --id "$id" --statement "$id" --status "$kind" --decided-by ada
}

case "$feature" in
  confirm-before)
    init_repo
    add guess hypothesis
    want_verify guess 1 inactive
    ;;
  confirm-after)
    init_repo
    add guess hypothesis
    ok decision confirm --db "$db" --id guess
    [[ ! -s "$tmp/stdout" && ! -s "$tmp/stderr" ]] || fail "confirm printed output"
    want_verify guess 0 active
    ;;
  confirm-unconfirmed)
    init_repo
    add guess hypothesis
    add open hypothesis
    ok decision confirm --db "$db" --id guess
    [[ ! -s "$tmp/stdout" && ! -s "$tmp/stderr" ]] || fail "confirm printed output"
    want_verify open 1 inactive
    ;;
  confirm-closed)
    init_repo
    add old decision
    add aged decision
    add newer decision
    ok decision retract --db "$db" --id old --reason replaced
    ok decision link --db "$db" --relation supersedes --from decision:newer --to decision:aged
    ok decision confirm --db "$db" --id old
    ok decision confirm --db "$db" --id aged
    ok decision list --db "$db"
    grep -F 'old' "$tmp/stdout" | grep -F 'retracted' >/dev/null || fail "list did not show old retracted"
    grep -F 'aged' "$tmp/stdout" | grep -F 'superseded' >/dev/null || fail "list did not show aged superseded"
    want_verify old 1 inactive
    want_verify aged 1 inactive
    ;;
  confirm-doc)
    doc="$repo_root/docs/verify.md"
    [[ -f "$doc" ]] || fail "missing $doc"
    printf '%s\n' "grep -n -F -e 'An owner confirm' docs/verify.md" >>"$out/command.txt"
    set +e
    (cd "$repo_root" && grep -n -F -e 'An owner confirm' docs/verify.md) >"$tmp/stdout" 2>"$tmp/stderr"
    status=$?
    set -e
    cat "$tmp/stdout" >>"$out/stdout.txt"
    cat "$tmp/stderr" >>"$out/stderr.txt"
    printf '%s\n' "$status" >>"$out/exit-code.txt"
    [[ "$status" -eq 0 ]] || fail "docs/verify.md has no owner confirm line"
    grep -F 'same hypothesis id' "$tmp/stdout" >/dev/null || fail "doc line misses same hypothesis id"
    grep -F 'active' "$tmp/stdout" >/dev/null || fail "doc line misses active"
    grep -F 'retracted or superseded id stays inactive' "$tmp/stdout" >/dev/null || fail "doc line misses retracted or superseded"
    ;;
esac

printf 'pass\n' >"$out/result.txt"
