# Evidence for fix-pr-590

head b72b3e5f2261c0e1c691a35c7754414da674d187 (only docs changed since 8498386c)

| Criterion | Result | File | Line |
| --- | --- | --- | --- |
| CI is green | shown | ci.txt | exit=0 |
| A different server drops inherited CA and pin | shown | green.txt | line 4, TestLoadTrustDroppedForOtherServer |
| Windows managed file requires a trusted owner | not shown | checks.txt | only cross-vetted with GOOS=windows; no Windows run |
| Home path at the end of a sentence is rewritten | shown | green.txt | line 14, TestRewriteHomeBeforeTrailingDots |
| Setup note names the remote config | shown | verify/init/init.txt | line 25 |
| Integration with PR 589 | not shown | - | waits until PR 589 is on main |

- red.txt: sealed tests, exit=1, `--- FAIL: TestLoadTrustDroppedForOtherServer`
- green.txt: same command, exit=0, `--- PASS: TestLoadTrustDroppedForOtherServer`
