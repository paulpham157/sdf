---
name: debugging
description: Systematic debugging discipline — root-cause first, no fixes without investigation. Use when the user says "diagnose"/"debug this", or reports anything broken/throwing/failing/slow, test failures, performance regressions, or unexpected behavior. For hard bugs, build a tight red-capable feedback loop first; for any bug, complete root-cause investigation before proposing fixes.
---

# Debugging

**Core principle:** ALWAYS find root cause before attempting fixes. Symptom fixes are failure.

```
NO FIXES WITHOUT ROOT CAUSE INVESTIGATION FIRST
```

## Redact secrets first

This skill has you show commands, outputs and captured artifacts. **Redact every secret first**: write `<REDACTED>` in its place. Build loops against env vars, so the credential stays in the environment rather than in what you show. Captured artifacts carry auth headers: quote only the lines that carry the signal. If the redacted output is not enough to diagnose, say so and ask the user.

## When to use which path

- **Hard bugs / perf regressions** (flaky, timing-dependent, cross-component, "sometimes wrong"): follow the **Feedback-loop path** (Phase A). A tight loop is the skill — everything else is mechanical.
- **Ordinary bugs** (test failure, stack trace, build break, clear repro): follow the **Direct path** (Phase B). Lighter weight, same no-guess discipline.
- **Under pressure** ("just one quick fix", emergency, 2+ fixes already failed): re-read the **Red flags** section before touching code. Systematic is faster than thrashing.

---

## Phase A: Build a feedback loop (hard bugs)

Spend disproportionate effort here. **Be aggressive. Be creative. Refuse to give up.**

### Ways to construct one, in roughly this order

1. **Failing test** at whatever seam reaches the bug: unit, integration, e2e.
2. **Curl / HTTP script** against a running dev server.
3. **CLI invocation** with a fixture input, diffing stdout against a known-good snapshot.
4. **Browser-driven repro** via the `browseros-neo` skill to drive the UI and assert on DOM/console/network.
5. **Replay a captured trace.** Save a real network request / payload / event log to disk; replay it through the code path in isolation.
6. **Throwaway harness.** Spin up a minimal subset of the system (one service, mocked deps) that exercises the bug code path with a single function call.
7. **Property / fuzz loop.** If the bug is "sometimes wrong output", run 1000 random inputs and look for the failure mode.
8. **Bisection harness.** If the bug appeared between two known states (commit, dataset, version), automate "boot at state X, check, repeat" so you can `git bisect run` it.
9. **Differential loop.** Run the same input through old-version vs new-version (or two configs) and diff outputs.
10. **HITL bash script.** Last resort. If a human must click, drive _them_ with `scripts/hitl-loop.template.sh` so the loop is still structured.

### Tighten the loop

- Faster? (Cache setup, skip unrelated init, narrow test scope.)
- Sharper signal? (Assert the specific symptom, not "didn't crash".)
- More deterministic? (Pin time, seed RNG, isolate filesystem, freeze network.)

For non-deterministic bugs the goal is a **higher reproduction rate**: loop 100x, parallelise, add stress, narrow timing windows. A 50%-flake bug is debuggable; 1% is not.

### Completion criterion: a tight loop that goes red

Phase A is done when you can name **one command** (script path, test invocation, curl) that you have **already run at least once** (show invocation + output, redacted), and that is:

- [ ] **Red-capable**: drives the actual bug code path and asserts the **user's exact symptom**.
- [ ] **Deterministic**: same verdict every run (flaky bugs: pinned high reproduction rate).
- [ ] **Fast**: seconds, not minutes.
- [ ] **Agent-runnable**: unattended; human in the loop only via `scripts/hitl-loop.template.sh`.

If you catch yourself reading code to build a theory before this command exists, **stop: jumping straight to a hypothesis is the exact failure this skill prevents.** When you genuinely cannot build a loop, stop and say so: list what you tried and ask the user for access, a redacted artifact (HAR, log dump, core dump, screen recording), or use `scripts/hitl-loop.template.sh` when a human must click, or permission to add temporary instrumentation. Do **not** hypothesise without a loop.

---

## Phase B: Root-cause investigation (ordinary bugs)

1. **Read error messages carefully.** Don't skip errors or warnings; read stack traces completely; note line numbers, file paths, error codes.
2. **Reproduce consistently.** Exact steps? Every time? If not reproducible → gather more data, don't guess.
3. **Check recent changes.** Git diff, recent commits, new dependencies, config changes, environmental differences.
4. **Multi-component systems:** before proposing fixes, add diagnostic instrumentation at EACH component boundary (log what enters/exits, verify env/config propagation, check state at each layer). Run once to gather evidence showing WHERE it breaks, THEN investigate that component.
5. **Trace data flow backward.** Where does the bad value originate? What called this with the bad value? Keep tracing up until the source. Fix at source, not at symptom. See `root-cause-tracing.md` for the full technique.

