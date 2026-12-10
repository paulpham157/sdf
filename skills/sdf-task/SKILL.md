---
name: sdf-task
description: The task is $SDF_TASK. Read it with sdf task show, do the work, check it with sdf verify, and do not edit .sdf/tasks or designated files. This text is unproven. It does not show that an agent will follow it.
---

# sdf task

This text is unproven. It does not show that an agent will follow it. The decisions skill's measured recall on the labeled set is 0 ([#284](https://github.com/paulpham157/sdf/issues/284)).

The task is `$SDF_TASK`.

Read the objective and the criteria:

```bash
sdf task show "$SDF_TASK"
```

Do that work. `sdf verify` no longer runs a task. It checks the working tree, as [docs/verify.md](../../docs/verify.md) documents:

```bash
sdf verify --decision <id>
```

`sdf verify SHA --task ID` is rejected. Exit 0 means the decision is active and no scored file stayed green.

Never edit `.sdf/tasks/` or any file listed as designated. List those files with `sdf task show "$SDF_TASK" --json` (`designated_files`, and each criterion's `designated` globs).

If `SDF_TASK` is unset, list `.sdf/tasks` and stop. If more than one task file is there, or the id is not a task id, or `sdf task show` cannot read the task, say so and stop. Do not declare a task, and do not edit one, and do not guess another id.

If a designated file seems wrong, report it. Do not edit it.
