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
  id: fixture-c (seq 1)
  ledger
    hash: sha256:12d81359f3584d2604242aacb66fbdaee677600aa61959e078e26ce87d312d3a (seq 1)
    id: fixture-c (seq 1)
    kind: sdf.task/v1 (seq 1)
    seq: 1 (seq 1)
  objective: Declared before any attempt (seq 1)
  schema: sdf.task/v1 (seq 1)
  secret_scan: true (seq 1)
  title: Record the run (seq 1)
attempts
  -
    evidence
      -
        id: attempt-c.01.criterion (seq 2)
        kind: criterion (seq 2)
        ledger
          hash: sha256:2c42477653b7fd1b6f7c44ef106551a80c34bb5b77416079d066ccadf8cac75e (seq 2)
          id: attempt-c.01.criterion (seq 2)
          kind: sdf.evidence/v1 (seq 2)
          seq: 2 (seq 2)
        name: unit (seq 2)
        schema: sdf.evidence/v1 (seq 2)
        status: pass (seq 2)
        task_hash: sha256:12d81359f3584d2604242aacb66fbdaee677600aa61959e078e26ce87d312d3a (seq 2)
        task_id: fixture-c (seq 2)
        verification_id: attempt-c (seq 2)
        verifier: sdf-verify (seq 2)
messages
  - attempt attempt-c has no verdict
