#!/usr/bin/env bash
# Sync allowlisted skills/agents/workflows from ~/.grok into this project .grok/.
# Usage:
#   ./.grok/scripts/sync-grok-overlay.sh
#   GROK_HOME=~/.grok ./.grok/scripts/sync-grok-overlay.sh
#
# Manifest sections:
#   [skills]       — copy from $GROK_HOME/skills/<name>
#   [skills.local] — keep in-repo (symlink/stub); never overwrite from home; never prune
#   [agents]       — copy files from $GROK_HOME/agents/
#   [workflows]    — copy from $GROK_HOME/workflows/
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
OVERLAY="$ROOT/.grok"
MANIFEST="$OVERLAY/overlay.manifest"
GROK_HOME="${GROK_HOME:-$HOME/.grok}"

die() { echo "error: $*" >&2; exit 1; }

[[ -f "$MANIFEST" ]] || die "missing $MANIFEST"
[[ -d "$GROK_HOME" ]] || die "GROK_HOME not a directory: $GROK_HOME"

section=""
skills=()
skills_local=()
agents=()
workflows=()

while IFS= read -r line || [[ -n "$line" ]]; do
  line="${line%%#*}"
  line="$(printf '%s' "$line" | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//')"
  [[ -z "$line" ]] && continue
  case "$line" in
    \[skills\]) section=skills; continue ;;
    \[skills.local\]) section=skills_local; continue ;;
    \[agents\]) section=agents; continue ;;
    \[workflows\]) section=workflows; continue ;;
    \[*\]) section=""; continue ;;
  esac
  case "$section" in
    skills) skills+=("$line") ;;
    skills_local) skills_local+=("$line") ;;
    agents) agents+=("$line") ;;
    workflows) workflows+=("$line") ;;
  esac
done <"$MANIFEST"

mkdir -p "$OVERLAY/skills" "$OVERLAY/agents" "$OVERLAY/workflows"

sync_dir() {
  local src="$1" dest="$2" label="$3"
  [[ -e "$src" ]] || die "missing $label source: $src"
  rm -rf "$dest"
  mkdir -p "$(dirname "$dest")"
  if command -v rsync >/dev/null 2>&1; then
    mkdir -p "$dest"
    rsync -a --delete "$src"/ "$dest"/
  else
    cp -a "$src" "$dest"
  fi
  echo "ok: $label → ${dest#"$ROOT"/}"
}

sync_file() {
  local src="$1" dest="$2" label="$3"
  [[ -f "$src" ]] || die "missing $label source: $src"
  mkdir -p "$(dirname "$dest")"
  cp -a "$src" "$dest"
  echo "ok: $label → ${dest#"$ROOT"/}"
}

is_local() {
  local name="$1" n
  for n in "${skills_local[@]+"${skills_local[@]}"}"; do
    [[ "$name" == "$n" ]] && return 0
  done
  return 1
}

echo "GROK_HOME=$GROK_HOME"
echo "overlay=$OVERLAY"

for name in "${skills[@]+"${skills[@]}"}"; do
  sync_dir "$GROK_HOME/skills/$name" "$OVERLAY/skills/$name" "skill $name"
done

for name in "${skills_local[@]+"${skills_local[@]}"}"; do
  if [[ -e "$OVERLAY/skills/$name" ]]; then
    echo "ok: skills.local keep $name"
  else
    echo "warn: skills.local missing .grok/skills/$name (create symlink/stub in-repo)" >&2
  fi
done

for name in "${agents[@]+"${agents[@]}"}"; do
  sync_file "$GROK_HOME/agents/$name" "$OVERLAY/agents/$name" "agent $name"
done

for name in "${workflows[@]+"${workflows[@]}"}"; do
  if [[ -f "$GROK_HOME/workflows/$name" ]]; then
    sync_file "$GROK_HOME/workflows/$name" "$OVERLAY/workflows/$name" "workflow $name"
  elif [[ -d "$GROK_HOME/workflows/$name" ]]; then
    sync_dir "$GROK_HOME/workflows/$name" "$OVERLAY/workflows/$name" "workflow $name"
  else
    die "missing workflow source: $GROK_HOME/workflows/$name"
  fi
done

# Prune host-synced skills not in allowlist; never prune skills.local
if [[ ${#skills[@]} -gt 0 ]]; then
  for existing in "$OVERLAY/skills"/*; do
    [[ -e "$existing" ]] || continue
    base="$(basename "$existing")"
    if is_local "$base"; then
      continue
    fi
    keep=0
    for name in "${skills[@]}"; do
      [[ "$base" == "$name" ]] && keep=1 && break
    done
    if [[ "$keep" -eq 0 ]]; then
      rm -rf "$existing"
      echo "removed stale skill: $base"
    fi
  done
fi

echo "done: skills=${#skills[@]} local=${#skills_local[@]} agents=${#agents[@]} workflows=${#workflows[@]}"
echo "note: config.toml / lsp.json / README.md are not overwritten by sync"
