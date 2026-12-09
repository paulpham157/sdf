# Diagrams

These drawings follow the Go and workflow code on `origin/main`. Where a
document used to disagree with the code, the drawing shows the code.

Most entries are still a tldraw document (`.tldr`) and a hand-exported
PNG. [ADR 0002](../docs/adr/0002-diagram-tool-excalidraw-ci.md) moves
figures to Excalidraw with a headless CI render. The first converted
figure is `12-claude-code-spans` (`.excalidraw` plus PNG). Convert a
figure when it next changes; do not keep editing its `.tldr`.

The sources and the PNG renders stay in `docs/diagrams/`. The user
guides embed those images. This file is the authoring index for
contributors.

The checked-in PNG is a 2× render, about 1152 pixels wide, meant to sit
in the docs column at about 576 CSS pixels. The background is
`#F6F1E8`. Text is charcoal `#2F3640`. A rust stroke `#C65A2E` marks one
highlighted step. Secondary ink is `#4E5864`, which stays at or above
4.5:1 on that cream. There is no second title inside the picture; the
page heading is the title.

## Open and edit (Excalidraw)

For a figure that already has a `.excalidraw` file:

1. Open [excalidraw.com](https://excalidraw.com) or the
   [Excalidraw VS Code extension](https://marketplace.visualstudio.com/items?itemName=pomdtr.excalidraw-editor).
2. Load the `.excalidraw` file. Keep roughness **0** (architect), canvas
   `#F6F1E8`, text `#2F3640`, highlight `#C65A2E`, secondary `#4E5864`.
3. Save the JSON next to the PNG.
4. From the repo root, with Node 22+ and Chromium (or
   `EXCALIDRAW_BROWSER_PATH`):

```bash
make diagrams        # write PNGs
make diagrams-check  # fail if a committed PNG drifts (CI gate)
```

`docs/diagrams` pins `@excalidraw/cli` 1.2.0. The Docs workflow runs
`npm run check` with Playwright Chromium: render must succeed, the cream
corner must stay `#F6F1E8`, and width/height must stay within 32×64
pixels of the committed PNG (font metrics can shift a little across
CPU architectures). Bytes still differ across browsers; after editing
a scene, run `make diagrams` and commit the new PNG.
`SDF_DIAGRAMS_STRICT=1` (or `npm run check -- --strict`) adds a byte
hash compare when you are on the same browser stack. Do not add
`mkdocs-excalidraw`. Keep each flag on its own line.

## Open and edit (tldraw, until converted)

1. Open [tldraw](https://www.tldraw.com).
2. Use **File → Open** and choose the `.tldr` file (or drag it onto the
   canvas).
3. Edit as needed, then **File → Save** to write a new `.tldr`.
4. Re-export a PNG at 2×, about 1152 pixels wide, on `#F6F1E8`, with
   the charcoal and rust colors above. tldraw.com’s own export uses its
   default blue, purple, green, and orange, so do not check that file
   in unchanged. Prefer converting the figure to Excalidraw instead of
   extending the `.tldr`.

The [tldraw VS Code extension](https://marketplace.visualstudio.com/items?itemName=tldraw-org.tldraw-vscode)
also opens `.tldr` files. Keep the source and `.png` names in lockstep.

## Diagrams

### 01 Architecture

Agents export OTLP to `sdf serve`, which redacts content by default and
writes local SQLite. The UI and `sdf summary` / `sdf decision` read
that store. `sdf task declare`, `sdf verify`, the ledger, and the
GitHub Action sit beside collection. The Action invokes verify and does
not open a ledger.

- Source: `README.md` and `docs/index.md` (How it works); `internal/cli/cli.go`; `internal/server`; `.github/actions/sdf-verify`
- Files: [01-architecture.tldr](../docs/diagrams/01-architecture.tldr), [01-architecture.png](../docs/diagrams/01-architecture.png)
- Embedded in: [README](../README.md) and the [docs home](../docs/index.md)

### 02 Receiver

OTLP on HTTP `:4318` and gRPC `:4317`, guards, `record.Redact` before
insert, local SQLite, and the read-only UI.

- Source: `docs/receiver.md`; `internal/server`; `internal/store/store.go`; `internal/record/redact.go`; `internal/ui/ui.go`
- Files: [02-receiver.tldr](../docs/diagrams/02-receiver.tldr), [02-receiver.png](../docs/diagrams/02-receiver.png)
- Embedded in: [receiver.md](../docs/receiver.md)

### 03 Decision relations

Stored relations and the endpoint kinds they allow: `supersedes`,
`blocks`, `conflicts_with`, `refines`, `implements`, `validates`,
`contradicts`, and `constrains`.

- Source: `docs/outcomes.md` (Link rules); `internal/decision/decision.go` (`Rel*` constants, `checkKinds`)
- Files: [03-decision-relations.tldr](../docs/diagrams/03-decision-relations.tldr), [03-decision-relations.png](../docs/diagrams/03-decision-relations.png)
- Embedded in: [outcomes.md](../docs/outcomes.md)

### 04 Decision commands

`sdf decision` subcommands in help order, including `pre-push`, and the
hooks that run brief or check.

- Source: `internal/cli/cli.go` (`decisionCommands`); `docs/outcomes.md`; `docs/agents.md`; `skills/sdf-decisions/SKILL.md`
- Files: [04-decision-commands.tldr](../docs/diagrams/04-decision-commands.tldr), [04-decision-commands.png](../docs/diagrams/04-decision-commands.png)
- Embedded in: [outcomes.md](../docs/outcomes.md)

### 05 Decision graph

One Decisions-tab chapter: spine, left lane, right lane, roles, and
derived edges.

- Source: `docs/outcomes.md` (The decision graph); `internal/decisiongraph/decisiongraph.go`
- Files: [05-decision-graph.tldr](../docs/diagrams/05-decision-graph.tldr), [05-decision-graph.png](../docs/diagrams/05-decision-graph.png)
- Embedded in: [outcomes.md](../docs/outcomes.md)

### 06 Verify pipeline

`loadTask`, `prepareCheckout`, `checkRevision`, `checkIntegrity`,
`scanSecrets`, `prepareChecks`, `runCriterion`, then `finish`.

- Source: `docs/verify.md` (What runs, in order); `internal/verify/verify.go` (`run.steps`, `loadTask`, `ledgerPinned`, `finish`)
- Files: [06-verify-pipeline.tldr](../docs/diagrams/06-verify-pipeline.tldr), [06-verify-pipeline.png](../docs/diagrams/06-verify-pipeline.png)
- Embedded in: [verify.md](../docs/verify.md)

### 07 GitHub Action

The `sdf-verify` Action builds the verifier, prepares the runner,
checks out the pull request head, and runs `sdf verify` against the
protected base task (`--task-ref`, `--no-data-dir`). It does not open a
ledger.

- Source: `docs/action.md`; `.github/actions/sdf-verify/action.yml`
- Files: [07-github-action-verify.tldr](../docs/diagrams/07-github-action-verify.tldr), [07-github-action-verify.png](../docs/diagrams/07-github-action-verify.png)
- Embedded in: [action.md](../docs/action.md)

### 08 Ledger chain

The optional hash-chained ledger. `sdf audit verify --expect-prefix` and
`sdf verify --expect-prefix` both use `Store.VerifyPrefix`. Later appends
are allowed. A missing pinned seq is `TASK_UNTRUSTED` from `sdf verify`.
A rewritten entry or a broken chain is `TASK_HASH_MISMATCH`.

- Source: `docs/ledger.md`; `internal/ledger/ledger.go`, `pin.go`; `internal/verify/verify.go` (`ledgerPinned`); `internal/task/ledger.go`
- Files: [08-ledger-chain.tldr](../docs/diagrams/08-ledger-chain.tldr), [08-ledger-chain.png](../docs/diagrams/08-ledger-chain.png)
- Embedded in: [ledger.md](../docs/ledger.md)

### 09 Repository workflows

PR CI (including `release toolchain (go.mod)`), Main CI, Docs
(`.github/workflows/docs.yml`), Release on
`v[0-9]+.[0-9]+.[0-9]+*`, and the Monday scheduled scan.

- Source: `CONTRIBUTING.md`; `AGENTS.md`; `.github/workflows/pr.yml`; `.github/workflows/main.yml`; `.github/workflows/docs.yml`; `.github/workflows/release.yml`; `.github/workflows/schedule.yml`
- Files: [09-ci-workflows.tldr](../docs/diagrams/09-ci-workflows.tldr), [09-ci-workflows.png](../docs/diagrams/09-ci-workflows.png)
- Embedded in: [CONTRIBUTING.md](../CONTRIBUTING.md)

### 10 Git hooks

`post-commit`, `post-rewrite`, `prepare-commit-msg`, and `pre-push`
from `sdf init --git-hooks`.

- Source: `docs/receiver.md` (Git hooks, Pre-push decision check); `internal/setup/githook.go`, `githook_script.go`
- Files: [10-git-hooks.tldr](../docs/diagrams/10-git-hooks.tldr), [10-git-hooks.png](../docs/diagrams/10-git-hooks.png)
- Embedded in: [receiver.md](../docs/receiver.md)

### 11 Task declare

`sdf task declare` writes a canonical `sdf.task/v1` hash to
`.sdf/tasks`, the data dir, and an optional ledger. `sdf verify` reads
the task from a protected `--task-ref`.

- Source: `docs/tasks.md`; `internal/task/declare.go`, `jcs.go`; `internal/cli/task.go`
- Files: [11-task-declare.tldr](../docs/diagrams/11-task-declare.tldr), [11-task-declare.png](../docs/diagrams/11-task-declare.png)
- Embedded in: [tasks.md](../docs/tasks.md)

### 12 Claude Code spans

The default beta span tree: `claude_code.interaction` with
`llm_request` and `tool` children. Hook is not in this tree.

- Source: `docs/agents.md` (Claude Code); the default keep-list in `docs/summary.md`
- Files: [12-claude-code-spans.excalidraw](../docs/diagrams/12-claude-code-spans.excalidraw), [12-claude-code-spans.png](../docs/diagrams/12-claude-code-spans.png) (Excalidraw prototype; `.tldr` kept for comparison until removed)
- Embedded in: [agents.md](../docs/agents.md)

### 13 Grok spans

Grok Build internal spans that `sdf summary` keeps by default.

- Source: `docs/agents.md` (Grok Build); `docs/summary.md`; `internal/summary`
- Files: [13-grok-spans.tldr](../docs/diagrams/13-grok-spans.tldr), [13-grok-spans.png](../docs/diagrams/13-grok-spans.png)
- Embedded in: [agents.md](../docs/agents.md)

### 14 Qwen spans

`qwen-code.tool` has `blocked_on_user` and `execution` children.
`subagent` and `hook` are span types whose parent is not specified, so
they are drawn as siblings.

- Source: `docs/agents.md` (Qwen Code)
- Files: [14-qwen-spans.tldr](../docs/diagrams/14-qwen-spans.tldr), [14-qwen-spans.png](../docs/diagrams/14-qwen-spans.png)
- Embedded in: [agents.md](../docs/agents.md)

### 15 Summary and cost

`sdf summary` reads the local store, derives duration and tokens by
agent-specific precedence, prices them from the OpenRouter catalog, and
can attach GitHub outcomes, merged session cost, and a local budget.

- Source: `docs/summary.md`; `docs/outcomes.md` (`--github`, `--budget`); `internal/summary/summary.go`; `internal/pricing/price.go`
- Files: [15-summary-cost.tldr](../docs/diagrams/15-summary-cost.tldr), [15-summary-cost.png](../docs/diagrams/15-summary-cost.png)
- Embedded in: [summary.md](../docs/summary.md)

### 16 Session outcomes

How a session is linked to a commit, a pull request, a decision, and
merged session cost.

- Source: `docs/outcomes.md` (Linking a session to a commit); git hook events
- Files: [16-session-outcomes.tldr](../docs/diagrams/16-session-outcomes.tldr), [16-session-outcomes.png](../docs/diagrams/16-session-outcomes.png)
- Embedded in: [outcomes.md](../docs/outcomes.md)

## Notes

- **Qwen Code parentage (diagram 14).** `docs/agents.md` states that
  `qwen-code.tool` has `blocked_on_user` and `execution` children.
  `qwen-code.subagent` and `qwen-code.hook` are listed as span types, but
  the docs do not say they are children of `qwen-code.interaction`. They
  are drawn as siblings, with that caveat on the diagram.
- Every drawing is inlined on the page that describes that flow.
  Diagram 04 is on [outcomes.md](../docs/outcomes.md) and diagram 10 is
  on [receiver.md](../docs/receiver.md).

Topics covered only in prose, and not given a separate drawing, include
`sdf check`, security file modes, known gaps, the verify and Action
threat models, full per-agent token-precedence lists, and span catalogs
for Codex and Pi. Only Claude, Grok, and
Qwen had a clear tree in the docs.
