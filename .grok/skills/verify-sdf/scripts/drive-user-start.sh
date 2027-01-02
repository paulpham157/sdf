#!/bin/bash
# Drive the user-facing start/stop docs and the missing-command greeting.
# Requires VERIFY_SDF_BIN and VERIFY_SDF_EVIDENCE.
# Docs are read from VERIFY_SDF_REPO (default: this checkout).
# Every sdf call runs under env -i with a temp HOME.
# This drive does not run sdf start, sdf stop, sdf status, or sdf serve,
# and it does not open ~/.sdf or ports 4317, 4318, or 4320.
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
  missing-command|quickstart-readme|quickstart-index|serve-foreground|windows-path|start-help) ;;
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
repo="${VERIFY_SDF_REPO:-$repo_root}"
H="$tmp/home"
mkdir -p "$H"
status=0

run_sdf() {
  local line
  line=$(printf 'env -i HOME=$H PATH=$PATH %q' "$bin")
  if [[ $# -gt 0 ]]; then
    line="$line $(printf '%q ' "$@")"
    line="${line% }"
  fi
  printf '%s\n' "$line" >>"$out/command.txt"
  printf '$ %s\n' "$line" >>"$out/stdout.txt"
  printf '$ %s\n' "$line" >>"$out/stderr.txt"
  set +e
  env -i HOME="$H" PATH="$PATH" "$bin" "$@" >"$tmp/stdout" 2>"$tmp/stderr"
  status=$?
  set -e
  cat "$tmp/stdout" >>"$out/stdout.txt"
  cat "$tmp/stderr" >>"$out/stderr.txt"
  printf '%s\n' "$status" >>"$out/exit-code.txt"
}

run_read() {
  local line="$1"
  shift
  printf '%s\n' "$line" >>"$out/command.txt"
  printf '$ %s\n' "$line" >>"$out/stdout.txt"
  printf '$ %s\n' "$line" >>"$out/stderr.txt"
  set +e
  "$@" >"$tmp/stdout" 2>"$tmp/stderr"
  status=$?
  set -e
  cat "$tmp/stdout" >>"$out/stdout.txt"
  cat "$tmp/stderr" >>"$out/stderr.txt"
  printf '%s\n' "$status" >>"$out/exit-code.txt"
}

quickstart() {
  local path="$1"
  awk '
    $0 ~ /^## Quickstart/ { p=1 }
    p && $0 ~ /^## / && $0 !~ /^## Quickstart/ { exit }
    p { print }
  ' "$path"
}

first_receiver() {
  awk '
    {
      line=$0
      sub(/^[[:space:]]+/, "", line)
      sub(/[[:space:]]+$/, "", line)
      if (line == "" || line ~ /^#/) next
      if (line == "sdf start" || line ~ /^sdf start[[:space:]]/) { print "sdf start"; exit }
      if (line == "sdf serve" || line ~ /^sdf serve[[:space:]]/) { print "sdf serve"; exit }
    }
  '
}

windows_paras() {
  awk '
    /Windows/ {
      para=$0
      while ((getline nxt) > 0) {
        if (nxt ~ /^[[:space:]]*$/) break
        para = para " " nxt
      }
      print para
      print ""
    }
  ' "$1"
}

windows_daemon_still_refused() {
  local lower
  lower=$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]')
  case "$lower" in
    *"windows: not supported"*|*"not supported on windows"*|*"daemon mode is not supported"*|*"unsupported on windows"*|*"windows refuses"*|*"on windows those commands fail"*|*'`sdf start`, `sdf status`, and `sdf stop` fail'*|*"sdf start\`, \`sdf status\`, and \`sdf stop\` fail"*)
      return 0
      ;;
  esac
  return 1
}

assert_windows_uses_start() {
  local name="$1" text="$2"
  local found=0 para
  while IFS= read -r para; do
    [[ -z "$para" ]] && continue
    found=1
    if windows_daemon_still_refused "$para"; then
      fail "$name still refuses the Windows daemon: $para"
    fi
    printf '%s\n' "$para" | grep -F -- "sdf start" >/dev/null || fail "$name Windows path does not name sdf start: $para"
  done < <(printf '%s\n' "$text" | windows_paras /dev/stdin)
  [[ "$found" -eq 1 ]] || fail "$name has no Windows daemon sentence"
}

assert_quickstart() {
  local name="$1" section="$2"
  local want
  for want in "sdf install" "sdf start" "sdf status" "sdf stop"; do
    printf '%s\n' "$section" | grep -F -- "$want" >/dev/null || fail "$name lacks $want"
  done
  printf '%s\n' "$section" | grep -F -- "macOS" >/dev/null || fail "$name does not name macOS"
  printf '%s\n' "$section" | grep -F -- "Linux" >/dev/null || fail "$name does not name Linux"
  got=$(printf '%s\n' "$section" | first_receiver)
  [[ "$got" == "sdf start" ]] || fail "$name starts the receiver with ${got:-none}, want sdf start"
  printf '%s\n' "$section" | grep -F -- "foreground" >/dev/null || fail "$name does not keep sdf serve as the foreground command"
  printf '%s\n' "$section" | grep -F -- "sdf serve" >/dev/null || fail "$name does not mention sdf serve"
  assert_windows_uses_start "$name" "$section"
}

case "$feature" in
  missing-command)
    run_sdf
    [[ "$status" -eq 2 ]] || fail "missing command exit $status, want 2"
    if grep -F -- "Start with sdf serve" "$tmp/stderr" >/dev/null; then
      fail "missing-command line still says Start with sdf serve"
    fi
    for want in "sdf install" "sdf start" "sdf status" "sdf stop"; do
      grep -F -- "$want" "$tmp/stderr" >/dev/null || fail "missing-command line lacks $want"
    done
    if windows_daemon_still_refused "$(cat "$tmp/stderr")"; then
      fail "missing-command line still refuses the Windows daemon"
    fi
    ;;
  quickstart-readme)
    doc="$repo/README.md"
    [[ -f "$doc" ]] || fail "missing $doc"
    run_read "awk Quickstart README.md" quickstart "$doc"
    [[ "$status" -eq 0 ]] || fail "could not read README Quickstart"
    [[ -s "$tmp/stdout" ]] || fail "README Quickstart is empty"
    cp "$tmp/stdout" "$out/quickstart.txt"
    assert_quickstart "README Quickstart" "$(cat "$out/quickstart.txt")"
    ;;
  quickstart-index)
    doc="$repo/docs/index.md"
    [[ -f "$doc" ]] || fail "missing $doc"
    run_read "awk Quickstart docs/index.md" quickstart "$doc"
    [[ "$status" -eq 0 ]] || fail "could not read docs/index.md Quickstart"
    [[ -s "$tmp/stdout" ]] || fail "docs/index.md Quickstart is empty"
    cp "$tmp/stdout" "$out/quickstart.txt"
    assert_quickstart "docs/index.md Quickstart" "$(cat "$out/quickstart.txt")"
    ;;
  serve-foreground)
    run_sdf --help
    [[ "$status" -eq 0 ]] || fail "sdf --help exited $status"
    grep -F -- "foreground" "$tmp/stdout" >/dev/null || fail "sdf --help no longer documents sdf serve as the foreground command"
    grep -F -- "serve" "$tmp/stdout" >/dev/null || fail "sdf --help no longer lists serve"
    help_out="$tmp/help.stdout"
    cp "$tmp/stdout" "$help_out"
    run_sdf serve --help
    [[ "$status" -eq 0 ]] || fail "sdf serve --help exited $status"
    for path in README.md docs/index.md docs/receiver.md; do
      [[ -f "$repo/$path" ]] || fail "missing $repo/$path"
    done
    run_read "grep -n -F -e foreground -e 'sdf serve' README.md docs/index.md docs/receiver.md" \
      grep -n -F -e 'foreground' -e 'sdf serve' "$repo/README.md" "$repo/docs/index.md" "$repo/docs/receiver.md"
    [[ "$status" -eq 0 ]] || fail "docs no longer name sdf serve"
    grep -F -- "README.md" "$tmp/stdout" | grep -F -- "foreground" >/dev/null || fail "README no longer documents sdf serve as the foreground command"
    grep -F -- "docs/index.md" "$tmp/stdout" | grep -F -- "foreground" >/dev/null || fail "docs/index.md no longer documents sdf serve as the foreground command"
    grep -F -- "docs/receiver.md" "$tmp/stdout" | grep -F -- "foreground" >/dev/null || fail "docs/receiver.md no longer documents sdf serve as the foreground command"
    grep -F -- "README.md" "$tmp/stdout" | grep -F -- "sdf serve" >/dev/null || fail "README no longer documents sdf serve"
    grep -F -- "docs/receiver.md" "$tmp/stdout" | grep -F -- "sdf serve" >/dev/null || fail "docs/receiver.md no longer documents sdf serve"
    grep -F -- "foreground" "$help_out" >/dev/null || fail "saved sdf --help lost the foreground line"
    ;;
  windows-path)
    : >"$out/windows.txt"
    for path in README.md docs/index.md docs/receiver.md; do
      [[ -f "$repo/$path" ]] || fail "missing $repo/$path"
      run_read "awk Windows paragraphs $path" windows_paras "$repo/$path"
      [[ "$status" -eq 0 ]] || fail "could not read Windows lines in $path"
      [[ -s "$tmp/stdout" ]] || fail "$path has no Windows line"
      printf '## %s\n' "$path" >>"$out/windows.txt"
      cat "$tmp/stdout" >>"$out/windows.txt"
      assert_windows_uses_start "$path" "$(cat "$repo/$path")"
    done
    ;;
  start-help)
    run_sdf start --help
    [[ "$status" -eq 0 ]] || fail "sdf start --help exited $status"
    grep -F -- "Windows" "$tmp/stdout" >/dev/null || fail "sdf start --help does not name Windows"
    if windows_daemon_still_refused "$(cat "$tmp/stdout")"; then
      fail "sdf start --help still refuses Windows"
    fi
    start_help="$tmp/start.help"
    cp "$tmp/stdout" "$start_help"
    run_sdf --help
    [[ "$status" -eq 0 ]] || fail "sdf --help exited $status"
    start_line=$(grep -E '^[[:space:]]*start[[:space:]]' "$tmp/stdout" || true)
    [[ -n "$start_line" ]] || fail "sdf --help has no start line"
    printf '%s\n' "$start_line" | grep -F -- "Windows" >/dev/null || fail "sdf --help start line does not name Windows: $start_line"
    if windows_daemon_still_refused "$start_line"; then
      fail "sdf --help start line still refuses Windows: $start_line"
    fi
    grep -F -- "Windows" "$start_help" >/dev/null || fail "saved sdf start --help lost the Windows line"
    ;;
esac

printf 'pass\n' >"$out/result.txt"
