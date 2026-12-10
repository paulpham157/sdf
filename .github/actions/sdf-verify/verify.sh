#!/usr/bin/env bash
# Deprecated. Resolves the task id, the commit, and the protected base, then
# exits ERROR. sdf verify no longer runs the task exam; this action does not
# call it (see docs/action.md). Inputs come only through environment
# variables, never through ${{ }} in the script, so a label or branch name
# cannot inject shell. The exit code is 3 (ERROR).
set -uo pipefail

id_re='^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$'

# md_code prints its argument as an inline code span for the job summary.
# GitHub shows a code span as plain text: no link, image, HTML, mention or
# emphasis. A reason detail or the base branch name comes from the pull
# request, so the summary shows such text only this way.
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

task="${SDF_TASK:-}"
source="${SDF_TASK_SOURCE:-label}"
case "$source" in label | trailer | label-or-trailer) ;; *) finish ERROR "task-source must be label, trailer, or label-or-trailer" ;; esac

if [ -z "$task" ] && [ "$source" != trailer ]; then
  # Each label is one JSON string; a name with a newline stays one value
  # and then fails the id pattern below.
  sel='[.[]? | strings | select(startswith("sdf-task:"))]'
  n="$(printf '%s' "${SDF_LABELS:-[]}" | jq "$sel | length" 2>/dev/null)" || finish ERROR "labels input is not a JSON array"
  if [ "${n:-0}" -gt 1 ]; then
    finish ERROR "more than one sdf-task: label"
  fi
  if [ "${n:-0}" -eq 1 ]; then
    task="$(printf '%s' "$SDF_LABELS" | jq -r "$sel | .[0][9:]")"
  fi
fi

case "$SDF_SHA" in
  *[!0-9a-f]*) finish ERROR "sha is not a full commit id" ;;
esac
if [ "${#SDF_SHA}" -ne 40 ] && [ "${#SDF_SHA}" -ne 64 ]; then
  finish ERROR "sha is not a full commit id"
fi

if [ -z "$task" ] && [ "$source" != label ]; then
  task="$(git -C "$SDF_REPO" log -1 --format='%(trailers:key=SDF-Task,valueonly,separator=%x0a)' "$SDF_SHA" 2>/dev/null | sed '/^$/d')"
  if [ "$(printf '%s' "$task" | grep -c .)" -gt 1 ]; then
    finish ERROR "more than one SDF-Task trailer"
  fi
fi

[ -n "$task" ] || finish ERROR "no task id: set the task input, or add one label sdf-task:<id>"
[[ "$task" =~ $id_re ]] || finish ERROR "task id is not a valid sdf task id"
echo "task=$task" >>"$GITHUB_OUTPUT"

if [ -z "${SDF_BASE_REF:-}" ] || ! git check-ref-format --branch "$SDF_BASE_REF" >/dev/null 2>&1; then
  finish ERROR "base-ref is not a branch name"
fi
# base-ref defaults to the pull request's base branch, which the pull
# request's author chooses. Only a branch listed in protected-branches
# is accepted.
protected=0
for b in ${SDF_PROTECTED_BRANCHES:-}; do
  [ "$b" = "$SDF_BASE_REF" ] && protected=1
done
[ "$protected" = 1 ] || finish ERROR "base-ref $SDF_BASE_REF is not one of the protected-branches (${SDF_PROTECTED_BRANCHES:-none})"
# The remote-tracking ref the checkout step just fetched from the base
# repository (not a local branch, which nothing here creates), resolved once
# to a commit. The action stops here: it does not read a task and it does
# not call sdf verify.
task_ref="refs/remotes/origin/$SDF_BASE_REF"
git -C "$SDF_REPO" rev-parse --verify --quiet "$task_ref^{commit}" >/dev/null ||
  finish ERROR "origin/$SDF_BASE_REF is not in the checkout"

finish ERROR "sdf verify no longer runs the task exam; this action is deprecated (see docs/action.md)"
