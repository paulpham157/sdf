# Recall review

The Sessions view shows the pending decision statements and commit links for the review sessions on this page, and saving a choice updates the local review file.

## Sub-features

- `review-labels` shows each pending statement and commit link for the sessions on this page.
- `review-choices` offers `accept`, `override`, and `reject` for each label.
- `review-save` writes the choice into the review file and leaves every unset label `pending`.
- `review-store` does not insert a decision or an edge.

## How to get to it (user POV)

- Open `#/sessions`. The section headed `Recall review` sits under the session table when `SDF_RECALL_REVIEW` names a review file.
- Choose `accept`, `override`, or `reject` on a label.
- There is no second page for the review. The same `Previous` and `Next` controls move the session list and the review together.

## Driving it with BrowserOS neo

Preconditions:

- `drive-recall-ui.sh doctor` exits 0.
- The review file is the seed from Launch. `sess-24` has three pending labels. `sess-04` is the label that belongs on the next page.
- `drive-recall-ui.sh http` has already saved `review-before.json` and `decisions-before.json`.

- **Read the labels.** On `#/sessions`, find the heading `Recall review` and the first session `sess-24`. The page shows `decision: Use WAL mode for the store.`, `link: 0123456789abcdef0123456789abcdef01234567 → use-wal`, and `decision: Leave this label pending.` Each line reads `review pending` and has buttons named `accept`, `override`, and `reject`. `Keep the older label pending.` is not on this page.
- **Save one choice.** Choose `accept` on `Use WAL mode for the store.` The script clicks the first button named `accept`. The line becomes `review accept`. `Leave this label pending.` still reads `review pending`. The link still reads `review pending`.
- **Confirm the file.** Run `drive-recall-ui.sh after`. `review-after.json` has `accept` on the first item of `sess-24`, `pending` on its other two items, and `pending` on `sess-04`. `decisions-after.json` matches `decisions-before.json`, and both contain no decisions and no edges.
- **Proof.** Save a screenshot of the review block before the click as `03-before-save.png` and one after it as `04-after-save.png`.

## Gotchas

- `override` opens a browser prompt. Dismissing it saves nothing. The drive uses `accept` so the save does not depend on a prompt.
- The review list is paged on its own, 20 at a time, in the store's newest-first order. A review file with only two sessions shows both on the first page. The seed writes 21 review sessions so `sess-04` falls on the next page.
- When `SDF_RECALL_REVIEW` is unset the review routes are 404 and the Sessions table still loads. This drive sets the variable. A base build that has no review section shows no `Recall review` heading.
- Saving does not call GitHub. Do not pass `--github` to the verification server.
- The first `accept` button is the one on `sess-24`. A later `accept` belongs to a filler label. Click the first one.
