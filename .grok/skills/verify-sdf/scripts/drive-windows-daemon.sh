#!/bin/bash
# Drive the Windows sdf daemon the way a user does.
# Requires VERIFY_SDF_BIN and VERIFY_SDF_EVIDENCE.
# On Windows every sdf call uses a throwaway HOME and USERPROFILE.
# Default listen port is 4318, the user path named by ticket 585.
# On a host that is not Windows this drive writes unrun evidence and exits 2.
# It does not start the owner's real daemon, and it does not treat a Mac
# sdf start as Windows proof.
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
  start-status-health|console-close|stop-health|foreign-pid) ;;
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
daemon_started=0
foreign_pid=""
H="$tmp/home"
mkdir -p "$H"
port="${VERIFY_SDF_PORT:-4318}"

fail() {
  printf '%s\n' "$1" >"$out/result.txt"
  echo "$1" >&2
  exit 1
}

unrun() {
  printf '%s\n' "$1" >"$out/result.txt"
  echo "$1" >&2
  exit 2
}

is_windows() {
  case "$(uname -s 2>/dev/null || true)" in
    MINGW*|MSYS*|CYGWIN*|Windows_NT) return 0 ;;
  esac
  [[ "${OS:-}" == "Windows_NT" ]] && return 0
  return 1
}

record() {
  printf '%s\n' "$1" >>"$out/command.txt"
}

