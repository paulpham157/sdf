# Tasks

`sdf task declare` records what a piece of agent work has to pass, before
the agent starts. It runs nothing. [`sdf verify`](verify.md) reads the
declared task and runs its checks against a submitted revision.

[![sdf task declare writes a canonical sdf.task/v1 hash to .sdf/tasks, the data dir, and an optional ledger; sdf verify reads the task from a protected --task-ref.](diagrams/11-task-declare.png)](diagrams/11-task-declare.png)

Source: [11-task-declare.tldr](diagrams/11-task-declare.tldr) (open in [tldraw](https://www.tldraw.com); the official file extension is `.tldr`).

```bash
sdf task declare --id add-widget --title "Add the widget" \
  --check 'unit=go test ./...' --designated 'unit=internal/**/*_test.go' \
  --check 'accept=sh scripts/accept.sh' --write
sdf task show add-widget
```

Or from a JSON file (`--file PATH`, `-` for stdin):

```json
{
  "id": "add-widget",
  "title": "Add the widget",
  "objective": "optional free text",
  "base": "HEAD",
  "secret_scan": true,
  "criteria": [
    {"name": "unit", "argv": ["go", "test", "./..."], "timeout_s": 600,
     "expect_exit": 0, "designated": ["internal/**/*_test.go"]}
  ]
}
```

Flags override the file's `id`, `title`, `objective`, and `base`.
`--no-secret-scan` stores `secret_scan: false` (the field is true by
default, including when a file omits `secret_scan`). [`sdf verify`](verify.md)
then skips its scan of added lines for secrets, and a secret in the diff
no longer fails verification (`SECRET_IN_DIFF`). Each `--check` adds a
criterion. A `--check` command is split on spaces with no quoting and runs
without a shell. `--timeout SECONDS` sets the timeout for each criterion
added with `--check`; it must be a positive number of seconds, and if the
flag is omitted those criteria use the default 600 s. It does not change
criteria already in the file. Use the file for anything else.

## What is declared

A task id, and each criterion name, is 1 to 128 ASCII letters, digits,
`.`, `_`, or `-`, starting with a letter or digit. Case is kept (a ULID is a
valid id), but declaring an id that differs only by case from a task already
in `.sdf/tasks` or the data dir is refused. Such an id is also valid UTF-8
with no newline or control character, which the ledger
([docs/ledger.md](ledger.md)) requires of every id.

`--repo` may be any directory inside the work tree; the task file goes under
the repository's top level.

The task is pinned to a **base revision** (`--base`, default `HEAD`),
resolved to a full commit SHA and its tree id. Only committed content
counts: an uncommitted edit in the working tree is not read. A base that
starts with `-` is refused (exit 1) before git runs, so it can never be read
as a git option.

Each criterion has a name, an argv, a timeout (default 600 s), an expected
exit code (default 0), and **designated** globs: the files the check depends
on, usually its tests. `**` matches any number of directories. Each glob
must match at least one file at the base, or the declaration is refused.

`designated_files` lists every file those globs match at the base, plus any
argument in a criterion's argv that names a file at the base
(`sh scripts/accept.sh` designates `scripts/accept.sh`), plus the makefile
when the command is `make`. A path inside a shell string (`sh -c "..."`) is
not found. Each file is recorded with its git mode, blob id, and sha256, so
verify can tell whether the submitted revision changed the tests that judge
it.

Every criterion has to designate at least one file, or the declaration is
refused. For `go test` and `go vet`, the `_test.go` files and `testdata`
directories of the packages named by relative patterns (`.`, `./x`,
`./x/...`; none means `.`) are designated automatically, with `go.mod` and
`go.sum`; import-path patterns are not resolved. A criterion run by a shell
or interpreter with no designated glob is accepted with a warning: what its
script sources or imports is not pinned.

A designated symlink records its target string, and the file it points to
is designated as well (through a chain of links). A link that points
outside the repository, to a directory, or to nothing is refused.

## Canonical form and hash

The stored task (schema `sdf.task/v1`) is RFC 8785 (JCS) JSON: keys sorted,
no whitespace, integers only. Criteria are sorted by name, globs and files
by path, so the order you declare them in does not change the hash.

```
task_hash = "sha256:" + hex(sha256("sdf.task/v1\n" + canonical))
```

The time of declaration is not in the hash, so declaring the same task twice
is a no-op. Declaring an existing id with anything different (a title, a
check, or the same flags after `HEAD` moved) is refused when a copy of that
id is found in a place this declaration reads (see below). That is a local
check, not a global one: after the data dir copy is deleted, or from a
branch or clone without the `.sdf/tasks` file, a different task can be
declared under the same id. Which declaration counts is decided later by
the copy the verifier trusts (the file on the protected branch). Declare a
new id rather than reusing one.

A stored file must be exactly the canonical bytes, plus at most one
trailing newline. A reformatted or extended file is refused rather than
re-hashed. A hand edit that keeps the canonical form (for example a changed
title, with keys still sorted and no whitespace) is accepted: it is a
different task with a different hash. Nothing in the file says who wrote
it, so protect the copy you trust (review on the protected branch).

## Where it is stored

- `--write` puts it at `.sdf/tasks/<id>.json` in the repository. Commit
  that file on a protected branch. [`sdf verify`](verify.md) reads the task
  from `--task-ref` (that branch, as `REF:.sdf/tasks/<id>.json`), not from
  the working tree or the submitted revision. The [`sdf verify` GitHub
  Action](action.md) passes `--task-ref` for the pull request's base branch.
  When the pull request that does the task has merged, delete
  `.sdf/tasks/<id>.json` from the branch tip. The verdict is already in the
  ledger and on the issue. The copy that was verified stays in git at the
  commit that ran it (`git show <commit>:.sdf/tasks/<id>.json`). Do not
  move the file into a `done/` directory, and do not add a status field to
  schema `sdf.task/v1`. After the file is gone, the SessionStart hook no
  longer exports that id as `SDF_TASK`.
- `$XDG_DATA_HOME/sdf/tasks/<id>.json` (default
  `~/.local/share/sdf/tasks/`, directory mode 0700), read-only, outside the
  repository. Files are written to a temporary name and then linked into
  place, so a copy is never half written and never replaced.
  `--data-dir DIR` moves it, `--no-data-dir` skips it.
- The SDF ledger ([docs/ledger.md](ledger.md)), the hash-chained store for
  tasks, evidence, and verdicts, only when you pass `--ledger PATH` or set
  `$SDF_LEDGER`. There is no default ledger path for `sdf task`. The ledger
  is prepared before any copy is written, so a ledger that cannot be
  written stops the declaration (exit 1) with nothing written anywhere.
  `sdf task show --ledger PATH` reads it and never creates it.

Every place is read before anything is written. If any one already holds
the id with a different hash, nothing is written. `sdf task show` reads
every place, checks each copy is canonical, and fails if they disagree.
`--json` prints the canonical JSON, indented for reading; the stored hash
covers the compact form. Without `--json`, a text listing is printed.

## SDF_TASK and the agent skill

`SDF_TASK` is the id of the task this session is working on. The file is
`.sdf/tasks/$SDF_TASK.json` under `${CLAUDE_PROJECT_DIR:-.}` (the working
directory when `CLAUDE_PROJECT_DIR` is unset). `sdf init` for every agent
prints a short note that names `SDF_TASK`, says Claude Code's SessionStart
hook sets it, says other agents must `export SDF_TASK=<id>` in the
launching shell (or the skill falls back to listing `.sdf/tasks`), and
points at [skills/sdf-task/SKILL.md](../skills/sdf-task/SKILL.md) with the
same kind of `cp -R` command as the sdf-decisions skill.

Claude Code gets that resolution as its own SessionStart hook, next to the
decision-brief hook, with the same 2 second timeout and the same
`GROK_HOOK_EVENT` guard. A Grok session that also reads
`~/.claude/settings.json` exits before any task file is read. Codex keeps its decision-brief command; this hook is not added to other agents.
The hook does not run `sdf`. It only looks at file names.

An id is the task id from above: 1 to 128 ASCII letters, digits, `.`,
`_`, or `-`, starting with a letter or digit. The hook checks that
pattern with `LC_ALL=C`, so the ranges stay ASCII. A file whose name is
not that id plus `.json` is ignored, so a name cannot be written into
the env file or run as shell. The stem is the file name with `.json`
removed, and a newline in the name stays in the stem, so the name is
ignored. A name the shell glob `*.json` does not select (a
leading `.`) is ignored too. When several ids are listed, they are in
C-locale byte order.

The hook is fail-open. It exits 0, including when the env file cannot be
written. It never blocks the session.

- `SDF_TASK` is set and `.sdf/tasks/$SDF_TASK.json` is a regular file: keep
  it. Write nothing. Print nothing.
- `SDF_TASK` is set, the id is valid, and that file is gone: do not pick
  another id. When `CLAUDE_ENV_FILE` is set and names a regular file,
  append `unset SDF_TASK`.
  Print one line: `sdf: task <id> is gone; do not recreate it or guess another. See skills/sdf-task/SKILL.md`.
- `SDF_TASK` is set and is not a task id: do not open a path with it, do
  not print the value, and do not pick another id. When `CLAUDE_ENV_FILE`
  is set and names a regular file, append `unset SDF_TASK`. Print one line: `sdf: SDF_TASK is not a task id; do not recreate it or guess another. See skills/sdf-task/SKILL.md`.
- `SDF_TASK` is unset and exactly one valid task file is present: when
  `.sdf/tasks/<id>.json` is a regular file and `CLAUDE_ENV_FILE` is set
  and names a regular file, append `export SDF_TASK='<id>'`. Print
  nothing. If that regular file is missing, write nothing.
- `SDF_TASK` is unset and no valid task file is present: do nothing.
- `SDF_TASK` is unset and more than one valid task file is present: set
  nothing. Print one line: `sdf: SDF_TASK is unset and several tasks match: <ids>; ask which one this session is working on. See skills/sdf-task/SKILL.md`.

Writes happen only when `CLAUDE_ENV_FILE` is set and names a regular
file. The hook does not create a missing path, and it does not write to
a directory or a FIFO. That variable is how Claude Code's SessionStart
hook exports into the session. Claude Code creates the env file before
hooks run. Other agents leave it unset, so this command writes nothing
for them. The deleted-task line and the several-tasks line are still
printed, so a session that shows hook stdout still sees them. A single
task is not exported and nothing is printed in that case. An empty
`SDF_TASK` is treated as unset.

The skill at `skills/sdf-task/SKILL.md` tells the agent that the task is
`$SDF_TASK`, to read it with `sdf task show`, to run the criteria with
`sdf verify` as [docs/verify.md](verify.md) documents, and not to edit
`.sdf/tasks/` or a file listed as designated (`sdf task show --json`).
If `SDF_TASK` is unset, ambiguous, or the task is missing, the skill says
to stop and not declare or edit a task. That prompt is unproven. It has
not been measured. The decisions skill's recall on the labeled set is 0
([#284](https://github.com/paulpham157/sdf/issues/284)). Do not treat the
file as evidence that an agent will follow it. Handing the task to an
agent (Route) is not part of this hook.
