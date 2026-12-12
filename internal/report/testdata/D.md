task
  base_sha: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa (seq 1)
  base_tree: bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb (seq 1)
  criteria
    -
      argv
        - go (seq 1)
        - test (seq 1)
        - ./... (seq 1)
      designated
        - x_test.go (seq 1)
      expect_exit: 0 (seq 1)
      name: unit (seq 1)
      timeout_s: 600 (seq 1)
  designated_files
    -
      git_blob: cccccccccccccccccccccccccccccccccccccccc (seq 1)
      mode: 100644 (seq 1)
      path: x_test.go (seq 1)
      sha256: dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd (seq 1)
  id: fixture-d (seq 1)
  ledger
    hash: sha256:d807e0e5046aadfb4c2d3cd45082be5f160b29a3624945fd816ba01430c1fd3c (seq 1)
    id: fixture-d (seq 1)
    kind: sdf.task/v1 (seq 1)
    seq: 1 (seq 1)
  objective: Declared before any attempt (seq 1)
  schema: sdf.task/v1 (seq 1)
  secret_scan: true (seq 1)
  title: Declare only (seq 1)
attempts
messages
  - no attempt is recorded for this task
