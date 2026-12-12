#!/usr/bin/env bash
# Deprecated unless ledger is true (any letter case).
#
# Unset, empty, and false (any letter case): exit ERROR before any checkout,
# build, or runner change. sdf verify no longer runs the task exam; this
# path does not call it (see docs/action.md). The exit code is 3 (ERROR).
# That path's stdout, GITHUB_OUTPUT, and job summary are fixed bytes.
# Any other value is also ERROR, with a different sentence.
#
# ledger true: create a job-local ledger, append one evidence entry, run
# `sdf verify --ledger`, print `sdf audit head` to the log and the job
# summary, then run `sdf audit verify --expect-prefix` on that head.
# This release's `sdf verify` rejects --ledger and does not append. The
# evidence entry is what gives the chain a head to pin. A non-zero
# `sdf verify --ledger` is not status PASS. The binary is always built
# from this action's source. No secret is read.
set -uo pipefail

# md_code prints its argument as an inline code span for the job summary.
# GitHub shows a code span as plain text: no link, image, HTML, mention or
# emphasis.
md_code() {
  # shellcheck disable=SC2016 # the backticks are markdown, not expansions
  printf '`%s`' "$(printf '%s' "$1" | tr '|`\r\n' '    ')"
}

finish() { # status, message
  echo "status=$1" >>"$GITHUB_OUTPUT"
  if [ -n "${2:-}" ]; then
    echo "::error title=sdf verify::$2"
    printf '## sdf verify: %s\n\n%s\n' "$1" "$(md_code "$2")" >>"$GITHUB_STEP_SUMMARY"
  fi
  case "$1" in PASS) exit 0 ;; FAIL) exit 1 ;; *) exit 3 ;; esac
}

# Unset, empty, and false (any letter case) stay on the deprecated path,
# byte for byte. true (any letter case) continues. Anything else is an error.
if [ -z "${SDF_ACTION_LEDGER+x}" ] || [ -z "$SDF_ACTION_LEDGER" ]; then
  finish ERROR "sdf verify no longer runs the task exam; this action is deprecated (see docs/action.md)"
fi
ledger_norm=$(printf '%s' "$SDF_ACTION_LEDGER" | tr '[:upper:]' '[:lower:]')
case "$ledger_norm" in
  false)
    finish ERROR "sdf verify no longer runs the task exam; this action is deprecated (see docs/action.md)"
    ;;
  true)
    ;;
  *)
    finish ERROR "ledger must be true or false"
    ;;
esac

: "${RUNNER_TEMP:?RUNNER_TEMP is required}"
: "${GITHUB_ACTION_PATH:?GITHUB_ACTION_PATH is required}"
: "${GITHUB_OUTPUT:?GITHUB_OUTPUT is required}"
: "${GITHUB_STEP_SUMMARY:?GITHUB_STEP_SUMMARY is required}"

src="$(cd "$GITHUB_ACTION_PATH/../../.." && pwd)"
if ! grep -qx 'module github.com/paulpham157/sdf' "$src/go.mod"; then
  finish ERROR "sdf verify: $src is not the sdf source"
fi

ledger_dir="$RUNNER_TEMP/sdf-ledger"
mkdir -p -m 0700 "$ledger_dir"
ledger="$ledger_dir/ledger.db"
# Job-local file. Do not reuse an inherited SDF_LEDGER: that may be the
# agent's own ledger, which this job must not extend.
export SDF_LEDGER="$ledger"
echo "ledger-path=$ledger" >>"$GITHUB_OUTPUT"

# Always build from the action source. An SDF_BIN value, including one a
# previous step wrote to $GITHUB_ENV, is ignored.
"$GITHUB_ACTION_PATH/build.sh" || finish ERROR "could not build sdf"
bin="$RUNNER_TEMP/sdf-verify-bin/sdf"
if [ ! -x "$bin" ]; then
  finish ERROR "sdf binary is missing"
fi

# Append before verify so the chain has a head even though this release's
# sdf verify does not write a ledger.
if ! (cd "$src" && CGO_ENABLED=0 GOFLAGS=-mod=readonly go run ./cmd/sdf-jobledger); then
  finish ERROR "could not append the job ledger entry"
fi

# Run the command the input asks for. Capture the exit; do not stop before
# the head is pinned. On this release the flag is rejected (exit 2).
# A non-zero exit is reported after the pin, and is not status PASS.
verify_code=0
"$bin" verify --ledger || verify_code=$?
echo "sdf verify --ledger exited $verify_code"

head_out="$("$bin" audit head --ledger "$ledger")" || finish ERROR "sdf audit head failed"
# Command substitution already drops trailing newlines.
[ -n "$head_out" ] || finish ERROR "sdf audit head printed nothing"
# The workflow log is stdout. The same line is the job-summary anchor.
printf '%s\n' "$head_out"
{
  printf '## sdf verify: ledger head\n\n'
  printf '%s\n\n' "$(md_code "$head_out")"
  printf '%s\n' "$(md_code "sdf verify --ledger exited $verify_code")"
} >>"$GITHUB_STEP_SUMMARY"

if ! "$bin" audit verify --ledger "$ledger" --expect-prefix "$head_out"; then
  finish ERROR "sdf audit verify --expect-prefix rejected the pinned head"
fi

echo "head=$head_out" >>"$GITHUB_OUTPUT"
# 0 is PASS. 1 is the historical FAIL verdict. Any other exit, including
# 2 from this release's rejected --ledger flag, is ERROR.
case "$verify_code" in
  0) finish PASS ;;
  1)
    echo "::warning title=sdf verify::sdf verify --ledger exited 1; status is not PASS"
    finish FAIL "sdf verify --ledger exited 1"
    ;;
  *)
    echo "::warning title=sdf verify::sdf verify --ledger exited ${verify_code}; status is not PASS"
    finish ERROR "sdf verify --ledger exited ${verify_code}"
    ;;
esac
