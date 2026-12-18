# e2b-ticket-545 evidence

Head SHA: `9f51600a3d6fbbab660cb1546448bdd630ef97fa`

The Sessions page was served by `sdf-server` from this worktree, on `127.0.0.1` and a free port, with a throwaway `HOME` and `--db` under that home. The seed stored 25 sessions and kept the prompt text. `sess-04` is the first session of the next page. Its prompt is `older turn that must stay off this page`.

| Criterion | Result | File | Where |
| --- | --- | --- | --- |
| The session list requests one page. The default page holds 20 sessions. The response names the total and does not include the other pages' sessions. | shown | `verify/session-page/response.json` | Lines 1964–1965 are `"total": 25` and `"limit": 20`. Line 5 is `sess-24`. `sess-04` is absent. `verify/session-page/result.txt` lines 1–4. `verify/session-page/01-before-next.png` shows `Showing 1–20 of 25.` with Previous and Next. `verify/session-page/02-after-next.png` shows `Showing 21–25 of 25.` Base: `verify/session-page/before-01-sessions.png` lists all 25 sessions and has no Next button. |
| A store with more sessions than one page is covered by a test. The first page's JSON does not contain a session that belongs on the next page. | shown | `verify/session-page/response.json` | `sess-04` is absent from this file and is line 5 of `verify/session-page/response-page2.json`. `verify/session-page/result.txt` line 4 is `next-page-absent pass sess-04`. The test is `TestSnapshotSessionListIsOnePage` on line 1 of `green.txt`; line 3 is `ok` and line 4 is `exit=0`. |
| A review view shows the pending labels for the sessions on that page: decision statements and commit links, with `accept`, `override`, and `reject`. | shown | `verify/recall-review/03-before-save.png` | The shot shows `Use WAL mode for the store.`, the commit `0123456789abcdef0123456789abcdef01234567 → use-wal`, `Leave this label pending.`, `review pending`, and the three buttons. `verify/recall-review/response.json` lines 5–8 are the three choices and line 21 is the statement. Base: `verify/recall-review/before-03-no-review.png` has no Recall review heading. |
| Saving a choice updates the local review file and leaves every unset label `pending`. It does not insert a decision or an edge. | shown | `verify/recall-review/review-after.json` | Line 451 is `"review": "accept"` on the WAL statement. Lines 460 and 468 stay `"review": "pending"`. `sess-04` stays pending at lines 6 and 11. `verify/recall-review/04-after-save.png` shows `review accept` on that statement and `review pending` on the link and on `Leave this label pending.` `verify/recall-review/decisions-after.json` lines 2–3 are `"decisions": []` and `"edges": []`, matching `verify/recall-review/decisions-before.json`. `verify/recall-review/result.txt` lines 1–7. |
| The page does not load turn text for sessions outside the current page. | shown | `verify/session-page/stored-turn.txt` | The stored prompt for `sess-04` is `older turn that must stay off this page`. Page 1 does not contain that prompt or `sess-04`. `verify/session-page/result.txt` lines 5–6. The first page also omits that session's review label; `verify/session-page/02-after-next.png` shows `Keep the older label pending.` only after Next. The snapshot does not repeat prompt text on page 2 either. |
| `.github/workflows/recall-live.yml` is unchanged. | shown | `verify/bounds/result.txt` | Line 1 is `workflow-unchanged pass exit=0`. `verify/bounds/exit-code.txt` line 1 is `0`. `verify/bounds/workflow.diff` is empty. |
| This issue does not close #284. | shown | `verify/bounds/changelog.txt` | Line 1 says `Issue #284 stays open.` `verify/bounds/result.txt` line 2 is `commits-do-not-close-284 pass no Closes #284`. |

`red.txt`: command `CGO_ENABLED=0 go test -count=1 ./internal/ui/ -run 'TestSnapshotSessionListIsOnePage|TestRecallReviewSavesChoiceToReviewFile'`, exit `1`, line 4 `response total 0 (present false), want 25` and line 6 `GET /api/recall/review?limit=1 status 404`.

`green.txt`: the same command, exit `0`, line 3 `ok github.com/paulpham157/sdf/internal/ui`.

7 criteria shown, 0 not shown.
