#!/usr/bin/env bash
# Acceptance check for the task action-summary-escape (issue #406).
#
# Runs .github/actions/sdf-verify/verify.sh from this checkout against a
# stub sdf that writes a verdict whose reasons carry markdown, HTML, a link
# and a mention, as a pull request's own test names and output can. The job
# summary must name the verdict hash and the task commit, and show text the
# pull request's author controls (reason details, the base branch name) only
# inside inline code spans, where GitHub renders it as plain text.
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
verify="$root/.github/actions/sdf-verify/verify.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fail() {
  echo "summary_escape: $1" >&2
  if [ -n "${2:-}" ] && [ -f "$2" ]; then sed 's/^/  | /' "$2" >&2; fi
  exit 1
}

g() { git -C "$tmp/repo" -c user.name=t -c user.email=t@example.invalid -c commit.gpgsign=false "$@"; }
git init -q "$tmp/repo"
g commit -q --allow-empty -m base
task_sha="$(g rev-parse HEAD)"
g update-ref refs/remotes/origin/main "$task_sha"

hash="sha256:5f1d0c0ffee5f1d0c0ffee5f1d0c0ffee5f1d0c0ffee5f1d0c0ffee5f1d0c0f"
cat >"$tmp/sdf" <<EOF
#!/usr/bin/env bash
out=""
while [ \$# -gt 0 ]; do
  if [ "\$1" = --out ]; then out="\$2"; shift; fi
  shift
done
cat >"\$out" <<'JSON'
{"status":"FAIL","verdict":{"hash":"$hash","record":{"reasons":[
 {"code":"DESIGNATED_TEST_NOT_PASSED","detail":"TestX [click](https://evil.example/x) <img src=x> @paulpham157 **bold** _em_ ![i](https://evil.example/i.png)"},
 {"code":"CHECK_FAILED","detail":"line one\nline two | cell \`tick\` <a href=\"https://evil.example\">a</a> www.evil.example"}
]}}}
JSON
exit 1
EOF
chmod +x "$tmp/sdf"

run() { # case name, VAR=value...; prints the verify.sh exit code
  local d="$tmp/$1" rc=0
  shift
  mkdir -p "$d/runner"
  env -i PATH="$PATH" HOME="$tmp" RUNNER_TEMP="$d/runner" \
    GITHUB_OUTPUT="$d/output" GITHUB_STEP_SUMMARY="$d/summary" \
    SDF_BIN="$tmp/sdf" SDF_TASK=action-summary-escape SDF_TASK_SOURCE=label SDF_LABELS='[]' \
    SDF_SHA="$task_sha" SDF_BASE_REF=main SDF_PROTECTED_BRANCHES=main SDF_REPO="$tmp/repo" \
    "$@" bash "$verify" >"$d/log" 2>&1 || rc=$?
  touch "$d/summary"
  echo "$rc"
}

# Text left after removing every inline code span must carry nothing GitHub
# would render as a link, an image, HTML, a mention, or emphasis.
inert() { # summary file
  local rest
  rest="$(sed -E 's/`[^`]*`//g' "$1")"
  if printf '%s\n' "$rest" | grep -nE '[<>@*_!]|\[|\]|https?:|www\.' >&2; then
    fail "pull request text outside a code span in the summary" "$1"
  fi
}

s="$tmp/reasons/summary"
rc="$(run reasons)"
[ "$rc" = 1 ] || fail "verify.sh exited $rc for a FAIL verdict, want 1" "$tmp/reasons/log"
grep -q '^## sdf verify: FAIL' "$s" || fail "no FAIL heading" "$s"
grep -qF "$hash" "$s" || fail "verdict hash missing" "$s"
grep -qF "$task_sha" "$s" || fail "task commit missing" "$s"
grep -qF 'DESIGNATED_TEST_NOT_PASSED' "$s" || fail "first reason code missing" "$s"
grep -qF 'CHECK_FAILED' "$s" || fail "second reason code missing" "$s"
grep -qF 'click' "$s" || fail "first reason detail dropped" "$s"
grep -qF 'line two' "$s" || fail "second reason detail dropped" "$s"
[ "$(grep -c 'line one' "$s")" = 1 ] && [ "$(grep -c 'line two' "$s")" = 1 ] &&
  grep -q 'line one.*line two' "$s" || fail "a newline in a detail split its table row" "$s"
inert "$s"

s="$tmp/base/summary"
rc="$(run base SDF_BASE_REF='x<img/src=y>@paulpham157')"
[ "$rc" = 3 ] || fail "verify.sh exited $rc for an unprotected base, want 3" "$tmp/base/log"
grep -q '^## sdf verify: ERROR' "$s" || fail "no ERROR heading" "$s"
grep -qF 'x<img/src=y>@paulpham157' "$s" || fail "base branch name dropped from the error" "$s"
inert "$s"

echo "summary_escape: ok"
