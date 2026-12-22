---
name: ship
description: "Matt→pstack end-to-end feature pipeline. Use for /ship, /ship ticket 123, new feature, big refactor, 'grill then build', or when a SPEC (ticket 123 or SPEC.md) should be implemented with /poteto-mode. A pull request is PR#123; an issue is ticket 123. Routes grill/to-spec (Matt) → SPEC ticket/file + handoff → a local phase sequencer (test session, implement session, prove session that fills the evidence folder, PR with that evidence, review session, one fix session when the review asks, catch-up video) when orca-e2b-grok/docs/phase-sessions.md is on disk; otherwise one poteto session. Then blast-radius/clean → /pr+/retro."
---

# Ship (Matt input/output + pstack execute)

**Goal:** turn a fuzzy idea into a verified change and a PR, using Matt for lock-in and pstack for build/prove.

Read each named skill's `SKILL.md` before acting on that step. Do not improvise a parallel process.

## How to name the work

A pull request is `PR#123`. An issue is `ticket 123`.

- `/ship` starts from a fuzzy idea.
- `/ship ticket 123` is the SPEC already stored as that GitHub issue. Read it with `gh issue view 123 --json title,body,comments`, then follow Auto `/poteto-mode`.
- `/ship <path>` is a SPEC file.
- `/implement-spec ticket 123` is the same build without the grill.

The PR body still contains `Closes #<n>` so GitHub links the ticket. Speak the result as `PR#<n>` and the source as `ticket <n>`.

## Auto `/poteto-mode`

When the user asks to **build / implement / ship / execute** an existing SPEC (`ticket <n>`, `SPEC.md`, or named path), **this turn** read and follow `~/.grok/skills/poteto-mode/SKILL.md` (or the same skill under the active skills root). Do not use Matt `/implement`, ticket chopping, or ad-hoc coding loops.

The build runs in a fresh session that step 2 launches, so grill/spec context does not crowd the execute window. A kickoff that names `phase-sessions.md` is the local sequencer: follow that file, and do not write the tests or the production code yourself. A kickoff that names `/poteto-mode` and a ship handoff, with no phase file, is the single poteto session: start at step 3.

## Five steps

### 1. Lock the idea (Matt)

1. Run **`/grill-me`** (no repo) or **`/grill-with-docs`** (in a repo) until edge cases and vocabulary are settled. When the ask is one shallow line, run **`/sharpen`** on it first and grill the sharpened prompt.
2. Run **`/to-spec`** with these overrides, which win over its own text:
   - **Where the SPEC goes.** Every SPEC gets its own home; an existing one is never rewritten unless it is the same feature. Read `gh repo view --json visibility,nameWithOwner`:
     - Private → a new GitHub issue labelled `ready-for-agent` (per `docs/agents/issue-tracker.md` when present). Create the label with `gh label create ready-for-agent` when the repo lacks it. Report the SPEC as `ticket <n>`. The handoff stores the issue URL.
     - Public → ask the user whether to publish publicly. Yes → issue as above. No → file `specs/<slug>/SPEC.md` under the repo root, with `specs/` added to `.git/info/exclude`; when that path already holds a different feature, pick a new slug. The SPEC ref is the absolute path.
     - No GitHub remote → the file option.
   - Use to-spec's template, then append these sections after `## Out of Scope`:
     - `## Done Criteria`: checkable runtime checks (commands, tests, observable behaviour) that prove the SPEC is met. poteto verifies against these. Run each command once before publishing: it must execute and go red for the missing feature, not error on its own syntax.
     - `## Rejected Alternatives`: every option raised and dropped during the grill, each with its reason.
     - `## What Was Tried`: prototypes, spikes and dead ends with their outcome, or `None.`
     - `## Context Pointers`: repo paths, ADRs, glossary, issues and URLs to read first. File paths belong here.
   - Done when every section is filled with no `TBD`. A gap that needs the user's answer gets asked now; the poteto session will not re-grill.
