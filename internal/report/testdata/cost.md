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
  id: fixture-cost (seq 1)
  ledger
    hash: sha256:f0e5d228215f715e35e6bb03240d46d807a7e06a438abd6aad893a9b886fe400 (seq 1)
    id: fixture-cost (seq 1)
    kind: sdf.task/v1 (seq 1)
    seq: 1 (seq 1)
  objective: Declared before any attempt (seq 1)
  schema: sdf.task/v1 (seq 1)
  secret_scan: true (seq 1)
  title: Leave cost out (seq 1)
attempts
  -
    evidence
      -
        agent_reported: 9 (seq 2)
        id: attempt-cost.01.criterion (seq 2)
        kind: criterion (seq 2)
        ledger
          hash: sha256:fa8419c3062dfe66afe83584e8a4e8bac63541bbda425a3af3ca692ab0fac54c (seq 2)
          id: attempt-cost.01.criterion (seq 2)
          kind: sdf.evidence/v1 (seq 2)
          seq: 2 (seq 2)
        name: unit (seq 2)
        schema: sdf.evidence/v1 (seq 2)
        status: pass (seq 2)
        task_hash: sha256:f0e5d228215f715e35e6bb03240d46d807a7e06a438abd6aad893a9b886fe400 (seq 2)
        task_id: fixture-cost (seq 2)
        verification_id: attempt-cost (seq 2)
    verdict
      acceptance
        by: henry (seq 3)
      computed: 1.00 (seq 3)
      cost
        basis: computed (seq 3)
        usd: 1.00 (seq 3)
      evidence
        -
          hash: sha256:fa8419c3062dfe66afe83584e8a4e8bac63541bbda425a3af3ca692ab0fac54c (seq 3)
          id: attempt-cost.01.criterion (seq 3)
      id: attempt-cost (seq 3)
      ledger
        hash: sha256:1567cdd7fc21c51b1209c5fe6ee36455223c87b8819843db20b69fbfcc590d6b (seq 3)
        id: attempt-cost (seq 3)
        kind: sdf.verdict/v1 (seq 3)
        seq: 3 (seq 3)
      schema: sdf.verdict/v1 (seq 3)
      status: PASS (seq 3)
      task_hash: sha256:f0e5d228215f715e35e6bb03240d46d807a7e06a438abd6aad893a9b886fe400 (seq 3)
      task_id: fixture-cost (seq 3)
