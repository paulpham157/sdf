#!/bin/bash
# Drive one sdf verify working-tree feature and store the proof outside the repo.
# Requires VERIFY_SDF_BIN and VERIFY_SDF_EVIDENCE.
# Uses a temp git module and a temp --db. It does not open ~/.sdf or the repo database.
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
  trust-missing|trust-inactive|trust-red|trust-green|trust-unscored-text|trust-unscored-compile|trust-reject-old) ;;
  *)
    echo "unknown feature: $feature" >&2
    exit 2
    ;;
esac

out="$evidence/$feature"
mkdir -p "$out"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

fail() {
  printf '%s\n' "$1" >"$out/result.txt"
  echo "$1" >&2
  exit 1
}

export GOCACHE="$tmp/gocache"
export GOMODCACHE="$tmp/gomod"
mkdir -p "$GOCACHE" "$GOMODCACHE"

db="$tmp/decisions.sqlite"
repo="$tmp/repo"

seed_decisions() {
  "$bin" decision add --db "$db" --id live --statement "Keep the yardstick." --status decision --decided-by ada >/dev/null
  "$bin" decision add --db "$db" --id guess --statement "Maybe." --status hypothesis --decided-by ada >/dev/null
  "$bin" decision add --db "$db" --id old --statement "Dropped." --status decision --decided-by ada >/dev/null
  "$bin" decision retract --db "$db" --id old --reason replaced >/dev/null
}

init_repo() {
  mkdir -p "$repo/p"
  git -C "$repo" init -q
  git -C "$repo" config user.email verify@example.com
  git -C "$repo" config user.name verify
  cat >"$repo/go.mod" <<'EOF'
module example.com/trust

go 1.26
EOF
  cat >"$repo/p/answer.go" <<'EOF'
package p

func Answer() int {
	n := 0
	return n
}
EOF
  printf 'base\n' >"$repo/README"
}

write_test() {
  local want="$1"
  cat >"$repo/p/answer_test.go" <<EOF
package p

import "testing"

func TestAnswer(t *testing.T) {
	if Answer() != ${want} {
		t.Fatal(Answer())
	}
}
EOF
}

commit_base() {
  git -C "$repo" add .
  git -C "$repo" commit -q -m base
}

dirty_red() {
  awk 'BEGIN{inserted=0} { if (!inserted && $0 ~ /^	return n$/) { print "	n = 1"; inserted=1 } print }' \
    "$repo/p/answer.go" >"$repo/p/answer.go.tmp"
  mv "$repo/p/answer.go.tmp" "$repo/p/answer.go"
}

dirty_green() {
  cat >>"$repo/p/answer.go" <<'EOF'

func Unused() int { return 1 }
EOF
}

dirty_text() {
  printf 'changed\n' >"$repo/README"
}

dirty_compile() {
  awk '{ if ($0 ~ /^	return n$/) print "	return n + 0"; else print }' \
    "$repo/p/answer.go" >"$repo/p/answer.go.tmp"
  mv "$repo/p/answer.go.tmp" "$repo/p/answer.go"
}

args=("$bin" verify)
case "$feature" in
  trust-reject-old)
    args+=("0123abcd" --task acc --db "$db")
    ;;
  trust-missing)
    seed_decisions
    init_repo
    write_test 0
    commit_base
    args+=(--decision nosuch --db "$db")
    ;;
  trust-inactive)
    seed_decisions
    init_repo
    write_test 0
    commit_base
    args+=(--decision guess --db "$db")
    ;;
  trust-red)
    seed_decisions
    init_repo
    write_test 1
    commit_base
    dirty_red
    args+=(--decision live --db "$db")
    ;;
  trust-green)
    seed_decisions
    init_repo
    write_test 0
    commit_base
    dirty_green
    args+=(--decision live --db "$db")
    ;;
  trust-unscored-text)
    seed_decisions
    init_repo
    write_test 0
    commit_base
    dirty_text
    args+=(--decision live --db "$db")
    ;;
  trust-unscored-compile)
    seed_decisions
    init_repo
    write_test 0
    commit_base
    dirty_compile
    args+=(--decision live --db "$db")
    ;;
esac

printf '%q ' "${args[@]}" >"$out/command.txt"
printf '\n' >>"$out/command.txt"

before=""
watch=""
if [[ -d "$repo" ]]; then
  case "$feature" in
    trust-red|trust-green|trust-unscored-compile) watch="$repo/p/answer.go" ;;
    trust-unscored-text) watch="$repo/README" ;;
  esac
  if [[ -n "$watch" ]]; then
    before=$(shasum -a 256 "$watch" | awk 'NR==1{print $1}')
  fi
fi

set +e
if [[ -d "$repo" ]]; then
  (cd "$repo" && "${args[@]}") >"$out/stdout.txt" 2>"$out/stderr.txt"
else
  "${args[@]}" >"$out/stdout.txt" 2>"$out/stderr.txt"
fi
status=$?
set -e
printf '%s\n' "$status" >"$out/exit-code.txt"

if [[ -n "$watch" ]]; then
  after=$(shasum -a 256 "$watch" | awk 'NR==1{print $1}')
  printf 'before %s\nafter %s\n' "$before" "$after" >"$out/tree.txt"
  if [[ "$before" != "$after" ]]; then
    fail "working tree file changed: $watch"
  fi
fi

case "$feature" in
  trust-missing)
    [[ "$status" -eq 1 ]] || fail "exit $status, want 1"
    [[ "$(cat "$out/stdout.txt")" == "decision: missing" ]] || fail "stdout $(cat "$out/stdout.txt")"
    ;;
  trust-inactive)
    [[ "$status" -eq 1 ]] || fail "exit $status, want 1"
    [[ "$(cat "$out/stdout.txt")" == "decision: inactive" ]] || fail "stdout $(cat "$out/stdout.txt")"
    ;;
  trust-red)
    [[ "$status" -eq 0 ]] || fail "exit $status, want 0"
    [[ "$(cat "$out/stdout.txt")" == $'decision: active\ntrust: p/answer.go: red' ]] || fail "stdout $(cat "$out/stdout.txt")"
    ;;
  trust-green)
    [[ "$status" -eq 1 ]] || fail "exit $status, want 1"
    [[ "$(cat "$out/stdout.txt")" == $'decision: active\ntrust: p/answer.go: green' ]] || fail "stdout $(cat "$out/stdout.txt")"
    ;;
  trust-unscored-text)
    [[ "$status" -eq 0 ]] || fail "exit $status, want 0"
    [[ "$(cat "$out/stdout.txt")" == $'decision: active\ntrust: README: unscored' ]] || fail "stdout $(cat "$out/stdout.txt")"
    ;;
  trust-unscored-compile)
    [[ "$status" -eq 0 ]] || fail "exit $status, want 0"
    [[ "$(cat "$out/stdout.txt")" == $'decision: active\ntrust: p/answer.go: unscored' ]] || fail "stdout $(cat "$out/stdout.txt")"
    ;;
  trust-reject-old)
    [[ "$status" -eq 2 ]] || fail "exit $status, want 2"
    [[ ! -s "$out/stdout.txt" ]] || fail "old form wrote stdout"
    grep -F -- "--decision" "$out/stderr.txt" >/dev/null || fail "stderr missing --decision"
    grep -F -- "working tree" "$out/stderr.txt" >/dev/null || fail "stderr missing working tree"
    if grep -F -- "verdict" "$out/stderr.txt" >/dev/null; then
      fail "old form ran the task exam"
    fi
    ;;
esac

printf 'pass\n' >"$out/result.txt"