run_capture() {
  local line="$1"
  shift
  record "$line"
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

run_sdf() {
  local line
  line=$(printf 'HOME=$H USERPROFILE=$H %q' "$bin")
  if [[ $# -gt 0 ]]; then
    line="$line $(printf '%q ' "$@")"
    line="${line% }"
  fi
  run_capture "$line" env HOME="$H" USERPROFILE="$H" "$bin" "$@"
}

health_get() {
  local url="http://127.0.0.1:${port}/health"
  record "curl -sS -D - $url"
  printf '$ curl -sS %s\n' "$url" >>"$out/stdout.txt"
  printf '$ curl -sS %s\n' "$url" >>"$out/stderr.txt"
  set +e
  curl -sS -D "$tmp/health.hdr" -o "$tmp/health.body" "$url" >"$tmp/stdout" 2>"$tmp/stderr"
  status=$?
  set -e
  {
    cat "$tmp/health.hdr"
    cat "$tmp/health.body"
    printf '\n'
  } >>"$out/stdout.txt"
  cat "$tmp/stderr" >>"$out/stderr.txt"
  printf '%s\n' "$status" >>"$out/exit-code.txt"
}

health_ok() {
  health_get
  [[ "$status" -eq 0 ]] || return 1
  grep -F -- '{"status":"ok"}' "$tmp/health.body" >/dev/null || return 1
  return 0
}

wait_health() {
  local i
  for i in $(seq 1 40); do
    if health_ok; then
      return 0
    fi
    sleep 0.25
  done
  return 1
}

pid_alive() {
  local pid="$1"
  tasklist /FI "PID eq $pid" /FO CSV /NH 2>/dev/null | grep -F -- "$pid" >/dev/null
}

stop_ours() {
  if [[ "$daemon_started" -eq 1 ]]; then
    env HOME="$H" USERPROFILE="$H" "$bin" stop >/dev/null 2>&1 || true
    daemon_started=0
  fi
}

cleanup() {
  stop_ours
  if [[ -n "$foreign_pid" ]]; then
    kill "$foreign_pid" 2>/dev/null || true
    wait "$foreign_pid" 2>/dev/null || true
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT

host=$(uname -s 2>/dev/null || echo unknown)
record "uname -s"
printf '%s\n' "$host" >"$out/host.txt"
printf '%s\n' "$host" >>"$out/stdout.txt"
printf '0\n' >>"$out/exit-code.txt"

if ! is_windows; then
  unrun "unrun: this host is $host, not Windows; Windows daemon runtime was not driven"
fi

command -v curl >/dev/null || fail "curl is not on PATH"
command -v tasklist >/dev/null || fail "tasklist is not on PATH"

case "$port" in
  4317|4320) fail "port $port is reserved; Windows user path uses 4318" ;;
esac

case "$feature" in
  start-status-health)
    run_sdf install
    [[ "$status" -eq 0 ]] || fail "sdf install exited $status"
    run_sdf start --port "$port"
    [[ "$status" -eq 0 ]] || fail "sdf start exited $status, want 0"
    daemon_started=1
    run_sdf status
    [[ "$status" -eq 0 ]] || fail "sdf status exited $status, want 0"
    grep -F -- "status=running" "$tmp/stdout" "$tmp/stderr" >/dev/null || fail "sdf status did not report status=running"
    wait_health || fail "GET http://127.0.0.1:${port}/health did not return {\"status\":\"ok\"}"
    ;;
  console-close)
    run_sdf install
    [[ "$status" -eq 0 ]] || fail "sdf install exited $status"
    command -v cmd.exe >/dev/null || fail "cmd.exe is not on PATH"
    record "HOME=\$H USERPROFILE=\$H cmd.exe /c sdf start --port $port"
    printf '$ cmd.exe /c sdf start --port %s\n' "$port" >>"$out/stdout.txt"
    printf '$ cmd.exe /c sdf start --port %s\n' "$port" >>"$out/stderr.txt"
    set +e
    env HOME="$H" USERPROFILE="$H" cmd.exe /c "\"$bin\" start --port $port" >"$tmp/stdout" 2>"$tmp/stderr"
    status=$?
    set -e
    cat "$tmp/stdout" >>"$out/stdout.txt"
    cat "$tmp/stderr" >>"$out/stderr.txt"
    printf '%s\n' "$status" >>"$out/exit-code.txt"
    [[ "$status" -eq 0 ]] || fail "sdf start in a closing console exited $status, want 0"
    daemon_started=1
    printf 'starting console exited %s\n' "$status" >>"$out/stdout.txt"
    wait_health || fail "health check failed after the starting console closed"
    ;;
  stop-health)
    run_sdf install
    [[ "$status" -eq 0 ]] || fail "sdf install exited $status"
    run_sdf start --port "$port"
    [[ "$status" -eq 0 ]] || fail "sdf start exited $status, want 0"
    daemon_started=1
    wait_health || fail "health check failed after sdf start"
    run_sdf stop
    [[ "$status" -eq 0 ]] || fail "sdf stop exited $status, want 0"
    daemon_started=0
    run_sdf status
    [[ "$status" -eq 1 ]] || fail "sdf status after stop exited $status, want 1"
    if health_ok; then
      fail "health check still succeeded after sdf stop"
    fi
    ;;
  foreign-pid)
    mkdir -p "$H/.sdf"
    record "ping -t 127.0.0.1"
    ping -t 127.0.0.1 >"$tmp/ping.out" 2>"$tmp/ping.err" &
    foreign_pid=$!
    sleep 0.5
    pid_alive "$foreign_pid" || fail "foreign ping pid $foreign_pid is not alive"
    printf '%s\n' "$foreign_pid" >"$H/.sdf/sdf.pid"
    record "write throwaway sdf.pid pid=$foreign_pid"
    run_sdf stop
    [[ "$status" -ne 0 ]] || fail "sdf stop exited 0 for a foreign pid"
    grep -F -- "not an sdf daemon" "$tmp/stdout" "$tmp/stderr" >/dev/null || fail "sdf stop did not refuse the foreign pid"
    pid_alive "$foreign_pid" || fail "sdf stop killed foreign pid $foreign_pid"
    [[ -f "$H/.sdf/sdf.pid" ]] || fail "sdf.pid was removed for a foreign pid"
    ;;
esac

printf 'pass\n' >"$out/result.txt"
