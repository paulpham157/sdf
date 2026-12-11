#!/bin/bash
# Drive one backup-journal feature of the built sdf binary and store the proof outside the repo.
# Requires VERIFY_SDF_BIN and VERIFY_SDF_EVIDENCE, plus jq and git on PATH.
# Every sdf call runs with env -i and a temp HOME. It never opens the real ~/.sdf.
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
command -v jq >/dev/null || { echo "jq is not on PATH" >&2; exit 2; }

case "$feature" in
  rollback-empty|rollback-restores-init|rollback-gitconfig|backup-refused|rollback-drift-force|rollback-chain-prune) ;;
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
rm -f "$out/result.txt" "$out/sets.json"

tmp=$(cd "$(mktemp -d)" && pwd -P)
trap 'chmod -R u+rwx "$tmp" 2>/dev/null; rm -rf "$tmp"' EXIT
H="$tmp/h"
mkdir -p "$H"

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
  printf '%s\n' "$status" >>"$out/exit-code.txt"
}

ok() {
  run "$@"
  [[ "$status" -eq 0 ]] || fail "sdf $* exited $status, want 0"
}

refused() {
  run "$@"
  [[ "$status" -ne 0 ]] || fail "sdf $* exited 0, want a refusal"
}

sets() {
  ok rollback --json
  cp "$tmp/stdout" "$out/sets.json"
  jq -e '.sets | type == "array"' "$out/sets.json" >/dev/null || fail "rollback --json has no sets array"
}

same() {
  cmp -s "$1" "$2" || fail "$3"
}

seed_grok() {
  mkdir -p "$H/.grok"
  printf 'model = "x"\n' >"$H/.grok/config.toml"
  cp "$H/.grok/config.toml" "$H/orig.toml"
}

case "$feature" in
  rollback-empty)
    ok rollback
    ok --help
    grep -q '^  rollback' "$tmp/stdout" || fail "sdf --help does not list rollback"
    sets
    [[ "$(jq '.sets | length' "$out/sets.json")" == 0 ]] || fail "a fresh home lists backup sets"
    ;;
  rollback-restores-init)
    seed_grok
    ok init grok --write
    [[ ! -e "$H/.grok/config.toml.sdf-bak" ]] || fail "init left a .sdf-bak sibling"
    if cmp -s "$H/.grok/config.toml" "$H/orig.toml"; then
      fail "init grok --write did not change config.toml"
    fi
    sets
    [[ "$(jq '.sets | length' "$out/sets.json")" == 1 ]] || fail "want one backup set after one write"
    [[ "$(jq -r '.sets[0].state' "$out/sets.json")" == complete ]] || fail "the set is not complete"
    backup=$(jq -r '.sets[0].files[] | select(.action == "overwrote") | .backup' "$out/sets.json")
    case "$backup" in
      "$H/.sdf/backups/"*) ;;
      *) fail "backup copy is not under the journal: $backup" ;;
    esac
    same "$backup" "$H/orig.toml" "backup copy differs from the original config.toml"
    [[ "$(stat -f '%Lp' "$backup" 2>/dev/null || stat -c '%a' "$backup")" == 600 ]] || fail "backup copy is not mode 600"
    if grep -rF 'model = "x"' "$(dirname "$(dirname "$backup")")/set.json" >/dev/null 2>&1; then
      fail "the manifest holds file contents"
    fi
    ok rollback --last
    same "$H/.grok/config.toml" "$H/orig.toml" "rollback did not restore config.toml byte for byte"
    [[ ! -e "$H/.grok/hooks/sdf-session.json" ]] || fail "rollback left the session hook"
    [[ ! -e "$H/.grok/skills/sdf-decisions" ]] || fail "rollback left the sdf-decisions skill copy"
    sets
    [[ "$(jq '[.sets[] | select(.rollback_of != null)] | length' "$out/sets.json")" == 1 ]] || fail "the rollback is not a backup set of its own"
    [[ "$(jq '[.sets[] | select(.state == "rolled-back")] | length' "$out/sets.json")" == 1 ]] || fail "the first set is not marked rolled-back"
    ;;
  rollback-gitconfig)
    printf '[alias]\n\tco = checkout\n' >"$H/.gitconfig"
    cp "$H/.gitconfig" "$H/orig.gitconfig"
    ok init --git-template --set-template-dir
    grep -q templateDir "$H/.gitconfig" || fail "init.templateDir was not set"
    ok rollback --last
    same "$H/.gitconfig" "$H/orig.gitconfig" "rollback did not restore ~/.gitconfig byte for byte"
    sets
    ;;
  backup-refused)
    seed_grok
    mkdir -p "$H/.sdf/backups"
    chmod 500 "$H/.sdf/backups"
    refused init grok --write
    same "$H/.grok/config.toml" "$H/orig.toml" "config.toml changed although no backup could be made"
    [[ ! -e "$H/.grok/hooks/sdf-session.json" ]] || fail "the session hook was written without a backup set"
    [[ ! -e "$H/.grok/skills/sdf-decisions" ]] || fail "the skill copy was written without a backup set"
    grep -qF "$H/.grok/config.toml" "$tmp/stderr" || fail "the refusal does not name the file"
    chmod 700 "$H/.sdf/backups"
    ;;
  rollback-drift-force)
    seed_grok
    ok init grok --write
    printf '# mine\n' >>"$H/.grok/config.toml"
    cp "$H/.grok/config.toml" "$H/edited.toml"
    refused rollback --last
    same "$H/.grok/config.toml" "$H/edited.toml" "a refused rollback changed config.toml"
    grep -qF "$H/.grok/config.toml" "$tmp/stderr" || fail "the refusal does not name the drifted file"
    grep -qF "$H/.sdf/backups/" "$tmp/stderr" || fail "the refusal does not name the backup copy"
    [[ -e "$H/.grok/hooks/sdf-session.json" ]] || fail "a refused rollback removed the session hook"
    ok rollback --last --force
    same "$H/.grok/config.toml" "$H/orig.toml" "rollback --force did not restore config.toml"
    sets
    found=""
    while read -r f; do
      if cmp -s "$f" "$H/edited.toml"; then found=yes; fi
    done < <(jq -r '.sets[].files[].backup | select(. != "")' "$out/sets.json")
    [[ "$found" == yes ]] || fail "the edited config.toml is not kept in any backup set"
    ;;
  rollback-chain-prune)
    ok init grok --write
    ok init codex --write
    sets
    [[ "$(jq '.sets | length' "$out/sets.json")" == 2 ]] || fail "want two backup sets after two writes"
    ok rollback --last
    ok rollback --last
    [[ ! -e "$H/.grok/config.toml" ]] || fail "rollback left ~/.grok/config.toml"
    [[ ! -e "$H/.codex/config.toml" ]] || fail "rollback left ~/.codex/config.toml"
    sets
    id=$(jq -r '.sets[-1].id' "$out/sets.json")
    ok rollback --prune "$id"
    sets
    jq -e --arg id "$id" '[.sets[].id] | index($id) | not' "$out/sets.json" >/dev/null || fail "pruned set $id is still listed"
    ;;
esac

printf 'pass\n' >"$out/result.txt"
