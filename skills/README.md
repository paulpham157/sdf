# Skills

Agent skills that ship with sdf. They are not loaded from this folder automatically; copy or symlink a skill into the location your coding agent reads.

## sdf-decisions

Instructs an agent to write important choices down with `sdf decision add` and `sdf decision link`. That includes an approval, a rejection, a choice between options, a constraint, and a technical choice the agent settles. Each record names who decided, what was decided, the alternatives, a reason only when one was given, and is linked to the session when the store already has it. `decided_by` is the GitHub login of the team member responsible. Pass that login, or omit `--decided-by` to auto-resolve. A settled decision stored with the login is a locked brief constraint, the same as legacy `user`, unless the login was taken from the OS username. That OS name does not lock. The exact word `agent` is not. Existing login rows with no recorded source lock on upgrade. sdf does not distinguish that person from their agent. An optional `category` displays as `implementation` when unset. See [Decision categories](../docs/design/decision-category.md). At session start, the skill requires [`scripts/brief`](sdf-decisions/scripts/brief) (or `sdf decision brief`). Before a push, merge, release, deploy, or architecture change, the skill requires [`scripts/check`](sdf-decisions/scripts/check) (or `sdf decision check <action>`), and the agent stops to ask the user when that command exits non-zero.

The skill lives at [`sdf-decisions/SKILL.md`](sdf-decisions/SKILL.md), with helpers in [`sdf-decisions/scripts/`](sdf-decisions/scripts/). A `cp -R skills/sdf-decisions …` or symlink of the whole skill folder takes the scripts with it. The commands and fields it uses are those of the `sdf` CLI; see [docs/outcomes.md](../docs/outcomes.md).

### Claude Code

Confirmed from the [Claude Code skills docs](https://code.claude.com/docs/en/skills) (also [Create custom skills](https://claude.com/docs/skills/how-to)).

| Scope | Path |
| --- | --- |
| Personal (all projects on this machine) | `~/.claude/skills/sdf-decisions/SKILL.md` |
| Project (this repository) | `.claude/skills/sdf-decisions/SKILL.md` |

```bash
# Personal
mkdir -p ~/.claude/skills
cp -R skills/sdf-decisions ~/.claude/skills/

# Project (run from the repository root)
mkdir -p .claude/skills
cp -R skills/sdf-decisions .claude/skills/
```

Claude Code also follows a symlinked skill folder.

### Codex

Confirmed from the current [Codex / ChatGPT skills docs](https://developers.openai.com/codex/skills/) (`Where Codex loads local skills`). The documented personal location is `$HOME/.agents/skills`; the project location is `.agents/skills` at the launch directory, a parent of it, or the repository root.

| Scope | Path |
| --- | --- |
| Personal | `~/.agents/skills/sdf-decisions/SKILL.md` |
| Project | `.agents/skills/sdf-decisions/SKILL.md` |

```bash
# Personal
mkdir -p ~/.agents/skills
cp -R skills/sdf-decisions ~/.agents/skills/

# Project (run from the repository root)
mkdir -p .agents/skills
cp -R skills/sdf-decisions .agents/skills/
```

`~/.codex/skills` is the legacy personal folder. Codex still loads it for backward compatibility ([openai/codex#10437](https://github.com/openai/codex/pull/10437), [issue #14337](https://github.com/openai/codex/issues/14337)), but current docs recommend `~/.agents/skills` and do not list the old path. Prefer the new folder for new installs. Codex follows symlinked skill folders.

### Qwen Code

Confirmed from the [Qwen Code Agent Skills docs](https://qwenlm.github.io/qwen-code-docs/en/users/features/skills/). Qwen Code does load `SKILL.md` skills. It also reads the shared `.agents/skills` and `~/.agents/skills` folders; when the same name exists in both, the Qwen-specific folder wins.

| Scope | Path |
| --- | --- |
| Personal | `~/.qwen/skills/sdf-decisions/SKILL.md` (also `~/.agents/skills/`) |
| Project | `.qwen/skills/sdf-decisions/SKILL.md` (also `.agents/skills/`) |

```bash
# Personal
mkdir -p ~/.qwen/skills
cp -R skills/sdf-decisions ~/.qwen/skills/

# Project (run from the repository root)
mkdir -p .qwen/skills
cp -R skills/sdf-decisions .qwen/skills/
```

You can also paste the same instructions into `QWEN.md` or `AGENTS.md` if you want them loaded as standing context instead of as a skill.

### After installing

`sdf` must be on `PATH`, and the agent should run the commands against the same store `sdf serve` is using (default `sdf-telemetry.sqlite` in the current directory, or `--db PATH`). The SessionStart hook installed by `sdf init --write` stays an inline `sdf decision brief` command; it does not call these skill scripts, so init still works when the skill folder is not installed.

## sdf-task

Tells an agent that the task is `$SDF_TASK`, to read the objective and criteria with `sdf task show`, and not to edit `.sdf/tasks/` or a file listed as designated (`sdf task show --json`). `sdf verify` checks the working tree with `--decision` and rejects `SHA --task`. If `SDF_TASK` is unset, the skill lists `.sdf/tasks` and stops. It does not declare a task and it does not guess another id. See [SDF_TASK and the agent skill](../docs/tasks.md).

The prompt is unproven. It has not been measured. The decisions skill's recall on the labeled set is 0 ([#284](https://github.com/paulpham157/sdf/issues/284)). Do not treat this file as evidence that an agent will follow it.

The skill lives at [`sdf-task/SKILL.md`](sdf-task/SKILL.md). Install paths are the same folders as sdf-decisions, with `sdf-task` as the directory name.

```bash
# Claude Code, personal
mkdir -p ~/.claude/skills
cp -R skills/sdf-task ~/.claude/skills/

# Claude Code, project (run from the repository root)
mkdir -p .claude/skills
cp -R skills/sdf-task .claude/skills/

# Codex, personal
mkdir -p ~/.agents/skills
cp -R skills/sdf-task ~/.agents/skills/

# Codex, project
mkdir -p .agents/skills
cp -R skills/sdf-task .agents/skills/

# Qwen Code, personal
mkdir -p ~/.qwen/skills
cp -R skills/sdf-task ~/.qwen/skills/

# Qwen Code, project
mkdir -p .qwen/skills
cp -R skills/sdf-task .qwen/skills/
```

Claude Code's SessionStart hook from `sdf init` sets `SDF_TASK` when the project has exactly one task file. Other agents `export SDF_TASK=<id>` in the launching shell. The hook does not read this skill file, so init still works when the folder is not installed.
