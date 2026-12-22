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
  id: fixture-a (seq 1)
  ledger
    hash: sha256:24c9691d0da948a6ede887f7180e5129b378b74792600d2cee878131e44c4de3 (seq 1)
    id: fixture-a (seq 1)
    kind: sdf.task/v1 (seq 1)
    seq: 1 (seq 1)
  objective: Declared before any attempt (seq 1)
  schema: sdf.task/v1 (seq 1)
  secret_scan: true (seq 1)
  title: Add a column (seq 1)
attempts
  -
    evidence
      -
        id: attempt-a.01.criterion (seq 2)
        kind: criterion (seq 2)
        ledger
          hash: sha256:e7bcc6a6f440ac3b6413c91c993af9a2b43476abab6b22f90293159f3dba960b (seq 2)
          id: attempt-a.01.criterion (seq 2)
          kind: sdf.evidence/v1 (seq 2)
          seq: 2 (seq 2)
        name: unit (seq 2)
        schema: sdf.evidence/v1 (seq 2)
        status: pass (seq 2)
        submitted_sha: eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee (seq 2)
        task_hash: sha256:24c9691d0da948a6ede887f7180e5129b378b74792600d2cee878131e44c4de3 (seq 2)
        task_id: fixture-a (seq 2)
        verification_id: attempt-a (seq 2)
        verifier: sdf-verify (seq 2)
    verdict
      base_sha: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa (seq 5)
      cost
        basis: unknown (seq 5)
        usd: unknown (seq 5)
      ended_at: 2026-12-06T00:00:01.000000000Z (seq 5)
      evidence
        -
          hash: sha256:e7bcc6a6f440ac3b6413c91c993af9a2b43476abab6b22f90293159f3dba960b (seq 5)
          id: attempt-a.01.criterion (seq 5)
      id: attempt-a (seq 5)
      isolation: namespace (seq 5)
      ledger
        hash: sha256:5c3e825da92e96944adf99f07dd29f175d69d10bf66913d687d675474d4d9f7e (seq 5)
        id: attempt-a (seq 5)
        kind: sdf.verdict/v1 (seq 5)
        seq: 5 (seq 5)
      reasons
      schema: sdf.verdict/v1 (seq 5)
      started_at: 2026-12-06T00:00:00.000000000Z (seq 5)
      status: PASS (seq 5)
      submitted_sha: eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee (seq 5)
      task_hash: sha256:24c9691d0da948a6ede887f7180e5129b378b74792600d2cee878131e44c4de3 (seq 5)
      task_id: fixture-a (seq 5)
      tree: ffffffffffffffffffffffffffffffffffffffff (seq 5)
      verifier: sdf-verify (seq 5)
