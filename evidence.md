# Evidence for integrate-pr-590

head 76afbd88b7c82a4183c47039c4fec6c9566ece89

| Criterion | Result | File | Line |
| --- | --- | --- | --- |
| 1. Hooks send the stored credential; sessions go to /v1/logs | shown | verify/hook-auth/drive.txt | line 7 |
| 2. An invalid stored credential sends nothing | shown | verify/hook-auth/drive.txt | line 12 |
| 3. Fallback without a credential; no credential without a server | shown | green.txt | lines 62, 74 |
| 4. http://localhost maps to 127.0.0.1; 127.0.0.2 is refused | shown | verify/hook-auth/drive.txt | lines 3, 30 |
| 5. sdf init --server keeps trust for the same server | shown | verify/hook-auth/drive.txt | lines 20, 27 |
| 6. The remote client shares config order and trust | shown | green.txt | lines 114, 128 |
| 6a. The remote client honors the managed file | not shown | - | /etc/sdf/client.json needs root; same egress.Load call |
| 7. Existing tests pass | shown | checks.txt | lines 11-19; the three failures also fail on origin/main (line 26) |

- red.txt: line 28, --- FAIL: TestIntegrateHookSendsStoredCredential
- green.txt: line 20, --- PASS: TestIntegrateHookSendsStoredCredential
