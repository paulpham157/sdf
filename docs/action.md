# The sdf verify GitHub Action

## Deprecated

`.github/actions/sdf-verify` is deprecated. A job that runs it ends ERROR. After the task id, commit, base branch, and protected-branch checks, the verify step writes this sentence to the job summary and exits 3:

`sdf verify no longer runs the task exam; this action is deprecated (see docs/action.md)`

**Why.** [#476](https://github.com/paulpham157/sdf/issues/476) changed `sdf verify` so it checks the working tree. The command no longer runs the task exam.

**Instead.** Run `sdf verify --decision ID` locally. See [verify.md](verify.md).

The script does not call `sdf verify`. Inputs remain so an existing workflow still parses. `go-mod-cache` is unused.

A workflow that still references the action parses, and its job fails at the verify step with the sentence above:

```yaml
jobs:
  verify:
    if: contains(join(github.event.pull_request.labels.*.name, ' '), 'sdf-task:')
    runs-on: ubuntu-latest
    steps:
      - uses: paulpham157/sdf/.github/actions/sdf-verify@<full commit sha>
```

To migrate off it, delete that job from the workflow and run `sdf verify --decision ID` locally before you push.

`.github/workflows/sdf-verify.yml` is removed. Copying [examples/sdf-verify.yml](examples/sdf-verify.yml) into `.github/workflows/` does not restore the exam. A required status check still named `sdf verify` is a repository setting to drop, not the meaning of the command.
