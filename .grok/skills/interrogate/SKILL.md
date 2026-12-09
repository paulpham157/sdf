---
name: interrogate
description: "Use for \"interrogate\", \"adversarial review\", \"multi-model review\", \"challenge this\", \"stress test this code\", \"find blind spots\", or \"tear this apart\". Adversaries try to break a change or design, and only findings proven by a run survive."
disable-model-invocation: true
---

# Interrogate

Adversaries try to break a change or a design. A finding survives only when a run proves it. Report the findings. Do not apply fixes.

## Frame

The scope is what the user names. Otherwise it is the branch diff from its merge base with the base branch, through the working tree. State the intent with the **in-your-own-words** skill, from the user's message, the commits, and the PR description. Ask the user when the intent is unclear.

## Fan out

1. Pick the adversaries from the `interrogate reviewers` line in `~/.cursor/rules/pstack-models.mdc` (or the Grok always-applied rule `~/.grok/rules/pstack-models.md`), by default `claude-fable-5-2-high`, `claude-opus-5-5-high-fast`, and `gemini-4-neon-xhigh`. An `auto` or `inherit-parent` entry is the parent model, so omit `model`. If the Task tool rejects a slug, use the nearest valid slug of the same family or drop the seat, keep at least two adversaries, and say so. Families go by prefix, longest match first: `claude-fable-*`, `claude-*`, `gemini-*`, after dropping a leading `cursor-`. Any other slug's family is its text before the first hyphen. Pick each reasoning level per the Subagents section of the **poteto-mode** skill.
2. Give each adversary its own worktree, per the **principle-separate-before-serializing-shared-state** skill: `git worktree add --detach /tmp/interrogate-<slug>/adversary-<n> HEAD`, then carry the scope's uncommitted changes in with `git diff HEAD --binary | git -C <worktree> apply`. Copy untracked files in the scope too. Remove the worktrees after the Verify step.
3. Spawn all adversaries in one message as `generalPurpose` with `run_in_background: true`. If one returns nothing, continue with the rest and note the dropout.

Give each adversary its worktree path, the scope, the intent, and this brief:

> Break this change. Prove each finding with a run against the real code, such as a failing test, a repro script, or command output that shows the wrong behavior. For a design or plan, run a prototype or probe the current tree. Keep repros in your own worktree. Report each finding with a title, the exact command, the output it printed, and the output the intent requires. Leave out anything you did not run. That covers style, naming, structure, and risks that need a future change to matter. No findings is a valid result.

## Verify

Verify each finding yourself by rerunning its command against the real code, per the **principle-prove-it-works** skill. Keep a finding when the output shows the failure and the failure breaks the intent. Drop the rest. Merge findings that share a root cause.

Do not judge, rank, or merge the adversaries into one answer. They find different failures, so the verdict keeps every verified finding, not one adversary's list.

## Output

- **Intent**: the restatement.
- **Findings**: for each verified finding, the command, its output, how it breaks the intent, and the adversaries that found it. Say "no verified findings" when none survive.
- **Dropped**: for each adversary, the count of dropped findings and why.
