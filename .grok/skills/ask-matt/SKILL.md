---
name: ask-matt
description: Ask which Matt/pstack skill or flow fits. Prefer /ship for feature E2E; grill→SPEC→poteto→pr. Use when the user is unsure which slash to run.
disable-model-invocation: true
---

# Ask Matt

You don't remember every skill, so ask. Before recommending a skill, read that skill's `SKILL.md`. Summaries here are orientation only.

For a **new feature or large refactor**, prefer **`/ship`** (Matt lock-in → pstack execute). That is the default E2E path in `AGENTS.md`.

## Main flow: idea → ship

1. **Sharpen:** `/grill-with-docs` in a repo (keeps `GLOSSARY.md` / ADRs). No working directory → `/grill-me`. Both use `/grilling`.
2. **Prototype detour (optional):** if a question needs a runnable answer, `/handoff` → `/prototype` → `/handoff` back.
3. **Lock:** `/to-spec` → one `SPEC.md` (or a short plan in-chat for tiny work). Optional module options: `/codebase-design`. One SPEC — no ticket chopping.
4. **Build:** fresh chat → `/poteto-mode` on that SPEC (runtime verify until done). Shortcut: `/implement-spec ticket 123` or `/implement-spec <path>`. A pull request is `PR#123`. An issue is `ticket 123`.
5. **Clean:** `/blast-radius`, `/no-comments`, `/unslop`. Contested → `/interrogate`.
6. **Hand off:** `/pr`. Afterward → `/retro` when the environment should learn.

Keep grill → SPEC in one context window. Hand the SPEC to poteto in a fresh session when the window is large.

## On-ramps

- **Incoming ideas / requests:** `/grill-with-docs` (or short SPEC) → `/poteto-mode`.
- **Something's broken:** `/debugging`. Cheap failing behaviour → `/pstack-tdd` or poteto **bug-fix** + `/pstack-tdd`. Missing seam → `/improve-codebase-architecture`. Multi-angle review → `/interrogate`.
- **Foggy greenfield / huge effort:** `/wayfinder` until decisions clear, then `/to-spec` → `/poteto-mode`.

## Codebase health

- `/improve-codebase-architecture` finds deepening opportunities → take one into `/grill-with-docs`.
- `/codebase-design` is the deep-module vocabulary for shaping a module.

## Vocabulary

- `/domain-modeling` — glossary / ADR language.
- `/codebase-design` — module, interface, depth, seam.

## Phase boundaries

At a phase edge: continue, `/clear`, `/handoff`, subagent, or `/compact` (default when you must shrink). Details: [PHASE-BOUNDARIES.md](PHASE-BOUNDARIES.md).

## Standalone

- `/grill-me`, `/grilling`, `/prototype`, `/research`, `/to-questionnaire`, `/wizard`, `/wait-what`
- `/teach` — Matt multi-session learning workspace
- `/pstack-teach` — one-shot how+why explanation of a change/subsystem
- `/writing-for-agents` — skills / AGENTS.md craft

## Setup

`/setup-matt-pocock-skills` once per repo: issue tracker + domain-doc layout for `/wayfinder`, `/to-spec`, grilling.
