# Contributing

## Agent guidance

Agents are the primary builders of this repository. Before editing, read
these, in order:

1. [AGENTS.md](AGENTS.md). Build and test commands, what this collector
   does not do, and the rule for `tests/samples/`.
2. [README.md](README.md). The short overview for a person: what SDF is,
   how to install it, the quickstart, supported agents, configuration, and
   links onward. Keep it that short. The command list and a source build
   belong in this file.
3. [docs/](docs/). The published behavior. The index is the
   [Documentation](README.md#documentation) table in the README. When
   behavior changes, update the doc that describes it rather than growing
   the README. Developer and internal notes are indexed
   [below](#developer-and-internal-documentation).

This file then has [building from a clone](#development-setup), the
[command list](#usage), and the [checks](#checks). Report a vulnerability
the way [SECURITY.md](SECURITY.md) describes.

## Development setup

People install `main` with `go install ...@main`, as in the
[Quickstart](README.md#quickstart). That needs Go 1.26 or newer.
Or build from source (no C compiler needed):

```bash
git clone https://github.com/paulpham157/sdf && cd sdf && make build
```

`make build` writes static `./sdf` and `./sdf-server`. The SQLite driver is pure Go
(`modernc.org/sqlite`), so the build keeps `CGO_ENABLED=0`. Other targets
are in [AGENTS.md](AGENTS.md). Pull-request and post-merge checks are
[below](#checks).

## Usage

Every command prints its flags with `--help` (or `sdf help <command>`).

| Command | What it does |
| --- | --- |
| `sdf install` | Create `~/.sdf`, copy the binary to `~/.sdf/bin/sdf`, migrate `~/.config/sdf` |
| `sdf start` | Self-daemonize the receiver (macOS/Linux/Windows); logs under `~/.sdf/log/` |
| `sdf stop` | Stop the daemon recorded in `~/.sdf/sdf.pid` |
| `sdf status` | Show whether the daemon is running and where PID, DB, and logs live |
| `sdf restart` | Stop then start the daemon |
| `sdf serve` | Receive OTLP/HTTP in the foreground and store it in local SQLite. gRPC and the UI are `sdf-server` |
| `sdf init` | Print or write the settings that point an agent at the receiver |
| `sdf summary` | Print sessions: duration, tokens, tool calls, and cost |
| `sdf decision` | Record, link, list, graph, brief, check, retract, confirm, audit, scope, check path touches, or pre-push decisions (`add`, `link`, `list`, `graph`, `brief`, `check`, `retract`, `confirm`, `audit`, `scope`, `touches`, `pre-push`) |
| `sdf audit` | Verify or print the head of the optional hash-chained ledger (`verify`, `head`). An older file may still hold an `sdf.task/v1` record. Nothing in this release appends a new task record. |
| `sdf report` | Print one task, its criteria, its evidence, and each verdict hash from the ledger (`--task`, `--format md\|json`). It does not append. |
| `sdf label` | Store short analysis tags for one session (`--session`, `--variant`, `--harness`, `--parent-run`, `--phase`, `--trial`, `--task`, `--stop-reason`, `--gate`) |
| `sdf compare` | Group labelled sessions by variant, task, and parent run with cost, merge outcome, and a Wilson interval |
| `sdf reverts` | Report whether commits linked to labelled sessions were reverted (`--repo`) |
| `sdf verify` | Warn on the working tree when a decision is missing or inactive, or a changed Go file's tests stay green |
| `sdf redact` | Apply selective storage to rows already in a database |
| `sdf ingest-session` | Store reasoning blocks from a copied Grok session folder (`--path DIR`) |
| `sdf check` | Run the embedded local cases against the summary |
| `sdf prices refresh` | Fetch the OpenRouter catalog into the local price cache (the only command that uses the network for prices) |
| `sdf version` | Print version, commit, build date, Go version, and platform (`sdf --version` and `sdf -v` are the same) |

`sdf decision` relations include `supersedes`, `refines`, `blocks`,
`conflicts_with`, `constrains`, `implements`, `validates`, and
`contradicts`. `list` and the UI show blocked and conflicted records;
`graph` (also `GET /api/decisions/graph` and the UI's Decisions tab)
shows chapters, endings, and explored %; `brief` prints a ranked,
size-capped list of active constraints, blocked, and conflicting
decisions; `audit` reports unlinked decisions and commits (exit 1 on
findings); `check` exits 1 when an in-force decision forbids `push`,
`merge`, `release`, `deploy`, or an architecture change. `sdf init
--write` for Claude Code and Codex also installs
a SessionStart hook that runs `sdf decision brief` (no flags, 2s timeout,
fail-open). `sdf init grok --write` injects that brief through PreToolUse
`additionalContext` after the first tool call finishes, again after a
denied or rejected call, and again after compact. The brief
reads the session directory. A Grok session that never calls a tool does
not see it. Pi, Qwen Code, and Cursor run the command or
use the `sdf-decisions` skill
([Decisions at session start](docs/agents.md#decisions-at-session-start)).
`sdf init` does not install a SessionStart hook that sets a task id.
The `pre-push` git hook from `sdf init --git-hooks --db PATH` warns
about pushed commits that implement no decision
([pre-push decision check](docs/receiver.md#pre-push-decision-check)).
Details are in [docs/outcomes.md](docs/outcomes.md).

Authentication is off by default; keep the binds on localhost.

## Checks

Pull request checks and the post-merge checks are different workflows. A push
to `main` does not repeat the pull request matrix. Main CI does not deploy or
publish a release. The Docs workflow deploys the documentation site when `docs/`
or the site config changes on `main`. Only the Release workflow creates a
release, as a draft, when a version tag matching `v[0-9]+.[0-9]+.[0-9]+*`
(for example `v0.1.0` or `v0.1.0-rc.1`, not `v1`) is pushed. Publishing a
stable release (not a draft or prerelease, and a tag that is exactly
`vMAJOR.MINOR.PATCH`) opens a pull request that updates `CITATION.cff`. The
Citation workflow dispatches a gitleaks scan of that pull request's
`base..head` range and waits for it. It posts the ruleset status and merges
only when the repository variable `CITATION_AUTOMERGE` is exactly `true`.
That variable is off until a maintainer sets it. Cite this repository reads
the default branch, so it stays stale until that pull request merges.

| Workflow | When | Why |
| --- | --- | --- |
| PR CI (`.github/workflows/pr.yml`) | `pull_request` opened, new commits (`synchronize`), or reopened | Fast feedback before merge: `gofmt` and staticcheck on the stable Go toolchain, `go vet` and `go test` on oldstable and stable, a Windows job that runs the daemon tests on `windows-latest`, a `release toolchain (go.mod)` job that checks the `toolchain` line against the Go binary goreleaser would use, and a gitleaks scan of the commits in the pull request. |
| Main CI (`.github/workflows/main.yml`) | `push` to `main` | Fuller check of the merged tree: one stable `go test` (a squash of a stale branch can fail even when each side passed), `go test -race`, build `sdf` and `sdf-server` with `CGO_ENABLED=0` and run `tests/samples` through `sdf serve` over HTTP and through `sdf-server` over gRPC then `sdf summary`, a Goreleaser snapshot uploaded as a workflow artifact, CodeQL, and gitleaks over main's history. |
| Release (`.github/workflows/release.yml`) | `push` of a tag matching `v[0-9]+.[0-9]+.[0-9]+*`, nothing else | `go test`, then `goreleaser release --clean`: archives for linux, darwin, and windows on amd64 and arm64 plus `checksums.txt`, uploaded to a draft GitHub Release that a maintainer publishes by hand. This job has `contents: write` to upload the draft. |
| Citation (`.github/workflows/citation.yml`, `.github/workflows/citation-gitleaks.yml`) | a GitHub Release is published, and it is not a draft or prerelease | Opens `citation/vMAJOR.MINOR.PATCH` from the default branch and a pull request that sets `version` (no leading `v`), `date-released` (the UTC calendar date of `published_at`), and the release tag's peeled commit in `CITATION.cff`. Skips drafts, prereleases, tags that are not `vMAJOR.MINOR.PATCH`, a file that already matches, and a release older than the version already in the file. The release tag is not moved. A `GITHUB_TOKEN` pull request does not start PR CI, so the Citation job dispatches `citation-gitleaks.yml` on that branch. The scan is the same `base..head` range as PR CI, not a scan of every branch. GitHub does not count a `workflow_dispatch` job check toward a ruleset. The ruleset check is named `gitleaks (full history)` because that is the PR CI job name. The job posts a commit status of that name and merges only when the repository variable `CITATION_AUTOMERGE` is exactly `true`. Otherwise it leaves the pull request for a human. Cite this repository stays stale until that merge; confirm the pull request merged before sending people to Cite. `contents: write` on that job is repo-wide. The updater refuses to point the contents API at the default branch; the permission itself does not. `pull-requests: write`, `actions: write`, and `statuses: write` are the other permissions on that job. The token is not left in git config. A merge made with `GITHUB_TOKEN` does not start Main CI or the push gitleaks job. The concurrency group cancels a queued citation job and does not cancel one that has already started. If opening the pull request returns 403, turn on Settings → Actions → General → Workflow permissions → Allow GitHub Actions to create and approve pull requests, then re-run; the branch is already written. |
| Scheduled (`.github/workflows/schedule.yml`) | Mondays 03:17 UTC | Depends on time, not on a new commit: `govulncheck` (new advisories) and a gitleaks scan of every branch. |
| Docs (`.github/workflows/docs.yml`) | `pull_request` or `push` to `main` when `docs/`, `skills/`, or the site config changes; also `workflow_dispatch` | On a pull request, `mkdocs build --strict` only. On `main`, that same build is uploaded and deployed to GitHub Pages. The intended URL is `https://docs.softwaredecisionfabric.tech/` after the one-time setup below. Until then the site is at `https://paulpham157.github.io/sdf/`. |

[![Repository workflows: PR CI, Main CI, Docs (site build and Pages deploy), Release (version-tag draft), and the Monday scheduled scan.](docs/diagrams/09-ci-workflows.png)](docs/diagrams/09-ci-workflows.png)

Source: [09-ci-workflows.tldr](docs/diagrams/09-ci-workflows.tldr) (open in [tldraw](https://www.tldraw.com); the official file extension is `.tldr`).

The branch ruleset (id 26272056) requires the check name `gitleaks (full history)`. On a
human pull request that check is the PR CI job, and the scan is that pull
request's commit range, not every branch. The citation scan is the same
`base..head` range. The check's name is the ruleset context; it does not
mean the citation workflow scans every branch. The ruleset requires that
check before the default branch updates. It does not pin the check to the
GitHub Actions app (integration 15368), so a commit status with that
context satisfies it. Any token with `statuses: write` can post that
status. When `CITATION_AUTOMERGE` is exactly `true`, the Citation workflow
posts it on the citation head SHA only after a fresh
`GET /repos/{owner}/{repo}/actions/runs/{id}` reports the dispatched run as
`completed` / `success` for that head SHA and that base SHA, on that
citation branch, for `.github/workflows/citation-gitleaks.yml`, and only
after the branch tip is still the verified `github-actions[bot]` citation
commit whose `CITATION.cff` bytes are the ones just written. It then
merges, and it reads the tip again immediately before the merge. That
merge is how `CITATION.cff` lands on the default branch. The merge also
reads every page of the pull request file list and stops unless the list
is exactly one file, `CITATION.cff`, with status `modified` and no
previous filename. A `GITHUB_TOKEN` merge does not start Main CI or the
push gitleaks job on `main`.

An existing `citation/vMAJOR.MINOR.PATCH` branch is reused when its tip is
the default branch, or when it is strictly behind that branch. A branch
that is behind is fast-forwarded to the default branch. A branch that is
ahead is reused only when every commit the default branch does not already
contain is a verified single-parent commit authored and committed by
`github-actions[bot]` with this updater's message. A diverged branch, a
commit by anyone else, or a compare the API does not return in one page
fails the job and leaves the ref in place. The ref is not force-pushed.

The job's permissions are `contents: write`, `pull-requests: write`,
`actions: write`, and `statuses: write`. `contents: write` is repo-wide.
Only `putCitation` refuses the default branch. The workflow grants nothing
else. `CITATION_AUTOMERGE` is off by default, so the status is not posted
and the pull request is not merged. This workflow cannot change the
ruleset. Before setting `CITATION_AUTOMERGE` to `true`, pin ruleset
26272056's required check `gitleaks (full history)` to GitHub Actions
(integration 15368), or explicitly accept the unpinned-check risk.
Pinning that check to GitHub Actions breaks the post-and-merge path
unless a bypass is configured: a commit status posted with `statuses: write`
is not a check from the GitHub Actions app, so the ruleset will reject the
merge.

Run the pull request checks locally:

```bash
make fmt-check
make staticcheck
make vet
make test
make pricing-audit
```

`make staticcheck` compiles staticcheck 2026.2.2 (`honnef.co/go/tools`
v0.8.2). CI installs that same release as a checksum-verified binary.
`make fmt-check` uses whatever `gofmt` is on `PATH`; CI uses the stable
toolchain.

The post-merge checks:

```bash
make race
make e2e
```

`make e2e` builds the static `./sdf` and `./sdf-server` binaries and runs `tests/e2e` (`go test -tags e2e`).
Plain `go test ./...` does not build that package. The same run includes the
Declare, Verify, Record baseline in `tests/e2e/dvr_loop_test.go` (scenarios
A–K, N, and one subtest each for F2/P1 and K2/P2). A hole is recorded as
the current expectation; the failure names the issue that flips it.

### Code that writes a user file

A command that creates, overwrites, or removes a user file does it through
`internal/backup`, so the file is copied into a backup set before it
changes. The [receiver guide](docs/receiver.md#backups-and-rollback)
describes the backup journal and `sdf rollback`.

- The command begins one run with `beginBackup` in `internal/cli` and
  closes it with `closeBackup`, which prints the set id.
- Write a file with `Run.Write`, remove one with `Run.Remove`, remove an
  empty directory with `Run.RemoveDir`, and wrap a program that writes
  files itself (`git config --global`) in `Run.External`. Do not call `os.WriteFile`, `os.Rename`, `os.Remove`, or
  the other `os` write functions on a user file.
- `TestWritesGoThroughBackup` in `internal/backup/writes_test.go` scans
  every non-test `.go` file outside `internal/backup` and fails on a direct
  write. A file the journal leaves out (the telemetry database, logs, the
  PID file, temp files) has an entry in `writeAllowlist` with its reason.
  An entry that matches no write also fails the test. The scan reads
  syntax. It finds the `os` and `io/ioutil` write functions, the raw
  `syscall` and `golang.org/x/sys/unix` ones, and `git config` with
  `--global`, `--system`, or `--file` spelled as literal arguments. It does not see a write that a dependency
  or another program makes, a method on an `*os.File` that was opened for
  reading, or a write placed inside the function given to `Run.External`.
  Review those by hand.
- `TestJournalInvariants` in `internal/backup/invariants_test.go` runs the
  journal over every small scenario of writes, crashes, user edits, and
  rollbacks. After a change to `internal/backup`, follow
  `.grok/skills/verify-backup-journal/SKILL.md`. It runs the deeper bound
  and the mutants.
- Non-test code in `internal/backup` does not use `defer`. The invariants
  test kills sdf with a panic at a rename, and a deferred call would run
  where a dead process runs nothing. `TestJournalCodeNeverDefers` fails on
  one.

## Documentation site

The Markdown under `docs/` is built with [MkDocs](https://www.mkdocs.org/)
and the [Material](https://squidfunk.github.io/mkdocs-material/) theme.
Pages render the existing files with no rewrite of their body text.
Mermaid fences and search are enabled. Each page has a View on GitHub
link to that page's source file. The header has a Website link to the
product site, on desktop and on a phone. That control is
`docs/overrides/partials/header.html`, a copy of the mkdocs-material 9.8.2
header partial, and it has to be re-synced when Material is upgraded. The
theme follows `design/tokens.css` (see [`design/tokens.md`](design/tokens.md)), including
a dark scheme the reader can select. The app UI stays light.
Skill files under `skills/` are included at build time so the relative
links already in the docs keep working.

Build or preview locally:

```bash
python3 -m venv .venv-docs
.venv-docs/bin/pip install -r requirements-docs.txt
make docs          # mkdocs build --strict
make docs-serve    # http://127.0.0.1:8000/
```

`--strict` fails the build on a broken internal link or missing anchor.
`.venv-docs/` and the generated `site/` directory are gitignored.

### One-time GitHub Pages setup

Do this **before** merging a change that deploys the docs site to
`main`. The workflow does not enable Pages, create DNS records, or
change repository settings. If Pages is not enabled first, the deploy
job on the merge commit will fail; after you enable it, re-run the
Docs workflow on `main` (`workflow_dispatch`).

1. In the repository on GitHub: **Settings → Pages → Build and
   deployment → Source**, choose **GitHub Actions**.
2. After Pages is enabled, merge the docs-site change (or any later
   change that triggers the Docs workflow) to `main`, or run the
   **Docs** workflow from the Actions tab (`workflow_dispatch`) on
   `main`. Until a custom domain is attached in the Pages settings,
   the site is at `https://paulpham157.github.io/sdf/`.
3. Custom domain (optional, intended production URL):
   - Create a DNS `CNAME` record for `docs.softwaredecisionfabric.tech`
     pointing at `paulpham157.github.io`.
   - In **Settings → Pages → Custom domain**, enter
     `docs.softwaredecisionfabric.tech` and wait for the TLS
     certificate. Turn on **Enforce HTTPS** once it is ready.
   - Do not add a `CNAME` file to the built site. Setting the domain
     only in the Pages settings keeps
     `https://paulpham157.github.io/sdf/` working as a fallback.
4. If the GitHub `github-pages` environment is created with required
   reviewers, a maintainer has to approve the first deploy.

No extra token or Actions secret is required. The deploy job uses the
default `GITHUB_TOKEN` with `pages: write` and `id-token: write`.

## Developer and internal documentation

The site at <https://docs.softwaredecisionfabric.tech/> is for people
learning and using `sdf`. The notes below stay in this repository.
`CONTRIBUTING.md` is their index. Skill pages live in `skills/` and are
published under Reference, because they tell an agent how to record and
check decisions. Record user-visible changes in `CHANGELOG.md` under
`[Unreleased]`.

| Document | What it covers |
| --- | --- |
| [design/tokens.md](design/tokens.md) | Shared cream, charcoal, and rust tokens, and how the UI, the docs site, and the landing page use them. Sits beside `design/tokens.json`, `design/tokens.py`, and `design/tokens.css`. |
| [dev-docs/gaps.md](dev-docs/gaps.md) | Known limits of the collector and the summary |
| [dev-docs/sdf-task-manual-run.md](dev-docs/sdf-task-manual-run.md) | Historical note from #405: one manual Grok Build run against the removed `sdf-task` skill. Two samples, not a measurement. The skill and `sdf task` are gone. |
| [dev-docs/openrouter-pricing-audit.md](dev-docs/openrouter-pricing-audit.md) | Audit of the bundled OpenRouter prices against vendor pages (#435), rerun with `make pricing-audit` or `go run ./tools/pricingaudit`. |
| [GLOSSARY.md](GLOSSARY.md) | Shared domain terms (agents, hook export, session open, stop reminder, backup set, backup journal) |
| [dev-docs/research/session-boundary.md](dev-docs/research/session-boundary.md) | How each agent marks session open and close |
| [dev-docs/research/user-prompt-extraction.md](dev-docs/research/user-prompt-extraction.md) | How to separate user-typed prompt text from harness text. Local transcript shapes were checked live on 2026-11-27 (Linux, non-interactive); some rows remain needs verification. The experimental filter is `internal/promptextract`. |
| [dev-docs/research/expect-fail-415.md](dev-docs/research/expect-fail-415.md) | Ticket 415, observed on `e44b91c` while `sdf task declare` still existed. The command is gone. The note stays as a record of that run. |
| [dev-docs/research/lite-client-275.md](dev-docs/research/lite-client-275.md) | Tickets 275 and 277: a lite client on the user machine, one shared server for many people. Four gaps before any code. |
| [dev-docs/research/recall-trial-284.md](dev-docs/research/recall-trial-284.md) | Ticket 284: a local recall export without log bodies. The judge must abstain. |
| [dev-docs/research/summary-escape-useful.md](dev-docs/research/summary-escape-useful.md) | Ticket 474: whether `tests/action/summary_escape.sh` fails when each claimed behavior is removed from the job-summary writer. Measured on `fdb2f1a`. The task layer was not changed. |
| [dev-docs/diagrams.md](dev-docs/diagrams.md) | How to open, edit, and render the documentation diagrams. Figures are moving to Excalidraw with `make diagrams`; remaining `.tldr` pairs stay until converted. PNGs stay in `docs/diagrams/` because the user guides embed them. |
| [docs/adr/README.md](docs/adr/README.md) | Architecture decision records. [ADR 0002](docs/adr/0002-diagram-tool-excalidraw-ci.md) moves docs figures to Excalidraw with CI render (supersedes [ADR 0001](docs/adr/0001-diagram-tool-excalidraw-vs-tldraw.md)). |

When a limit or a session-boundary fact changes, update the matching file
here and the user guide in `docs/` that describes the behavior. When the
user-prompt rules change, update
`dev-docs/research/user-prompt-extraction.md` and `internal/promptextract`
together. That note stays internal.

