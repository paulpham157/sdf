#!/bin/bash
# Drive one sdf init grok feature and store the proof outside the repo.
# Requires VERIFY_SDF_BIN and VERIFY_SDF_EVIDENCE.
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
  loopback-print|non-loopback-warning|check-unset|write-omits-variables) ;;
  *)
    echo "unknown feature: $feature" >&2
    exit 2
    ;;
esac

out="$evidence/$feature"
mkdir -p "$out"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

args=("$bin" init grok)
case "$feature" in
  non-loopback-warning) args+=(--host example.com) ;;
  check-unset) args+=(--check) ;;
  write-omits-variables) args+=(--write --port 5318) ;;
esac
printf '%q ' "${args[@]}" >"$out/command.txt"
printf '\n' >>"$out/command.txt"

set +e
HOME="$tmp/h" GROK_HOME="$tmp/h/grok" \
  env -u GROK_INTERNAL_OTLP_TRACES_ENDPOINT -u GROK_INTERNAL_OTLP_HEADERS \
  "${args[@]}" >"$out/stdout.txt" 2>"$out/stderr.txt"
status=$?
set -e
printf '%s\n' "$status" >"$out/exit-code.txt"

fail() {
  printf '%s\n' "$1" >"$out/result.txt"
  echo "$1" >&2
  exit 1
}

require_line() {
  if ! grep -F -- "$1" "$out/stdout.txt" >/dev/null; then
    fail "missing line: $1"
  fi
}

case "$feature" in
  loopback-print)
    [[ "$status" -eq 0 ]] || fail "sdf init grok exited $status"
    require_line "Grok Build's external stream exports metrics and logs, not traces."
    require_line "Internal spans are a separate pipeline."
    require_line "export GROK_INTERNAL_OTLP_TRACES_ENDPOINT='http://127.0.0.1:4318/v1/traces'"
    require_line 'export GROK_INTERNAL_OTLP_HEADERS="Authorization=Bearer ${SDF_OTLP_TOKEN:- }"'
    require_line "Internal spans use these two variables, not the OTEL_EXPORTER_OTLP_* lines above."
    if grep -F "x-userid" "$out/stdout.txt" >/dev/null; then
      fail "loopback init must not warn about identity headers"
    fi
    if [[ -e "$tmp/h/grok/config.toml" ]]; then
      fail "print created config.toml"
    fi
    ;;
  non-loopback-warning)
    [[ "$status" -eq 0 ]] || fail "sdf init grok exited $status"
    require_line "warning: internal spans also send x-userid, x-teamid, and x-grok-client-version."
    require_line "export GROK_INTERNAL_OTLP_TRACES_ENDPOINT='http://example.com:4318/v1/traces'"
    if [[ -e "$tmp/h/grok/config.toml" ]]; then
      fail "print created config.toml"
    fi
    ;;
  check-unset)
    require_line "internal spans: GROK_INTERNAL_OTLP_TRACES_ENDPOINT=http://127.0.0.1:4318/v1/traces: false; GROK_INTERNAL_OTLP_HEADERS set: false"
    if grep -E "Authorization|Bearer|SDF_OTLP_TOKEN" "$out/stdout.txt" | grep -F "GROK_INTERNAL_OTLP_HEADERS set" >/dev/null; then
      fail "check line must not include the header value"
    fi
    ;;
  write-omits-variables)
    [[ "$status" -eq 0 ]] || fail "sdf init grok exited $status"
    require_line "export GROK_INTERNAL_OTLP_TRACES_ENDPOINT='http://127.0.0.1:5318/v1/traces'"
    config="$tmp/h/grok/config.toml"
    hook="$tmp/h/grok/hooks/sdf-session.json"
    [[ -f "$config" && -f "$hook" ]] || fail "write did not create config.toml and the session hook"
    if grep -F "GROK_INTERNAL_OTLP" "$config" "$hook" >/dev/null; then
      fail "internal span variables were written to a file"
    fi
    ;;
esac

printf 'pass\n' >"$out/result.txt"
