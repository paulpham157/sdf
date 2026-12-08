### Opening a PR

Invoked at the end of every other playbook.

Work from a git worktree off trunk, and keep unrelated work out of it. Rebase into small, landable commits. Run `/deslop` from `cursor-team-kit` over the diff before commit when that skill is available.

Title: `type(scope): subject`, naming a real symbol when one carries the change. Body: follow Matt Pocock **`/pr`** (Summary visual, Evidence before/after, Merge Danger door + Blast Radius). Prefer that over any retired pstack PR helper.

Stack follow-ups by base branch. Open PRs ready, through the run's PR tool with `draft: false`. Without one, use `gh pr create` without `--draft`, or `origin pr create --status open` when Origin's CLI resolves the repository. Opening a PR does not start a babysit.