3. Optional module-shape fork: use **`/codebase-design`** (stand-in for missing `/design-an-interface`) before core modules. Present options; let the user pick.

### 2. Hand off to a fresh session

Run this right after the SPEC is written. When the user says to continue in this chat, skip it and follow `/poteto-mode` here.

1. **Handoff file.** Read `/handoff` and write `${TMPDIR:-/tmp}/ship-handoff-<repo>-<slug>.md` by its rules. It carries what the SPEC lacks: the SPEC ref, repo root, branch, `git status --short`, live state (dev servers, sandboxes, env var names), preferences the user voiced this session, and suggested skills (`/poteto-mode`, `/blast-radius`, `/no-comments`, `/unslop`, `/pr`). Point at the SPEC rather than copying it.
2. **Phase file.** Use the first path that exists: `<repo>/../orca-e2b-grok/docs/phase-sessions.md`, then `/Users/paulpham157/Downloads/softwaredecisionfabric/orca-e2b-grok/docs/phase-sessions.md`. When one exists, this ship runs the local phases in that file. When neither exists, use the single poteto kickoff below.
3. **Kickoff.** One line, absolute paths. With a phase file:
   `You are the local phase sequencer. Read <phase file> and run it with runtime local. The SPEC is <SPEC ref> (ticket <n>: read it with gh issue view <n> --json title,body,comments). Call it ticket <n>. Read the handoff at <HANDOFF> first. Start each phase with orca orchestration worker-start --worktree current and no --on. Start the next phase only after worker_done. Test, implement, prove, review, and the optional fix share this checkout. Keep the evidence folder that file names, put it on the PR, and end with its Hand back section. Do not write product code or tests yourself. Talk to the user in Vietnamese.`
   With no phase file:
   `/poteto-mode Implement the locked SPEC at <SPEC ref> (ticket <n>: read it with gh issue view <n> --json title,body,comments). Call it ticket <n>. Read the handoff at <HANDOFF> first. If poteto-mode did not load, read <skills root>/poteto-mode/SKILL.md before anything else. Note blockers instead of re-grilling. Follow steps 3-5 of <skills root>/ship/SKILL.md from the start: set up its proof harness before you verify.`
4. **Pick the checkout.** The current checkout is *free* when `git status --short` is empty and `orca agent list --json` lists no agent other than this session (its `paneKey` equals `$ORCA_AGENT_PANE`) in it with `state` other than `done`. Free → launch here. Busy → launch in a new Orca worktree, so each SPEC gets its own branch and diffs never mix. A repo with no commit yet (`git rev-parse HEAD` fails) cannot seed a worktree: launch here unless another agent is working in it, in which case report that and stop. The SPEC stays uncommitted; its absolute path or issue URL reaches either checkout.
5. **Launch.** Use `--agent grok`, or the current harness's id from `orca agent installed --json`. First match wins:
   - Orca running (`orca status --json` shows `app.running`):
     - Free: `orca agent launch --agent grok --worktree path:<repo root> --prompt "<kickoff>" --json`.
     - Busy: `orca worktree create --repo path:<repo root> --name ship-<slug> [--issue <n>] --agent grok --prompt "<kickoff>" --json`.
     - On `selector_not_found`, run `orca repo add --path <repo root> --kind git --json` once and retry.
   - Claude Code without Orca: `claude --bg --name "poteto: <slug>" -- "<kickoff>"`.
   - Otherwise: give the user the kickoff to paste into a new chat.
6. **Confirm.** Launch is done when the receipt has `ok: true` and its prompt outcome (`result.prompt.outcome`, or `result.launch.prompt.outcome` from `worktree create`) is `handed-to-terminal` or `journaled`. Report the SPEC ref, handoff path, checkout, and the agent handle from the receipt, then end the turn. When a phase file was used, the new session owns those phases. Otherwise it owns steps 3-5.

### 3. Execute and prove (pstack)

