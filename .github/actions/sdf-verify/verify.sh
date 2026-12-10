#!/usr/bin/env bash
# Deprecated. Exits ERROR before any checkout, build, or runner change.
# sdf verify no longer runs the task exam; this action does not call it
# (see docs/action.md). Inputs are not read. The exit code is 3 (ERROR).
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

finish ERROR "sdf verify no longer runs the task exam; this action is deprecated (see docs/action.md)"