---

## Phase C: Reproduce + minimise

Run the loop. Watch it go red as the bug appears. Confirm the loop produces the failure the **user** described, not a nearby different failure.

Then shrink the repro to the **smallest scenario that still goes red**: cut inputs, callers, config, data, steps **one at a time**, re-running after each cut. Done when **every remaining element is load-bearing** (removing any one makes it go green). The minimal repro becomes the regression test later.

---

## Phase D: Pattern analysis

1. **Find working examples** — similar working code in the same codebase.
2. **Compare against references** — if implementing a pattern, read the reference COMPLETELY, every line.
3. **Identify differences** — list every difference, however small.
4. **Understand dependencies** — settings, config, environment, assumptions.

---

## Phase E: Hypothesise (3–5 ranked, falsifiable)

Single-hypothesis generation anchors on the first plausible idea. Generate **3–5 ranked hypotheses** before testing any. Each must state its prediction:

> "If <X> is the cause, then <changing Y> will make the bug disappear / <changing Z> will make it worse."

If you cannot state the prediction, discard or sharpen it. **Show the ranked list to the user before testing** — they often re-rank instantly from domain knowledge. Don't block on it; proceed if AFK.

Test minimally: SMALLEST change per hypothesis, one variable at a time. Didn't work? Form a NEW hypothesis — don't stack fixes.

---

## Phase F: Instrument

Each probe maps to a specific prediction from Phase E. **Change one variable at a time.**

1. **Debugger / REPL** if available — one breakpoint beats ten logs.
2. **Targeted logs** at boundaries that distinguish hypotheses. Never "log everything and grep".
3. **Perf regressions:** logs are usually wrong. Establish a baseline (timing harness, profiler, query plan), then bisect. Measure first, fix second.

**Tag every debug log** with a unique prefix, e.g. `[DEBUG-a4f2]` — cleanup becomes a single grep.

---

## Phase G: Fix + regression test

Write the regression test **before the fix**, but only if there is a **correct seam** — one where the test exercises the **real bug pattern** as it occurs at the call site. If the only seam is too shallow, the test gives false confidence: **note the missing seam as the finding** (the architecture is preventing lockdown) and flag it.

The test and the fix come from different agents. A `test-writer` agent (`.grok/agents/test-writer.md`) gets the minimised repro and the behavior that is right, and commits the failing test. This session writes the fix and leaves that test as committed. When `orca-e2b-grok/docs/phase-sessions.md` is on disk, seal and check that commit as its One session section says.

1. The `test-writer` agent turns the minimised repro into a failing test at that seam.
2. Watch it fail. 3. Apply the fix. 4. Watch it pass.
5. Re-run the Phase A/B loop against the original (un-minimised) scenario.

Implement a SINGLE fix: address the root cause, no "while I'm here" improvements, no bundled refactoring.

**If 3+ fixes failed: STOP and question the architecture.** Pattern: each fix reveals new coupling elsewhere, fixes need "massive refactoring", each fix creates new symptoms. Discuss with your human partner before attempting more — this is a wrong architecture, not a failed hypothesis.

Use test-driven-development discipline for writing the failing test, and verify-before-completion before claiming success.

---

## Phase H: Cleanup (required before done)

- [ ] Original repro no longer reproduces (re-run the Phase A loop)
- [ ] Regression test passes (or missing seam documented)
- [ ] All `[DEBUG-...]` instrumentation removed (`grep` the prefix)
- [ ] Throwaway prototypes deleted (or moved to a marked debug location)
- [ ] Correct hypothesis stated in the commit / PR message

---

## Red flags — STOP and return to Phase B

- "Quick fix for now, investigate later" / "Just try changing X and see"
- "Add multiple changes, run tests" / "Skip the test, I'll manually verify"
- "It's probably X, let me fix that" / "I don't fully understand but this might work"
- Proposing solutions before tracing data flow / "One more fix attempt" (after 2+ failures)
- "Issue is simple, don't need process" / "Emergency, no time for process"
- "I'll write the test after confirming the fix" / "Multiple fixes at once saves time"

**Partner signals you're guessing:** "Is that not happening?" (you assumed), "Stop guessing" (no understanding), "We're stuck?" (approach isn't working). When you see these: STOP, return to Phase B.

## When investigation reveals "no root cause"

If systematic work shows the issue is truly environmental, timing-dependent, or external: document what you investigated, implement appropriate handling (retry, timeout, error message), add monitoring/logging. **But:** 95% of "no root cause" cases are incomplete investigation.

## Supporting techniques (in this directory)

- **`root-cause-tracing.md`** — backward tracing through call stacks
- **`defense-in-depth.md`** — validation at multiple layers after the fix
- **`condition-based-waiting.md`** — replace arbitrary timeouts with condition polling
