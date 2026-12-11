package setup

// taskEnvCommand is the last SDF_TASK SessionStart body sdf wrote for Claude
// Code, without the Grok guard. sdf init no longer installs it. The text
// stays so a later init can recognize that exact command and remove it.
// A user's hook that mentions SDF_TASK, or wraps this command, does not match.
const taskEnvCommand = `export PATH="${PATH:-}:/usr/bin:/bin"
sdf_id=
sdf_len=
sdf_f=
sdf_base=
sdf_n=0
sdf_raw=
sdf_one=
sdf_show=
sdf_root=${CLAUDE_PROJECT_DIR:-.}
sdf_dir=$sdf_root/.sdf/tasks
sdf_ok() {
  LC_ALL=C sh -c '
    case "$1" in ""|*[!A-Za-z0-9._-]*) exit 1 ;; esac
    case "$1" in [A-Za-z0-9]*) exit 0 ;; *) exit 1 ;; esac
  ' sh "$sdf_id" || return 1
  sdf_len=$(printf '%s' "$sdf_id" | wc -c | tr -d '[:space:]')
  [ "$sdf_len" -le 128 ]
}
if [ -n "${SDF_TASK:-}" ]; then
  sdf_id=${SDF_TASK:-}
  if sdf_ok; then
    if [ -f "$sdf_dir/$sdf_id.json" ]; then
      exit 0
    fi
    if [ -n "${CLAUDE_ENV_FILE:-}" ] && [ -f "${CLAUDE_ENV_FILE:-}" ]; then
      printf 'unset SDF_TASK\n' >> "${CLAUDE_ENV_FILE:-}" 2>/dev/null || true
    fi
    printf 'sdf: task %s is gone; do not recreate it or guess another. See skills/sdf-task/SKILL.md\n' "$sdf_id"
    exit 0
  fi
  if [ -n "${CLAUDE_ENV_FILE:-}" ] && [ -f "${CLAUDE_ENV_FILE:-}" ]; then
    printf 'unset SDF_TASK\n' >> "${CLAUDE_ENV_FILE:-}" 2>/dev/null || true
  fi
  printf 'sdf: SDF_TASK is not a task id; do not recreate it or guess another. See skills/sdf-task/SKILL.md\n'
  exit 0
fi
if [ -d "$sdf_dir" ]; then
  for sdf_f in "$sdf_dir"/*.json; do
    [ -f "$sdf_f" ] || continue
    sdf_base=${sdf_f##*/}
    sdf_id=${sdf_base%.json}
    sdf_ok || continue
    sdf_n=$((sdf_n + 1))
    sdf_raw="$sdf_raw$sdf_id
"
  done
fi
if [ "$sdf_n" -eq 1 ]; then
  sdf_one=$(printf '%s' "$sdf_raw" | tr -d '\n')
  if [ -f "$sdf_dir/$sdf_one.json" ] && [ -n "${CLAUDE_ENV_FILE:-}" ] && [ -f "${CLAUDE_ENV_FILE:-}" ]; then
    printf "export SDF_TASK='%s'\n" "$sdf_one" >> "${CLAUDE_ENV_FILE:-}" 2>/dev/null || true
  fi
elif [ "$sdf_n" -gt 1 ]; then
  sdf_show=$(printf '%s' "$sdf_raw" | LC_ALL=C sort | awk 'NR>1{printf " "} {printf "%s",$0}')
  printf 'sdf: SDF_TASK is unset and several tasks match: %s; ask which one this session is working on. See skills/sdf-task/SKILL.md\n' "$sdf_show"
fi
exit 0
`

// taskEnvCommandV1 is the first unreleased body this tree wrote. basename
// stripped a trailing newline from the file name, the export was unquoted,
// and any set CLAUDE_ENV_FILE was opened for append. The recognizer still
// matches it so a later init removes that hook too.
const taskEnvCommandV1 = `export PATH="${PATH:-}:/usr/bin:/bin"
sdf_id=
sdf_len=
sdf_f=
sdf_n=0
sdf_raw=
sdf_one=
sdf_show=
sdf_root=${CLAUDE_PROJECT_DIR:-.}
sdf_dir=$sdf_root/.sdf/tasks
sdf_ok() {
  case "$sdf_id" in ''|*[!A-Za-z0-9._-]*) return 1 ;; esac
  case "$sdf_id" in [A-Za-z0-9]*) ;; *) return 1 ;; esac
  sdf_len=$(printf '%s' "$sdf_id" | wc -c | tr -d '[:space:]')
  [ "$sdf_len" -le 128 ]
}
if [ -n "${SDF_TASK:-}" ]; then
  sdf_id=${SDF_TASK:-}
  if sdf_ok; then
    if [ -f "$sdf_dir/$sdf_id.json" ]; then
      exit 0
    fi
    if [ -n "${CLAUDE_ENV_FILE:-}" ]; then
      printf 'unset SDF_TASK\n' >> "${CLAUDE_ENV_FILE:-}" 2>/dev/null || true
    fi
    printf 'sdf: task %s is gone; do not recreate it or guess another. See skills/sdf-task/SKILL.md\n' "$sdf_id"
    exit 0
  fi
  if [ -n "${CLAUDE_ENV_FILE:-}" ]; then
    printf 'unset SDF_TASK\n' >> "${CLAUDE_ENV_FILE:-}" 2>/dev/null || true
  fi
  printf 'sdf: SDF_TASK is not a task id; do not recreate it or guess another. See skills/sdf-task/SKILL.md\n'
  exit 0
fi
if [ -d "$sdf_dir" ]; then
  for sdf_f in "$sdf_dir"/*.json; do
    [ -f "$sdf_f" ] || continue
    sdf_id=$(basename "$sdf_f" .json)
    sdf_ok || continue
    sdf_n=$((sdf_n + 1))
    sdf_raw="$sdf_raw$sdf_id
"
  done
fi
if [ "$sdf_n" -eq 1 ]; then
  sdf_one=$(printf '%s' "$sdf_raw" | tr -d '\n')
  if [ -n "${CLAUDE_ENV_FILE:-}" ]; then
    printf 'export SDF_TASK=%s\n' "$sdf_one" >> "${CLAUDE_ENV_FILE:-}" 2>/dev/null || true
  fi
elif [ "$sdf_n" -gt 1 ]; then
  sdf_show=$(printf '%s' "$sdf_raw" | LC_ALL=C sort | awk 'NR>1{printf " "} {printf "%s",$0}')
  printf 'sdf: SDF_TASK is unset and several tasks match: %s; ask which one this session is working on. See skills/sdf-task/SKILL.md\n' "$sdf_show"
fi
exit 0
`
