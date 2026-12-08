---
name: ship
description: "Matt→pstack end-to-end feature pipeline. Use for /ship, new feature, big refactor, 'grill then build', or when a SPEC.md should be implemented with /poteto-mode. Routes grill/to-spec (Matt) → poteto-mode (pstack) → blast-radius/clean → /pr+/retro."
---

# Ship (Matt input/output + pstack execute)

**Goal:** turn a fuzzy idea into a verified change and a PR, using Matt for lock-in and pstack for build/prove.

Read each named skill's `SKILL.md` before acting on that step. Do not improvise a parallel process.

## Auto `/poteto-mode`

When the user asks to **build / implement / ship / execute** an existing `SPEC.md` (or named spec path), **this turn** read and follow `~/.grok/skills/poteto-mode/SKILL.md` (or the same skill under the active skills root). Do not use Matt `/implement`, tickets, or ad-hoc coding loops.

Prefer a **fresh chat** for the poteto step so grill/spec context does not crowd the execute window. If already in a clean execute session, proceed here.

## Four steps

### 1. Lock the idea (Matt)

1. Run **`/grill-me`** (no repo) or **`/grill-with-docs`** (in a repo) until edge cases and vocabulary are settled.
2. Run **`/to-spec`** and write one file, default **`SPEC.md`** at the work root (or the path the user named). One SPEC. No ticket-chopping.
3. Optional module-shape fork: use **`/codebase-design`** (stand-in for missing `/design-an-interface`) before core modules. Present options; let the user pick.

Stop after SPEC is written unless the user says continue in this same chat.

### 2. Execute and prove (pstack)

1. Open poteto on the SPEC: follow **`/poteto-mode`** with the explicit brief to read `SPEC.md` (or the given path), implement, and verify against real runtime checks until done criteria hold.
2. Or start the user workflow **`/implement-spec`** / `~/.grok/workflows/implement-spec.js` with the SPEC path.
3. Bugs → **`/debugging`** (root-cause first), or poteto **bug-fix** playbook + **`/pstack-tdd`** when the regression test path is cheap. Hard history/flow questions → **`/pstack-teach`**.

### 3. Clean and stress (pstack)

1. **`/blast-radius`** on the change surface.
2. Clean AI slop: **`/no-comments`**, **`/unslop`**. If `/deslop` from `cursor-team-kit` is available, run it; otherwise skip without inventing a substitute skill.
3. Contested or high-risk diffs → **`/interrogate`**.

### 4. Hand off (Matt)

1. **`/pr`** for the PR body (visual summary, evidence, merge danger / blast radius).
2. Optional **`/retro`** to tighten project rules / `AGENTS.md` for next time.

## Routing cheatsheet

| Need | Skill |
|------|--------|
| Sharpen idea | `/grill-me` or `/grill-with-docs` |
| One SPEC | `/to-spec` |
| Module options | `/codebase-design` |
| Build + verify | `/poteto-mode` (auto on SPEC implement) |
| Bug / diagnose | `/debugging` |
| Cheap regression bug | poteto bug-fix + `/pstack-tdd` |
| Explain system | `/pstack-teach` |
| Cross review | `/interrogate` |
| Impact | `/blast-radius` |
| PR body | `/pr` |
| Harness tune | `/retro` |

## Reply shape

State which step you are on, which skill you are loading, and the SPEC path. After step 1, give the exact next command for a fresh poteto session.
