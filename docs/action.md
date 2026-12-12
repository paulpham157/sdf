# The sdf verify GitHub Action

[![The sdf-verify GitHub Action is deprecated. A job that runs it ends ERROR before checkout. It does not call sdf verify and it does not run runner-setup.sh.](diagrams/07-github-action-verify.png)](diagrams/07-github-action-verify.png)

Source: [07-github-action-verify.excalidraw](diagrams/07-github-action-verify.excalidraw) (open in [Excalidraw](https://excalidraw.com); PNG from `npm run render` under `docs/diagrams`).

## Deprecated

`.github/actions/sdf-verify` is deprecated when `ledger` is omitted or `false`. A job that runs it that way ends ERROR. Its first step writes this sentence to the job summary and exits 3. It does not check out a repository, build `sdf`, or run `runner-setup.sh`, so it does not stop Docker or change sysctl:

`sdf verify no longer runs the task exam; this action is deprecated (see docs/action.md)`

**Why.** [#476](https://github.com/paulpham157/sdf/issues/476) changed `sdf verify` so it checks the working tree. The command no longer runs the task exam.

**Instead.** Run `sdf verify --decision ID` locally. See [verify.md](verify.md).

Unless `ledger` is `true` in any letter case, the script does not call `sdf verify`. The other inputs remain so an existing workflow still parses. `go-mod-cache` is unused.

A workflow that still references the action parses. With `ledger` omitted or `false`, the job fails immediately with the sentence above. The old label was `sdf-task:`.

```yaml
jobs:
  verify:
    runs-on: ubuntu-latest
    steps:
      - uses: paulpham157/sdf/.github/actions/sdf-verify@<full commit sha>
```

To migrate off it, delete that job from the workflow and run `sdf verify --decision ID` locally before you push.

`.github/workflows/sdf-verify.yml` is removed. Copying [examples/sdf-verify.yml](examples/sdf-verify.yml) into `.github/workflows/` does not restore the exam. A required status check still named `sdf verify` is a repository setting to drop, not the meaning of the command.

## Input `ledger`

`ledger` accepts `true` and `false` in any letter case. Omitting it, leaving it empty, or setting `false` takes the deprecated path above. The verdict text on that path does not change. Any other value, such as `1` or `yes`, ends ERROR with `ledger must be true or false` and does not build `sdf`.

`ledger: true` does not restore the task exam and does not check out the pull request. It does not run `runner-setup.sh`. It reads no secret. The step builds `sdf` from the action's own source every time (`go build` and `go run`), so `go` must be on the runner `PATH`. A GitHub-hosted runner does not have `go` until a step installs it. `SDF_BIN` is ignored, including a value an earlier step wrote to `$GITHUB_ENV`.

What the step does, in order:

1. Creates a ledger at `$RUNNER_TEMP/sdf-ledger/ledger.db` (directory mode `0700`). It does not open `$SDF_LEDGER` from the job environment, so it does not append to a ledger the agent already has.
2. Appends one `sdf.evidence/v1` entry, id `github-action-job`. The payload is JSON with `github_repository`, `github_run_id`, and `github_sha` taken from `GITHUB_REPOSITORY`, `GITHUB_RUN_ID`, and `GITHUB_SHA` (an unset variable is an empty string), plus `record` `job` and `source` `sdf-verify-action`. This release's `sdf verify` rejects `--ledger` and does not append. The evidence entry is what gives the chain a head.
3. Runs `sdf verify --ledger`. On this release that exits 2 and prints that the command checks the working tree.
4. Runs `sdf audit head` and prints that line to the workflow log and to the job summary (`GITHUB_STEP_SUMMARY`). The line looks like `seq 1 entry_hash sha256:…`.
5. Runs `sdf audit verify --ledger <that file> --expect-prefix` with the same line. If that command exits non-zero, the step sets `status=ERROR` and exits 3.

On this release the pinned status is `ERROR`, not a passing verify. `sdf verify --ledger` exits 2, so the step writes a `::warning`, sets output `status=ERROR`, and exits 3. It does not write `status=PASS` and it does not exit 0. The head line is still the pin: it records that this job appended that evidence entry. It does not mean the working tree passed. Exit 0 from `sdf verify --ledger` would set `status=PASS`. Exit 1 would set `status=FAIL`. Any other exit, including 2, sets `status=ERROR`. The following step in the action fails the job unless `status` is `PASS`, so a `ledger: true` job fails on this release.

### What the pin trusts

The head line is an anchor only when both of these are true:

1. `uses:` is pinned to a full commit SHA on a trusted ref (the default branch or a release you already trust), for example `paulpham157/sdf/.github/actions/sdf-verify@<full commit sha>`. A relative path such as `./.github/actions/sdf-verify` after checking out the pull request runs the pull request's copy of this action. That copy can print any head it likes.
2. No earlier step in the same job runs untrusted pull request code. That includes checking out the pull request head, `run:` of a file from that checkout, and any action taken from the pull request. An earlier step runs as the same user and can change the job before this step starts.

```yaml
jobs:
  verify:
    runs-on: ubuntu-latest
    steps:
      - uses: paulpham157/sdf/.github/actions/sdf-verify@<full commit sha>
        with:
          ledger: true
```

Anyone who copies the printed line can re-check the same file with `sdf audit verify --expect-prefix 'seq N entry_hash sha256:…'`. A later legitimate append still passes. A truncated or rewritten prefix does not. There is no signature. The anchor is the copy in the job log and the job summary, not the ledger file, which the job's own user can still rewrite after the line is printed.
