# Backup journal and rollback

A command that changes a user file first copies it into the backup journal at `~/.sdf/backups` and records the run as one backup set. `sdf rollback` lists the sets, puts one back, and prunes them. When sdf cannot make the copy it changes nothing and exits non-zero.

## Sub-features

- `rollback-empty` lists an empty journal with exit 0, shows `rollback` in `sdf --help`, and prints `{"sets":[]}` shaped JSON with zero sets.
- `rollback-restores-init` runs `sdf init grok --write` over an existing `config.toml`. No `config.toml.sdf-bak` appears. One `complete` set holds a mode 600 copy under `~/.sdf/backups/` that is byte-equal to the original. `sdf rollback --last` restores the bytes and removes the session hook and the `sdf-decisions` skill copy. The rollback is a set of its own and the first set reads `rolled-back`.
- `rollback-gitconfig` runs `sdf init --git-template --set-template-dir` with an existing `~/.gitconfig`. `rollback --last` leaves `~/.gitconfig` byte-equal to the original.
- `backup-refused` makes `~/.sdf/backups` mode 500. `sdf init grok --write` exits non-zero, names `config.toml` on stderr, and leaves `config.toml`, the hook, and the skill directory untouched.
- `rollback-drift-force` appends a line to `config.toml` after the write. `rollback --last` exits non-zero, names the file and its backup copy on stderr, and changes nothing. `rollback --last --force` restores the original, and the edited bytes are a backup copy in some set.
- `rollback-chain-prune` writes Grok then Codex into an empty home, rolls back twice, and finds both `config.toml` files gone. `rollback --prune <id>` removes that id from the list.

## How to get to it (user POV)

- Run any writing command, for example `sdf init grok --write`. It prints the backup set id.
- `sdf rollback` lists sets newest first. `sdf rollback --json` prints the same list for a script.
- `sdf rollback --last` or `sdf rollback <id>` puts a set back. `--force` overrides a refusal for a file edited since.
- `sdf rollback --prune <id>...` or `sdf rollback --prune --before <time>` deletes sets.

## Driving it with drive-rollback

Preconditions:

- `$VERIFY_SDF_BIN` is the binary this run built, and `$VERIFY_SDF_EVIDENCE` exists.
- `jq` and `git` are on `PATH`.
- The drive runs every `sdf` call under `env -i HOME=<temp> PATH=$PATH`. It does not read the real `~/.sdf` or `~/.gitconfig`.

- **One feature.** Run `.grok/skills/verify-sdf/scripts/drive-rollback.sh <feature>` with a name from Sub-features. The script exits 0 only when every check of that feature passes. `result.txt` is `pass`, or the first failed check.
- **Commands.** `command.txt` lists every `sdf` argv in order. `exit-code.txt` has one status per line in the same order.
- **Output.** `stdout.txt` and `stderr.txt` hold each command's output under a `$ sdf ...` line.
- **Sets.** `sets.json` is the last `sdf rollback --json` the drive read.

## Gotchas

- A drive is several commands, so `command.txt` and `exit-code.txt` have several lines. The other drives have one.
- `backup-refused` and `rollback-drift-force` expect a non-zero status from one command. That status is the feature.
- `rollback-chain-prune` starts from an empty home, so every file is `created` and rollback deletes it.
- `backup-refused` cannot fail as root, because root ignores mode 500. Run the drive as a normal user.
- Paths in the evidence point into a temp home that the drive deletes on exit. The backup copies it compared are gone. The checks ran before the delete.
- `write-omits-variables` in the Grok drive now also leaves a journal under its temp `HOME`. That drive does not check it.
