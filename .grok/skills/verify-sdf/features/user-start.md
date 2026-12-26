# User start and stop

On macOS and Linux a new user starts the receiver with `sdf start`, checks it with `sdf status`, and stops it with `sdf stop`. The CLI line printed when `sdf` is run with no command leads with those daemon commands. `sdf serve` stays the foreground command for people developing SDF. On Windows the same docs and the same CLI line name `sdf serve` and do not tell that user to run `sdf start`.

## Sub-features

- `quickstart-readme` prints the `README.md` Quickstart. That section names `sdf install`, `sdf start`, `sdf status`, and `sdf stop`, names macOS and Linux, starts the receiver with `sdf start`, and keeps `sdf serve` as the foreground command.
- `quickstart-index` prints the `docs/index.md` Quickstart with the same checks.
- `missing-command` runs the built `sdf` with no arguments under a temp `HOME`. Exit is 2. stderr does not contain `Start with sdf serve`. It names `sdf install`, `sdf start`, `sdf status`, and `sdf stop`, and it tells a Windows user to use `sdf serve`.
- `serve-foreground` runs `sdf --help` and `sdf serve --help`, then greps `README.md`, `docs/index.md`, and `docs/receiver.md`. `--help` still says `foreground`, and those three files still document `sdf serve`.
- `windows-path` prints every Windows paragraph in `README.md`, `docs/index.md`, and `docs/receiver.md`. Each paragraph names `sdf serve`. A paragraph that mentions `sdf start` also says that command fails, is not supported, or is refused.

## How to get to it (user POV)

- Open `README.md` or `docs/index.md` and read **Quickstart**. On macOS and Linux the first receiver command in that block is `sdf start`. The prose says to stop with `sdf stop`. `sdf serve` is named as the foreground command.
- Run `sdf` with no arguments. The greeting is the first CLI line a new user sees.
- Run `sdf --help`. The `serve` line still says the receiver runs in the foreground.
- On Windows, read the Quickstart and `docs/receiver.md`. Those lines say the daemon commands fail and name `sdf serve`.

## Driving it with drive-user-start

Preconditions:

- `$VERIFY_SDF_BIN` is the binary this run built.
- `$VERIFY_SDF_EVIDENCE` exists.
- `$VERIFY_SDF_REPO` is the checkout whose docs this drive should read. Unset means this repository.
- `sdf --help` prints `foreground`.
- The drive sets `HOME` to a temp directory. It does not read `~/.sdf`. It does not run `sdf start`, `sdf stop`, `sdf status`, or `sdf serve`.

- **One feature.** Run `.grok/skills/verify-sdf/scripts/drive-user-start.sh <feature>` with a name from Sub-features. The script exits 0 only when that feature's checks pass. `result.txt` is `pass`.
- **Commands.** `command.txt` lists every argv in order. `exit-code.txt` has one status per line in the same order.
- **Quickstart.** `quickstart-readme` and `quickstart-index` write the section they read to `quickstart.txt`.
- **Windows.** `windows-path` writes the paragraphs it checked to `windows.txt`.
- **Missing command.** `missing-command` keeps the greeting on stderr. The process status is 2.

## Gotchas

- This drive does not start the daemon. Ports 4317, 4318, and 4320 belong to a real `~/.sdf` receiver on a developer Mac. `sdf start` with a temp `HOME` still binds those ports unless flags override them.
- A base Quickstart can mention `sdf start` and still fail this drive: `docs/index.md` at an older commit starts the receiver with `sdf serve`, and the README Quickstart can omit `sdf status` and `sdf stop`.
- The missing-command check looks for the exact phrase `Start with sdf serve`. A greeting that still leads with `sdf serve` fails even when it also names `sdf start`.
- `windows-path` treats a Windows paragraph that says the daemon commands fail as a refusal, not as an instruction to run `sdf start`.
- `serve-foreground` reads help and docs. It does not launch `sdf serve`.
- Set `VERIFY_SDF_REPO` when the binary and the docs come from different checkouts, such as a base worktree.
- The script deletes its temp home on exit, including on failure. The proof that remains is the evidence directory.
