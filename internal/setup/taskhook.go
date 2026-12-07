package setup

// taskEnvCommand resolves SDF_TASK for the Claude Code SessionStart hook.
// It is a separate hook from the decision brief (taskHookCommand prefixes
// the Grok guard). Codex and agy do not install it.
//
// Project dir is ${CLAUDE_PROJECT_DIR:-.}; task files are .sdf/tasks/<id>.json
// there. An id is 1 to 128 ASCII letters, digits, ".", "_", or "-", starting
// with a letter or digit (docs/tasks.md). Anything else is ignored, so a
// file name cannot be written into the env file or executed. The stem is
// ${sdf_f##*/} then ${sdf_base%.json}, not basename, so a trailing newline
// stays in the id and fails sdf_ok. sdf_ok runs its case patterns in a new
// sh with LC_ALL=C (this hook's sh does not apply a locale assignment to
// case in the current process), so the ranges stay ASCII.
//
// SDF_TASK set and that file exists: keep it, write nothing.
// SDF_TASK set, valid, and the file is gone: append "unset SDF_TASK" when
// CLAUDE_ENV_FILE is set and is a regular file, and print one stdout line.
// Do not pick another id.
// SDF_TASK set but not a task id: same, with a fixed line that does not
// echo the value, and do not open a path with it.
// SDF_TASK unset, one valid file: if .sdf/tasks/<id>.json is a regular
// file, append "export SDF_TASK='<id>'" when CLAUDE_ENV_FILE is set and
// is a regular file. No stdout. A missing regular file is not a task.
// SDF_TASK unset, no valid file: do nothing.
// SDF_TASK unset, several valid files: set nothing, print one stdout line
// of the ids in C-locale byte order, and tell the agent to ask which one.
//
// Writes happen only when CLAUDE_ENV_FILE is set and names a regular file.
// The hook does not create a missing path and does not open a directory or
// a FIFO. The deleted and several lines are still printed. Exit is always
// 0. External names use ${NAME:-} and locals are sdf_-prefixed and assigned
// in the command, so Grok's load-time substitution does not refuse the
// text. The guard in taskHookCommand exits before this runs when
// GROK_HOOK_EVENT is set.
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

// taskHookCommand is the Claude Code SessionStart command. The guard is the
// same one as the decision brief: a Grok session that also reads
// ~/.claude/settings.json exits before any task file is read.
const taskHookCommand = claudeGuard + taskEnvCommand

// taskEnvCommandV1 is the first unreleased body this branch wrote. basename
// stripped a trailing newline from the file name, the export was unquoted,
// and any set CLAUDE_ENV_FILE was opened for append. The recognizer still
// matches it so re-init upgrades it in place.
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