The implement session follows this step for production code. The test session has already committed the tests. The sequencer does not follow this step.

1. Follow **`/poteto-mode`** on the SPEC: implement, and verify against its `## Done Criteria` with real runtime checks until they hold. Leave sealed test paths unchanged.
2. Proof harness. With a phase file, the prove session owns the `verify-*` skill and the evidence folder, and this session proves with the sealed tests and the repo's checks. With no phase file, when a Done Criterion is UI, CLI, or service behavior and `.grok/skills/` has no `verify-*` skill, run **`/create-verification-skill`** first and prove through it. When the SPEC touches a race, retry, state machine, parser, or invariant, run **`/create-formal-verification-skill`** (or **`/maintain-formal-verification-skill`** if one exists and its covered code changed). Fix a drifted feature map with **`/maintain-verification-skill`**.
3. Parallel checks (one worker per feature-map entry, package, or race arm) → **`/swarm`**. Build the change itself with one poteto session, not a fan-out.
4. Inline alternative to a session: the workflow **`/implement-spec`** (`~/.grok/workflows/implement-spec.js`) with the SPEC ref (path, `ticket <n>`, or issue URL) runs a `test-writer` agent, seals its commit, then runs poteto on production code as a second agent.
5. Bugs → **`/debugging`** (root-cause first), or poteto **bug-fix** playbook + **`/pstack-tdd`** when the regression test path is cheap. The regression test comes from a `test-writer` agent, and the fix from a different one. Hard history/flow questions → **`/pstack-teach`**.

### 4. Clean and stress (pstack)

1. **`/blast-radius`** on the change surface.
2. Clean AI slop: **`/no-comments`**, **`/unslop`**. If `/deslop` from `cursor-team-kit` is available, run it; otherwise skip without inventing a substitute skill.
3. Contested or high-risk diffs → **`/interrogate`**.

### 5. Hand off (Matt)

1. **`/pr`** for the PR body (visual summary, evidence, merge danger / blast radius). With a phase file, its Evidence section is built from the evidence folder as that file's Publish section says. A ticket SPEC gets `Closes #<n>` in the PR body. Tell the user `ticket <n>` and `PR#<n>`.
2. Optional **`/retro`** to tighten project rules / `AGENTS.md` for next time.
3. With a phase file, the sequencer ends with that file's Hand back section: a **`/ketchup-video`** built from the evidence folder. Otherwise, when the user comes back to a long or unattended run, answer with **`/ketchup`** (or **`/ketchup-video`**): what changed since their last message and every call waiting on them.

## Routing cheatsheet

| Need | Skill |
|------|--------|
| Sharpen idea | `/grill-me` or `/grill-with-docs` |
| Deepen a one-line prompt | `/sharpen` |
| One SPEC (ticket or file) | `/to-spec` + step 1 overrides |
| Fresh build session | step 2. With `phase-sessions.md` on disk, the launched session runs test, then implement, then prove, then review, then one fix, in that one checkout. Otherwise it is one poteto session. |
| Module options | `/codebase-design` |
| Build + verify | `/poteto-mode` (auto on SPEC implement) |
| Drive the real app for proof | `/create-verification-skill`, then `/maintain-verification-skill` |
| Prove a race / invariant | `/create-formal-verification-skill`, then `/maintain-formal-verification-skill` |
| Parallel checks or races | `/swarm` |
| Bug / diagnose | `/debugging` |
| Cheap regression bug | poteto bug-fix + `/pstack-tdd` |
| Explain system | `/pstack-teach` |
| Cross review | `/interrogate` |
| Impact | `/blast-radius` |
| PR body | `/pr` |
| Harness tune | `/retro` |
| Catch up after a long run | `/ketchup` or `/ketchup-video` |
| Restate in plain words | `/bro` |

## Reply shape

State which step you are on, which skill you are loading, and the SPEC ref. After step 2, report the SPEC ref, handoff path, checkout and launched session handle.
