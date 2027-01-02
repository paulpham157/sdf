# Evidence for fix-pr-589

head e3bf29293b68b28ae76accf89c91134cc7d487f2

| Criterion | Result | File | Line |
| --- | --- | --- | --- |
| gofmt and lint pass | shown | ci.txt | lint (gofmt, staticcheck) pass |
| pr-body.md is removed | shown | tree.txt | empty output |
| Decision reads show actor_id | shown | verify/actor/actor.txt | `bob (actor alice)` and `"actor_id": "alice"` |
| verify-sdf-ui signs in and drives the UI | shown | verify/ui/http-result.txt, verify/ui/after-result.txt, verify/ui/01-signed-in.png, verify/ui/02-recall-review.png | `saved-accept pass accept`; no before screenshot, the old drive could not sign in |
| CI is green | shown | ci.txt | exit=0 |

- red.txt: `go test -count=1 -v -run TestActorIDIsShownOnRead ./tests/teamauth/`, exit=1, `--- FAIL: TestActorIDIsShownOnRead`
- green.txt: same command, exit=0, `--- PASS: TestActorIDIsShownOnRead`
