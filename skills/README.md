# Skills

Agent skills that ship with sdf. They are not loaded from this folder. `sdf init <agent> --write` copies `sdf-decisions`, including `scripts/`, into that agent's personal skill directory. An existing destination is kept. Without `--write`, init prints the path and creates nothing.

## sdf-decisions

Instructs an agent to write important choices down with `sdf decision add` and `sdf decision link`. That includes an approval, a rejection, a choice between options, a constraint, and a technical choice the agent settles. Each record names who decided, what was decided, the alternatives, a reason only when one was given, and is linked to the session when the store already has it. `decided_by` is the GitHub login of the team member responsible. Pass that login, or omit `--decided-by` to auto-resolve. A settled decision stored with the login is a locked brief constraint, the same as legacy `user`, unless the login was taken from the OS username. That OS name does not lock. The exact word `agent` is not. Existing login rows with no recorded source lock on upgrade. sdf does not distinguish that person from their agent. An optional `category` displays as `implementation` when unset. See [Decision categories](../docs/design/decision-category.md). At session start, the skill requires [`scripts/brief`](sdf-decisions/scripts/brief) (or `sdf decision brief`). Before a push, merge, release, deploy, or architecture change, the skill requires [`scripts/check`](sdf-decisions/scripts/check) (or `sdf decision check <action>`), and the agent stops to ask the user when that command exits non-zero.

The skill lives at [`sdf-decisions/SKILL.md`](sdf-decisions/SKILL.md), with helpers in [`sdf-decisions/scripts/`](sdf-decisions/scripts/). `sdf init <agent> --write` copies that whole folder. A `cp -R skills/sdf-decisions …` of the whole skill folder also takes the scripts with it. The commands and fields it uses are those of the `sdf` CLI; see [docs/outcomes.md](../docs/outcomes.md).

### Claude Code

Confirmed from the [Claude Code skills docs](https://code.claude.com/docs/en/skills) (also [Create custom skills](https://claude.com/docs/skills/how-to)).

| Scope | Path |
| --- | --- |
| Personal (all projects on this machine) | `~/.claude/skills/sdf-decisions/SKILL.md` |
| Project (this repository) | `.claude/skills/sdf-decisions/SKILL.md` |

`sdf init claude-code --write` copies the skill to `~/.claude/skills/sdf-decisions`. If that directory already exists, init prints `kept` and leaves it unchanged.

```bash
# Project (run from the repository root). init does not write this path.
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

`sdf init codex --write` copies the skill to `~/.agents/skills/sdf-decisions`. It does not use `~/.codex/skills`. If that directory already exists, init prints `kept` and leaves it unchanged.

```bash
# Project (run from the repository root). init does not write this path.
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

`sdf init qwen --write` copies the skill to `~/.qwen/skills/sdf-decisions`. It does not use `$QWEN_HOME/skills`. If that directory already exists, init prints `kept` and leaves it unchanged.

```bash
# Project (run from the repository root). init does not write this path.
mkdir -p .qwen/skills
cp -R skills/sdf-decisions .qwen/skills/
```

You can also paste the same instructions into `QWEN.md` or `AGENTS.md` if you want them loaded as standing context instead of as a skill.

### Grok Build

Confirmed from the [Grok Build skills guide](https://github.com/xai-org/grok-build/blob/main/crates/codegen/xai-grok-pager/docs/user-guide/08-skills.md) (checked 2026-12-12). Grok Build loads `SKILL.md` skills. It reads user skills from `~/.grok/skills/`, and project skills from `.grok/skills/` in the current directory and at the repository root. It also scans `.agents/skills/` at each of those levels. Project skills load only in a trusted folder. `GROK_HOME` overrides the config directory, which defaults to `~/.grok` ([configuration guide](https://github.com/xai-org/grok-build/blob/main/crates/codegen/xai-grok-pager/docs/user-guide/05-configuration.md)).

| Scope | Path |
| --- | --- |
| Personal (all projects on this machine) | `~/.grok/skills/sdf-decisions/SKILL.md`, or `$GROK_HOME/skills/sdf-decisions/SKILL.md` when `GROK_HOME` is set |
| Project (this repository) | `.grok/skills/sdf-decisions/SKILL.md` (also `.agents/skills/sdf-decisions/SKILL.md`) |

`sdf init grok --write` copies the skill to `~/.grok/skills/sdf-decisions`, or to `$GROK_HOME/skills/sdf-decisions` when `GROK_HOME` is set. That is the same home `sdf init grok` already uses for `config.toml`. If that directory already exists, init prints `kept` and leaves it unchanged. Init does not write a project skill directory.

```bash
# Project (run from the repository root). init does not write this path.
mkdir -p .grok/skills
cp -R skills/sdf-decisions .grok/skills/
```

### Pi

Confirmed from the Pi docs, [Configuration](https://github.com/earendil-works/pi/blob/main/packages/coding-agent/docs/configuration.md) and [Skills](https://github.com/earendil-works/pi/blob/main/packages/coding-agent/docs/skills.md) (checked 2026-12-12). Pi loads `SKILL.md` skills. User skills are in `<agent-dir>/skills/`, where the agent directory defaults to `~/.pi/agent` and can be moved with `PI_CODING_AGENT_DIR`. Project skills are in `.pi/skills/` under the working directory, and load after project trust is granted. Pi also reads the shared `~/.agents/skills/` and `.agents/skills/` folders; project `.agents/skills/` folders are read from the working directory up through its parents, stopping at the repository root.

| Scope | Path |
| --- | --- |
| Personal | `~/.pi/agent/skills/sdf-decisions/SKILL.md` (also `~/.agents/skills/sdf-decisions/SKILL.md`) |
| Project | `.pi/skills/sdf-decisions/SKILL.md` (also `.agents/skills/sdf-decisions/SKILL.md`) |

`sdf init pi --write` copies the skill to `~/.pi/agent/skills/sdf-decisions`. It does not use `PI_CODING_AGENT_DIR`. If that directory already exists, init prints `kept` and leaves it unchanged. Init does not write a project skill directory.

```bash
# Project (run from the repository root). init does not write this path.
mkdir -p .pi/skills
cp -R skills/sdf-decisions .pi/skills/
```

### After installing

`sdf` must be on `PATH`, and the agent should run the commands against the same store `sdf serve` is using (default `~/.sdf/data/sdf-telemetry.sqlite`, or `SDF_DB` / `--db PATH`; an existing `sdf-telemetry.sqlite` in the current directory is used when neither is set). The SessionStart hook installed by `sdf init --write` for Claude Code and Codex stays an inline `sdf decision brief` command. It does not call these skill scripts. Grok Build gets a PreToolUse hook that sets `hookSpecificOutput.additionalContext` to that stdout after the first tool call finishes. The hook reads the session directory on the event. A denied or rejected call tries again, and compact delivers the brief again. Resume does not, because the resumed history still holds it. A Grok session that never calls a tool does not see the brief. Pi does not get a brief hook. For Pi, and for a Grok session with no tool call, the path to the brief is this skill, or running `sdf decision brief`.
