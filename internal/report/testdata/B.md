task
  base_sha: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa (seq 1)
  base_tree: bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb (seq 1)
  criteria
    -
      argv
        - go (seq 1)
        - test (seq 1)
        - ./internal/report (seq 1)
      designated
        - x_test.go (seq 1)
      expect_exit: 0 (seq 1)
      name: integration (seq 1)
      timeout_s: 600 (seq 1)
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
  id: fixture-b (seq 1)
  ledger
    hash: sha256:c7b8e1c00888279118d187fedd60bbd3a1788fcb88c03281709bdf92285c0504 (seq 1)
    id: fixture-b (seq 1)
    kind: sdf.task/v1 (seq 1)
    seq: 1 (seq 1)
  objective: Declared before any attempt (seq 1)
  schema: sdf.task/v1 (seq 1)
  secret_scan: true (seq 1)
  title: Reject a weakened check (seq 1)
attempts
  -
    evidence
      -
        exit_code: 1 (seq 2)
        id: attempt-b.01.criterion (seq 2)
        kind: criterion (seq 2)
        ledger
          hash: sha256:5ce64858c43a57fe49e41ecc95f7df9a34263ff00057348ef44cd2650dd927bd (seq 2)
          id: attempt-b.01.criterion (seq 2)
          kind: sdf.evidence/v1 (seq 2)
          seq: 2 (seq 2)
        name: unit (seq 2)
        schema: sdf.evidence/v1 (seq 2)
        status: fail (seq 2)
        task_hash: sha256:c7b8e1c00888279118d187fedd60bbd3a1788fcb88c03281709bdf92285c0504 (seq 2)
        task_id: fixture-b (seq 2)
        verification_id: attempt-b (seq 2)
        verifier: sdf-verify (seq 2)
      -
        id: attempt-b.02.secret_scan (seq 3)
        kind: secret_scan (seq 3)
        ledger
          hash: sha256:fec1fda297c469a1875ec18dbaf7e3c10d835599bcbb450024dce64ef90abd31 (seq 3)
          id: attempt-b.02.secret_scan (seq 3)
          kind: sdf.evidence/v1 (seq 3)
          seq: 3 (seq 3)
        name:  (seq 3)
        schema: sdf.evidence/v1 (seq 3)
        status: fail (seq 3)
        task_hash: sha256:c7b8e1c00888279118d187fedd60bbd3a1788fcb88c03281709bdf92285c0504 (seq 3)
        task_id: fixture-b (seq 3)
        verification_id: attempt-b (seq 3)
        verifier: sdf-verify (seq 3)
    verdict
      cost
        basis: unknown (seq 4)
        usd: unknown (seq 4)
      evidence
        -
          hash: sha256:5ce64858c43a57fe49e41ecc95f7df9a34263ff00057348ef44cd2650dd927bd (seq 4)
          id: attempt-b.01.criterion (seq 4)
        -
          hash: sha256:fec1fda297c469a1875ec18dbaf7e3c10d835599bcbb450024dce64ef90abd31 (seq 4)
          id: attempt-b.02.secret_scan (seq 4)
      id: attempt-b (seq 4)
      ledger
        hash: sha256:6fa13dd37531ab705729037baacebd758abe10c699c9d673539f1a8d402e0b7a (seq 4)
        id: attempt-b (seq 4)
        kind: sdf.verdict/v1 (seq 4)
        seq: 4 (seq 4)
      reasons
        -
          code: CHECK_FAILED (seq 4)
          detail: feature.txt has no done (seq 4)
          evidence_id: attempt-b.01.criterion (seq 4)
      schema: sdf.verdict/v1 (seq 4)
      status: FAIL (seq 4)
      task_hash: sha256:c7b8e1c00888279118d187fedd60bbd3a1788fcb88c03281709bdf92285c0504 (seq 4)
      task_id: fixture-b (seq 4)
