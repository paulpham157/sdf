# Session pages

Sessions lists one page of stored sessions and offers the next and previous page when the store holds more than 20.

## Sub-features

- `session-count` shows which rows are on this page and how many sessions the store holds.
- `session-next` moves to the next page of sessions.
- `session-prev` moves back to the previous page.
- `session-request` asks the server for one page, and the response names the total.

## How to get to it (user POV)

- Open the UI URL, sign in with an access token, and choose `Sessions` in the header, or open `#/sessions` directly.
- Choose `Next` in the group named `Session pages`.
- Choose `Previous` in that same group.

## Driving it with BrowserOS neo

Preconditions:

- `drive-recall-ui.sh doctor` exits 0 and `url.txt` is the UI origin.
- The seed has 25 sessions. `sess-24` is newest. `sess-04` belongs on the next page.
- No earlier click has changed `sessionOffset`.

- **Open the first page.** Open `#/sessions`. Run BrowserOS `run` with the filled script from `drive-recall-ui.sh script`, which signs in and opens that route. The page reads `Showing 1–20 of 25.` The en dash is U+2013. `Previous` is disabled. `Next` is enabled. `sess-24` is the first session link. `sess-04` is not on the page.
- **Record the request.** Run `drive-recall-ui.sh http`. `GET /api/snapshot` returns `total` 25, `limit` 20, and 20 sessions. The body does not contain `sess-04` or `older turn that must stay off this page`. `GET /api/snapshot?offset=20` contains `sess-04` and does not contain `sess-24`.
- **Next page.** Choose `Next`. The same script clicks the button named `Next`. The page reads `Showing 21–25 of 25.` and the session link `sess-04` is present.
- **Proof.** Save a screenshot of page 1 before that click as `01-before-next.png` and a screenshot after it as `02-after-next.png`.

## Gotchas

- The count line uses an en dash, not a hyphen. A wait for `Showing 1-20 of 25` does not match.
- `GET /api/snapshot` with no query is the default page of 20. The Sessions view asks for `limit=20` and the current offset. Both are one page.
- A store with 20 or fewer sessions draws no `Previous` or `Next` button. The seed has 25 so the control is real.
- Sorting a column reorders the rows already on the page. It does not fetch another page. Leave the sort alone.
- The off-page turn text is the prompt stored for `sess-04`. The snapshot does not repeat prompt text, so the proof is the row in the database plus its absence from page 1, and the absence of `sess-04` from that response.
- A base build's `GET /api/snapshot` has no `total` or `limit` and returns every session. `doctor` fails there. The page still loads, with no `Next` button and no `Recall review` heading.
