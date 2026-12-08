---
name: github
description: Read and operate GitHub repositories, pull requests, issues, review comments, checks, Actions runs, and releases with the gh CLI. Use for GitHub URLs or repository operations; prefer gh/API to browser navigation. For authoring CI workflow files, use the relevant CI skill.
---

# GitHub

Use `gh` for GitHub data and operations, and `git` for local repository history. Treat a GitHub URL as an object identifier. Use BrowserOS only for an explicit browser request, UI/visual verification, or a specific requirement CLI/API cannot satisfy. A CLI failure alone is not a reason to switch tools.

## Resolve the target

- Use the user-specified repository, object number, and hostname. Otherwise inspect `git remote -v`; do not guess from the directory name or substitute a similarly named repo.
- Outside a clone, pass `--repo OWNER/REPO` or the full PR/issue URL. For GitHub Enterprise, preserve the hostname and use the matching `gh api --hostname HOST` endpoint.
- Check `command -v gh` when availability is unclear. Check `gh auth status` when diagnosing authentication; redact credentials from output. Do not install CLI tools, change accounts, or start a login flow unless authorized for that action.

## Read the evidence the task needs

Examples below use `REPO=OWNER/REPO`, `PR`/`ISSUE` as the requested number, and `RUN` as the workflow run ID. Request only useful JSON fields to keep output bounded.

```sh
gh pr view "$PR" --repo "$REPO" --json number,title,body,state,url,baseRefName,headRefName,headRefOid
gh pr diff "$PR" --repo "$REPO"
gh pr view "$PR" --repo "$REPO" --comments
gh pr checks "$PR" --repo "$REPO"
gh issue view "$ISSUE" --repo "$REPO" --comments
gh run view "$RUN" --repo "$REPO" --json status,conclusion,jobs,url
gh run view "$RUN" --repo "$REPO" --log-failed
```

PR conversation comments, submitted reviews, and inline review comments are distinct collections. For a review or comment investigation, fetch the relevant collections; `gh pr view --comments` alone does not establish that all inline comments were read:

```sh
gh api --paginate "repos/$REPO/issues/$PR/comments"
gh api --paginate "repos/$REPO/pulls/$PR/reviews"
gh api --paginate "repos/$REPO/pulls/$PR/comments"
```

Use pagination for collections and filter the response to the needed fields. `gh api` defaults to GET without fields; adding `-f`/`-F` can select POST, so specify `--method GET` when passing fields to a read request. Inspect `gh SUBCOMMAND --help` for available JSON fields and flags rather than guessing.

For a code review, read the actual diff and relevant source at the PR revision. Recheck `headRefOid` before a conclusion or action if the PR could have changed during the task. A failing `gh pr checks` exit code may describe failed/pending checks rather than a transport/authentication failure; inspect its output. For CI diagnosis, inspect the specific job logs before assigning a cause.

## Diagnose failures

- **Missing executable:** report the missing tool or use an already authorized alternative. Do not silently install it.
- **Network/sandbox:** compare the error with the execution environment. Retry through the normal approval mechanism when permitted. If no approved retry is available, report the blocker; do not bypass it with a browser or another transport.
- **Authentication:** distinguish an API authentication rejection from failure to contact the API or read the keyring. A sandbox-only `gh auth status` failure is insufficient evidence that the stored token is invalid.
- **Repository permissions:** verify the exact account, hostname, and repository. A 404 for a private resource may indicate missing access. Do not change identity or switch to browser credentials to evade a denial.

## Mutations

Perform only writes authorized by the user's task; reuse authorization already provided. Reading/reviewing a PR does not authorize publishing a review, comment, merge, or close. Do not treat a skill invocation as blanket authorization for GitHub writes.

For authorized writes, use the relevant `gh` command or explicit API method, use `--body-file` for multiline bodies, and read back the resulting state before reporting success. If a write fails ambiguously, check whether it already succeeded before retrying. Do not automatically merge, push, delete, or change credentials while completing a different operation.
